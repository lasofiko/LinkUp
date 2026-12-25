package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/lasofiko/LinkUp/internal/config"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/profileclient"
	"github.com/lasofiko/LinkUp/internal/ranking"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

type appRuntime struct {
	handler     http.Handler
	admission   *handler.Admission
	stopMonitor func() error
	close       func() error
}

// cleanupStack освобождает уже созданные ресурсы в обратном порядке.
// При ошибке старта исходная ошибка и ошибки очистки объединяются через
// errors.Join, чтобы ни одна не потерялась.
type cleanupStack struct {
	fns []func() error
}

func (c *cleanupStack) add(fn func() error) {
	if fn != nil {
		c.fns = append(c.fns, fn)
	}
}

func (c *cleanupStack) close() error {
	var errs []error
	for i := len(c.fns) - 1; i >= 0; i-- {
		if err := c.fns[i](); err != nil {
			errs = append(errs, err)
		}
	}
	c.fns = nil
	return errors.Join(errs...)
}

type profilesStore interface {
	matching.ProfileRepository
	usecase.ProfileStore
	usecase.RecommendationProfileSource
}

// Preserve the HTTP dependency modes, but use the edited local profile as
// the actual source of profile data after a successful dependency call.
type reactionProfiles struct {
	remote *profileclient.Client
	local  profilesStore
}

func (p reactionProfiles) GetProfile(ctx context.Context, userID int) (domain.Profile, error) {
	remote, err := p.remote.GetProfile(ctx, userID)
	if err != nil {
		return domain.Profile{}, err
	}
	local, err := p.local.GetProfile(ctx, userID)
	if err != nil {
		return domain.Profile{}, err
	}
	local.Available = local.Available && remote.Available
	return local, nil
}

// newApp собирает backend. Миграции и фикстуры не применяются автоматически:
// это отдельные команды cmd/migrate и cmd/fixtures. При отсутствии схемы
// процесс стартует live, но readiness остаётся false, а бизнес-операции
// отвечают 503 not_ready.
func newApp(ctx context.Context, cfg config.Config, logger *slog.Logger) (*appRuntime, error) {
	var cleanups cleanupStack
	memoryUsers := memory.NewUserRepository()
	for _, user := range demoUsers {
		if err := memoryUsers.Create(user); err != nil {
			return nil, fmt.Errorf("seed demo user: %w", err)
		}
	}
	var users usecase.EligibilityUserReader = memoryUsers

	var profiles profilesStore = memory.NewProfiles(demoProfiles)
	var pairs pairCommands = memory.NewPairStore()
	var probeDB func(context.Context) error
	var monitor *handler.ReadinessMonitor
	if cfg.Store.Backend == "postgres" {
		db, err := postgres.OpenDB(cfg.Store.DatabaseURL, postgres.PoolConfig{
			MaxOpenConns:    cfg.Store.MaxOpenConns,
			MaxIdleConns:    cfg.Store.MaxIdleConns,
			ConnMaxLifetime: cfg.Store.ConnMaxLifetime,
		})
		if err != nil {
			return nil, err
		}
		cleanups.add(db.Close)
		waitBudget := cfg.DBStartTimeout
		if waitBudget <= 0 {
			waitBudget = 15 * time.Second
		}
		if err := postgres.WaitForDB(ctx, db, waitBudget, 200*time.Millisecond); err != nil {
			return nil, errors.Join(err, cleanups.close())
		}
		profiles = postgres.NewProfileRepository(db)
		pairs = postgres.NewPairStore(db)
		users = postgres.NewUserRepository(db)
		probeDB = func(ctx context.Context) error {
			if err := db.PingContext(ctx); err != nil {
				return err
			}
			return postgres.CheckSchema(ctx, db)
		}
	}

	profileClient, err := profileclient.NewClient(cfg.ProfileBaseURL, &http.Client{Timeout: cfg.ProfileTimeout}, cfg.ProfileMaxBody)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create profile client: %w", err), cleanups.close())
	}
	discovery := matching.NewDiscoveryService(profiles)
	var rank usecase.RecommendationRanker
	var checkRanking func(context.Context) error
	if cfg.RankingAddress != "local" {
		client, err := ranking.NewClient(cfg.RankingAddress)
		if err != nil {
			return nil, errors.Join(err, cleanups.close())
		}
		cleanups.add(client.Close)
		rank = client.Rank
		if cfg.RankingFallback {
			discovery = matching.NewFallbackDiscoveryService(profiles, client.Rank)
		} else {
			discovery = matching.NewRPCDiscoveryService(profiles, client.Rank)
			checkRanking = client.Ping
		}
	}
	probe := func(ctx context.Context) error {
		if probeDB != nil {
			if err := probeDB(ctx); err != nil {
				return fmt.Errorf("db: %w", err)
			}
		}
		if checkRanking != nil {
			if err := checkRanking(ctx); err != nil {
				return fmt.Errorf("ranking: %w", err)
			}
		}
		return nil
	}
	monitor = handler.NewReadinessMonitor(cfg.ReadinessInterval, cfg.ReadinessTTL, 2, probe)
	monitor.Start(ctx)
	cleanups.add(monitor.Stop)

	admission := handler.NewAdmission(cfg.ActiveRequests, cfg.QueuedRequests, nil)
	admission.SetMonitor(monitor)
	business := http.NewServeMux()
	business.Handle("GET /v1/me/discovery", handler.DiscoveryHandler(usecase.NewPairDiscoveryService(discovery, pairs)))
	recommendations := usecase.NewRecommendationService(
		profiles, pairs, rank, cfg.RankingFallback,
		cfg.RecommendationMode, cfg.RecommendationWorkers,
	)
	business.Handle("GET /v1/me/recommendations", handler.RecommendationHandler(recommendations))
	business.Handle("PUT /v1/me/likes/{targetID}", handler.LikeHandler(usecase.NewReactService(users, reactionProfiles{profileClient, profiles}, pairs)))
	business.Handle("DELETE /v1/me/likes/{targetID}", handler.UnlikeHandler(usecase.NewUnlikeService(users, pairs)))
	business.Handle("GET /v1/me/pairs/{targetID}", handler.PairHandler(pairs))
	business.Handle("PUT /v1/me/blocks/{targetID}", handler.BlockHandler(usecase.NewBlockService(users, pairs)))
	profileService := usecase.NewProfileService(profiles)
	business.Handle("GET /v1/profiles/{userID}", handler.GetProfileHandler(profileService))
	business.Handle("PUT /v1/profiles/{userID}", handler.UpdateProfileHandler(profileService))
	root := http.NewServeMux()
	root.HandleFunc("GET /live", admission.Health)
	root.HandleFunc("GET /ready", admission.Health)
	root.HandleFunc("GET /livez", admission.Health)
	root.HandleFunc("GET /readyz", admission.Health)
	root.Handle("/", admission.Middleware(handler.IdentityMiddleware(business)))
	h := handler.RequestIDMiddleware(handler.LoggingMiddleware(logger)(handler.TimeoutMiddleware(cfg.CommandTimeout)(root)))

	var once sync.Once
	var closeErr error
	return &appRuntime{
		handler:     h,
		admission:   admission,
		stopMonitor: monitor.Stop,
		close: func() error {
			once.Do(func() { closeErr = cleanups.close() })
			return closeErr
		},
	}, nil
}
