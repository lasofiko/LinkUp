package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/ranking"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func TestRecommendationsLoad(t *testing.T) {
	if os.Getenv("LINKUP_MEASURE_RECOMMENDATIONS") != "1" {
		t.Skip("set LINKUP_MEASURE_RECOMMENDATIONS=1 to run the recommendations load measurement")
	}
	dbURL := acceptanceDB(t)
	ctx := context.Background()
	setupDB, err := postgres.NewDB(ctx, dbURL.String(), postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = setupDB.Close() }()
	if err := postgres.Migrate(ctx, setupDB, "../../migrations"); err != nil {
		t.Fatal(err)
	}

	users := make([]domain.User, 0, 101)
	profiles := make([]domain.Profile, 0, 101)
	users = append(users, domain.User{ID: 1, Name: "target"})
	profiles = append(profiles, domain.Profile{
		UserID: 1, City: "Moscow", Available: true, Version: 1,
		Interests: []domain.Interest{"Go", "Music"},
	})
	for id := 2; id <= 101; id++ {
		users = append(users, domain.User{ID: id, Name: "candidate"})
		interests := []domain.Interest{"Go"}
		if id%2 == 0 {
			interests = []domain.Interest{"Go", "Music"}
		}
		if id%5 == 0 {
			interests = []domain.Interest{"Go", "Music", "Chess"}
		}
		profiles = append(profiles, domain.Profile{
			UserID: id, City: "Moscow", Available: true, Version: 1, Interests: interests,
		})
	}
	if err := postgres.SeedUsers(ctx, setupDB, users); err != nil {
		t.Fatal(err)
	}
	if err := postgres.SeedProfiles(ctx, setupDB, profiles); err != nil {
		t.Fatal(err)
	}

	rpc := startRPC(t, "127.0.0.1:0", ranking.Service{})

	probeURL, err := url.Parse(dbURL.String())
	if err != nil {
		t.Fatal(err)
	}
	query := probeURL.Query()
	query.Set("application_name", "probe")
	probeURL.RawQuery = query.Encode()
	probeDB, err := postgres.NewDB(ctx, probeURL.String(), postgres.DefaultPoolConfig())
	if err != nil {
		t.Fatal(err)
	}
	probeDB.SetMaxOpenConns(1)
	defer func() { _ = probeDB.Close() }()

	budget := 800 * time.Millisecond
	type combo struct {
		mode     string
		workers  int
		clients  int
		requests int
	}
	combos := []combo{
		{"sequential", 1, 1, 50},
		{"sequential", 1, 4, 30},
		{"workers", 4, 1, 50},
		{"workers", 4, 4, 30},
		{"workers", 8, 1, 50},
		{"workers", 8, 4, 30},
	}

	var reference string
	for _, tc := range combos {
		name := fmt.Sprintf("%s-w%d-clients%d", tc.mode, tc.workers, tc.clients)
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			cfg.Store.Backend = "postgres"
			cfg.Store.DatabaseURL = dbURL.String()
			cfg.ProfileBaseURL = "http://127.0.0.1:1"
			cfg.RankingAddress = rpc.Addr().String()
			cfg.RankingFallback = false
			cfg.CommandTimeout = budget
			cfg.RecommendationMode = tc.mode
			cfg.RecommendationWorkers = tc.workers

			app, err := newApp(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(app.handler)
			t.Cleanup(func() {
				server.Close()
				_ = app.close()
			})
			waitReady(t, api{t: t, base: server.URL, client: &http.Client{Timeout: 5 * time.Second}})

			client := &http.Client{
				Timeout: 5 * time.Second,
				Transport: &http.Transport{
					MaxIdleConns:        64,
					MaxIdleConnsPerHost: 64,
				},
			}
			fetch := func() (time.Duration, int, string) {
				start := time.Now()
				req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/me/recommendations", nil)
				if err != nil {
					return time.Since(start), 0, err.Error()
				}
				req.Header.Set(handler.DemoUserHeader, "1")
				resp, err := client.Do(req)
				if err != nil {
					return time.Since(start), 0, err.Error()
				}
				defer func() { _ = resp.Body.Close() }()
				body, _ := io.ReadAll(resp.Body)
				return time.Since(start), resp.StatusCode, string(body)
			}
			for i := 0; i < 3; i++ {
				if _, status, body := fetch(); status != http.StatusOK {
					t.Fatalf("warmup status=%d body=%s", status, body)
				}
			}

			stopProbe := make(chan struct{})
			probeDone := make(chan struct{})
			var peak int
			go func() {
				defer close(probeDone)
				ticker := time.NewTicker(2 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-stopProbe:
						return
					case <-ticker.C:
						var active int
						if err := probeDB.QueryRowContext(ctx, `
							SELECT COUNT(*) FROM pg_stat_activity
							WHERE datname = current_database()
							  AND state = 'active'
							  AND application_name <> 'probe'`).Scan(&active); err == nil && active > peak {
							peak = active
						}
					}
				}
			}()

			var mu sync.Mutex
			latencies := make([]time.Duration, 0, tc.clients*tc.requests)
			failures := 0
			errBody := ""
			resultBody := ""
			startCh := make(chan struct{})
			var wg sync.WaitGroup
			wallStart := time.Now()
			for c := 0; c < tc.clients; c++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-startCh
					for i := 0; i < tc.requests; i++ {
						latency, status, body := fetch()
						mu.Lock()
						latencies = append(latencies, latency)
						if status != http.StatusOK {
							failures++
							if errBody == "" {
								errBody = fmt.Sprintf("status=%d body=%s", status, body)
							}
						} else if resultBody == "" {
							resultBody = body
						}
						mu.Unlock()
					}
				}()
			}
			close(startCh)
			wg.Wait()
			wallElapsed := time.Since(wallStart)
			close(stopProbe)
			<-probeDone

			if failures > 0 {
				t.Fatalf("failures=%d first=%s", failures, errBody)
			}
			var response handler.DiscoveryResponse
			if err := json.Unmarshal([]byte(resultBody), &response); err != nil {
				t.Fatalf("decode response: %v body=%s", err, resultBody)
			}
			if response.Fallback == nil || *response.Fallback {
				t.Fatalf("expected remote ranking without fallback: %+v", response.Fallback)
			}
			canonical, _ := json.Marshal(response.Items)
			if reference == "" {
				reference = string(canonical)
			} else if string(canonical) != reference {
				t.Fatalf("different result for %s:\n got %s\nwant %s", name, canonical, reference)
			}

			sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
			var sum time.Duration
			budgetViolations := 0
			for _, latency := range latencies {
				sum += latency
				if latency > budget {
					budgetViolations++
				}
			}
			total := len(latencies)
			percentile := func(p float64) time.Duration {
				if total == 0 {
					return 0
				}
				index := int(float64(total-1) * p)
				return latencies[index]
			}
			throughput := float64(total) / wallElapsed.Seconds()
			t.Logf("MEASURE mode=%s workers=%d clients=%d requests=%d failures=%d retries=0 "+
				"p50_ms=%.2f p95_ms=%.2f max_ms=%.2f throughput_rps=%.1f "+
				"peak_active_db=%d budget_ms=%d budget_violations=%d items=%d",
				tc.mode, tc.workers, tc.clients, total, failures,
				float64(percentile(0.50))/float64(time.Millisecond),
				float64(percentile(0.95))/float64(time.Millisecond),
				float64(latencies[total-1])/float64(time.Millisecond),
				throughput, peak, budget/time.Millisecond, budgetViolations,
				len(response.Items))
		})
	}
}
