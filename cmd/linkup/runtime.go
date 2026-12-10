package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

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
	handler   http.Handler
	admission *handler.Admission
	close     func()
}

type profilesStore interface {
	matching.ProfileRepository
	usecase.ProfileStore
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

func newApp(ctx context.Context, cfg config.Config, logger *slog.Logger) (*appRuntime, error) {
	users := memory.NewUserRepository()
	for _, user := range demoUsers {
		if err := users.Create(user); err != nil {
			return nil, err
		}
	}
	var profiles profilesStore = memory.NewProfiles(demoProfiles)
	var pairs pairCommands = memory.NewPairStore()
	var checkDB func(context.Context) error
	closeStore := func() {}
	if cfg.Store.Backend == "postgres" {
		db, err := postgres.NewDB(ctx, cfg.Store.DatabaseURL, postgres.PoolConfig{
			MaxOpenConns:    cfg.Store.MaxOpenConns,
			MaxIdleConns:    cfg.Store.MaxIdleConns,
			ConnMaxLifetime: cfg.Store.ConnMaxLifetime,
		})
		if err != nil {
			return nil, err
		}
		if err := postgres.Migrate(ctx, db, cfg.Store.MigrationsDir); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := postgres.SeedUsers(ctx, db, demoUsers); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := postgres.SeedProfiles(ctx, db, demoProfiles); err != nil {
			_ = db.Close()
			return nil, err
		}
		profiles = postgres.NewProfileRepository(db)
		pairs = postgres.NewPairStore(db)
		checkDB = db.PingContext
		var once sync.Once
		closeStore = func() {
			once.Do(func() {
				_ = db.Close()
			})
		}
	}
	profileClient, err := profileclient.NewClient(cfg.ProfileBaseURL, &http.Client{Timeout: cfg.ProfileTimeout}, cfg.ProfileMaxBody)
	if err != nil {
		closeStore()
		return nil, err
	}
	discovery := matching.NewDiscoveryService(profiles)
	var checkRanking func(context.Context) error
	if cfg.RankingAddress != "local" {
		client := ranking.Client{Address: cfg.RankingAddress}
		discovery = matching.NewRPCDiscoveryService(profiles, client.Rank)
		checkRanking = client.Ping
	}
	admission := handler.NewAdmission(cfg.ActiveRequests, cfg.QueuedRequests, func(ctx context.Context) error {
		if checkDB != nil {
			if err := checkDB(ctx); err != nil {
				return fmt.Errorf("db: %w", err)
			}
		}
		if checkRanking != nil {
			if err := checkRanking(ctx); err != nil {
				return fmt.Errorf("ranking: %w", err)
			}
		}
		return nil
	})
	business := http.NewServeMux()
	business.Handle("GET /v1/me/discovery", handler.DiscoveryHandler(usecase.NewPairDiscoveryService(discovery, pairs)))
	business.Handle("PUT /v1/me/likes/{targetID}", handler.LikeHandler(usecase.NewReactService(users, reactionProfiles{profileClient, profiles}, pairs)))
	business.Handle("DELETE /v1/me/likes/{targetID}", handler.UnlikeHandler(usecase.NewUnlikeService(users, pairs)))
	business.Handle("GET /v1/me/pairs/{targetID}", handler.PairHandler(pairs))
	business.Handle("PUT /v1/me/blocks/{targetID}", handler.BlockHandler(usecase.NewBlockService(users, pairs)))
	profileService := usecase.NewProfileService(profiles)
	business.Handle("GET /v1/profiles/{userID}", handler.GetProfileHandler(profileService))
	business.Handle("PUT /v1/profiles/{userID}", handler.UpdateProfileHandler(profileService))
	root := http.NewServeMux()
	root.HandleFunc("GET /livez", admission.Health)
	root.HandleFunc("GET /readyz", admission.Health)
	root.Handle("/", admission.Middleware(handler.IdentityMiddleware(business)))
	h := handler.RequestIDMiddleware(handler.LoggingMiddleware(logger)(handler.TimeoutMiddleware(cfg.CommandTimeout)(root)))
	return &appRuntime{handler: h, admission: admission, close: closeStore}, nil
}
