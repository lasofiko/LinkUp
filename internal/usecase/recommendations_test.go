package usecase

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
)

type recProfilesFake struct {
	mu       sync.Mutex
	profiles map[int]domain.Profile
	order    []int

	delay      time.Duration
	onGet      func(ctx context.Context, userID int)
	getErr     map[int]error
	batchErr   error
	idsErr     error
	ignoreLim  bool
	idsCallSet []int

	getCalls      int
	getIDs        []int
	batchCalls    int
	batchIDCalls  [][]int
	idsCalls      int
	idsLimits     []int
	active        int
	maxConcurrent int
}

func newRecProfilesFake(profiles ...domain.Profile) *recProfilesFake {
	f := &recProfilesFake{profiles: make(map[int]domain.Profile, len(profiles))}
	for _, profile := range profiles {
		profile.Interests = append([]domain.Interest(nil), profile.Interests...)
		f.profiles[profile.UserID] = profile
		f.order = append(f.order, profile.UserID)
	}
	sort.Ints(f.order)
	return f
}

func (f *recProfilesFake) GetProfile(ctx context.Context, userID int) (domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	f.mu.Lock()
	f.getCalls++
	f.getIDs = append(f.getIDs, userID)
	f.active++
	if f.active > f.maxConcurrent {
		f.maxConcurrent = f.active
	}
	onGet := f.onGet
	injected := f.getErr[userID]
	delay := f.delay
	profile, ok := f.profiles[userID]
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()

	if delay > 0 {
		select {
		case <-ctx.Done():
			return domain.Profile{}, ctx.Err()
		case <-time.After(delay):
		}
	}
	if onGet != nil {
		onGet(ctx, userID)
	}
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	if injected != nil {
		return domain.Profile{}, injected
	}
	if !ok {
		return domain.Profile{}, fmt.Errorf("profile %d: %w", userID, domain.ErrProfileNotFound)
	}
	profile.Interests = append([]domain.Interest(nil), profile.Interests...)
	return profile, nil
}

func (f *recProfilesFake) ListProfileIDs(ctx context.Context, limit int) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idsCalls++
	f.idsLimits = append(f.idsLimits, limit)
	if f.idsErr != nil {
		return nil, f.idsErr
	}
	ids := append([]int(nil), f.order...)
	if !f.ignoreLim && len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (f *recProfilesFake) ListProfilesByIDs(ctx context.Context, ids []int) ([]domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batchCalls++
	f.batchIDCalls = append(f.batchIDCalls, append([]int(nil), ids...))
	if f.batchErr != nil {
		return nil, f.batchErr
	}
	wanted := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	out := make([]domain.Profile, 0, len(wanted))
	for _, id := range f.order {
		if _, ok := wanted[id]; !ok {
			continue
		}
		profile := f.profiles[id]
		profile.Interests = append([]domain.Interest(nil), profile.Interests...)
		out = append(out, profile)
	}
	return out, nil
}

type recPairsFake struct {
	excluded       map[int]struct{}
	err            error
	exclusionCalls int
	loadCalls      int
}

func (p *recPairsFake) Load(context.Context, interaction.Pair) (interaction.State, bool, error) {
	p.loadCalls++
	return interaction.State{}, false, nil
}

func (p *recPairsFake) DiscoveryExclusions(context.Context, int) (map[int]struct{}, error) {
	p.exclusionCalls++
	if p.err != nil {
		return nil, p.err
	}
	return p.excluded, nil
}

type recRankerFake struct {
	calls  int
	target domain.Profile
	got    []domain.Profile
	err    error
	fn     func(ctx context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error)
}

func (r *recRankerFake) rank(ctx context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error) {
	r.calls++
	r.target = target
	r.got = append([]domain.Profile(nil), candidates...)
	if r.fn != nil {
		return r.fn(ctx, target, candidates)
	}
	if r.err != nil {
		return nil, r.err
	}
	return matching.MatchCandidates(target, candidates), nil
}

func recommendationFixture() (*recProfilesFake, *recPairsFake, []domain.Profile) {
	target := domain.Profile{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "Music"}}
	c11 := domain.Profile{UserID: 11, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "Music", "Chess"}}
	c12 := domain.Profile{UserID: 12, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}}
	c13 := domain.Profile{UserID: 13, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "go", " Music "}}
	profiles := newRecProfilesFake(target, c11, c12, c13)
	return profiles, &recPairsFake{}, []domain.Profile{target, c11, c12, c13}
}

func profileIDs(profiles []domain.Profile) []int {
	ids := make([]int, len(profiles))
	for i, profile := range profiles {
		ids[i] = profile.UserID
	}
	return ids
}

func TestRecommendationOrder13_11_12AcrossModes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    string
		workers int
	}{
		{"batch", RecommendationModeBatch, 4},
		{"sequential", RecommendationModeSequential, 1},
		{"workers", RecommendationModeWorkers, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles, pairs, _ := recommendationFixture()
			ranker := &recRankerFake{}
			service := NewRecommendationService(profiles, pairs, ranker.rank, false, tc.mode, tc.workers)

			got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
			if err != nil || fallback {
				t.Fatalf("RecommendWithFallback = %v, fallback=%v, err=%v", profileIDs(got), fallback, err)
			}
			if want := []int{13, 11, 12}; !reflect.DeepEqual(profileIDs(got), want) {
				t.Fatalf("order = %v, want %v", profileIDs(got), want)
			}
			if len(profiles.idsLimits) != 1 || profiles.idsLimits[0] != MaxRecommendationWindow {
				t.Fatalf("window limits = %v, want [%d]", profiles.idsLimits, MaxRecommendationWindow)
			}
			if want := []int{11, 12, 13}; !reflect.DeepEqual(profileIDs(ranker.got), want) {
				t.Fatalf("ranker candidates = %v, want %v", profileIDs(ranker.got), want)
			}
			if want := []domain.Interest{"go", "music"}; !reflect.DeepEqual(ranker.target.Interests, want) {
				t.Fatalf("target features = %#v, want %#v", ranker.target.Interests, want)
			}
			if want := []domain.Interest{"go", "music"}; !reflect.DeepEqual(ranker.got[2].Interests, want) {
				t.Fatalf("candidate 13 features = %#v, want %#v", ranker.got[2].Interests, want)
			}
		})
	}
}

func TestRecommendationUniqueFeaturesDoNotInflateScore(t *testing.T) {
	target := domain.Profile{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}}
	c21 := domain.Profile{UserID: 21, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}}
	c22 := domain.Profile{UserID: 22, City: "Moscow", Available: true, Interests: []domain.Interest{"go", " GO ", "Go "}}
	c23 := domain.Profile{UserID: 23, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "Music"}}
	profiles := newRecProfilesFake(target, c21, c22, c23)
	ranker := &recRankerFake{}
	service := NewRecommendationService(profiles, &recPairsFake{}, ranker.rank, false, RecommendationModeBatch, 4)

	got, _, err := service.RecommendWithFallback(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{21, 22, 23}; !reflect.DeepEqual(profileIDs(got), want) {
		t.Fatalf("order = %v, want %v", profileIDs(got), want)
	}
	if want := []domain.Interest{"go"}; !reflect.DeepEqual(got[1].Interests, want) {
		t.Fatalf("candidate 22 features = %#v, want %#v", got[1].Interests, want)
	}
}

func TestRecommendationFeatureReadModes(t *testing.T) {
	const candidates = 12
	profiles := []domain.Profile{{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}}}
	for id := 100; id < 100+candidates; id++ {
		profiles = append(profiles, domain.Profile{
			UserID: id, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"},
		})
	}

	t.Run("batch reads window once", func(t *testing.T) {
		source := newRecProfilesFake(profiles...)
		ranker := &recRankerFake{}
		service := NewRecommendationService(source, &recPairsFake{}, ranker.rank, false, RecommendationModeBatch, 4)
		got, _, err := service.RecommendWithFallback(context.Background(), 1)
		if err != nil || len(got) != candidates {
			t.Fatalf("got %d profiles, err=%v", len(got), err)
		}
		if source.batchCalls != 1 {
			t.Fatalf("batch calls = %d, want 1", source.batchCalls)
		}
		if len(source.batchIDCalls[0]) != candidates+1 {
			t.Fatalf("batch ids = %d, want %d", len(source.batchIDCalls[0]), candidates+1)
		}
		if source.getCalls != 1 || len(source.getIDs) != 1 || source.getIDs[0] != 1 {
			t.Fatalf("GetProfile calls = %v, want [1]", source.getIDs)
		}
	})

	t.Run("sequential preserves order and reads one at a time", func(t *testing.T) {
		source := newRecProfilesFake(profiles...)
		source.delay = time.Millisecond
		ranker := &recRankerFake{}
		service := NewRecommendationService(source, &recPairsFake{}, ranker.rank, false, RecommendationModeSequential, 4)
		got, _, err := service.RecommendWithFallback(context.Background(), 1)
		if err != nil || len(got) != candidates {
			t.Fatalf("got %d profiles, err=%v", len(got), err)
		}
		if source.batchCalls != 0 {
			t.Fatalf("batch calls = %d, want 0", source.batchCalls)
		}
		if source.getCalls != 2+candidates {
			t.Fatalf("GetProfile calls = %d, want %d", source.getCalls, 2+candidates)
		}
		if source.maxConcurrent != 1 {
			t.Fatalf("max concurrent reads = %d, want 1", source.maxConcurrent)
		}
		if len(source.getIDs) != 2+candidates || source.getIDs[0] != 1 {
			t.Fatalf("GetProfile order = %v", source.getIDs)
		}
	})

	for _, workers := range []int{4, 2} {
		t.Run(fmt.Sprintf("workers %d bounded", workers), func(t *testing.T) {
			source := newRecProfilesFake(profiles...)
			source.delay = 3 * time.Millisecond
			ranker := &recRankerFake{}
			service := NewRecommendationService(source, &recPairsFake{}, ranker.rank, false, RecommendationModeWorkers, workers)
			got, _, err := service.RecommendWithFallback(context.Background(), 1)
			if err != nil || len(got) != candidates {
				t.Fatalf("got %d profiles, err=%v", len(got), err)
			}
			if source.batchCalls != 0 || source.getCalls != 2+candidates {
				t.Fatalf("batch=%d get=%d, want 0 and %d", source.batchCalls, source.getCalls, 2+candidates)
			}
			if source.maxConcurrent < 2 || source.maxConcurrent > workers {
				t.Fatalf("max concurrent reads = %d, want 2..%d", source.maxConcurrent, workers)
			}
		})
	}
}

func TestRecommendationSkipsMissingCandidate(t *testing.T) {
	for _, mode := range []string{RecommendationModeBatch, RecommendationModeSequential, RecommendationModeWorkers} {
		t.Run(mode, func(t *testing.T) {
			profiles, pairs, _ := recommendationFixture()
			profiles.mu.Lock()
			delete(profiles.profiles, 12)
			profiles.getErr = map[int]error{12: fmt.Errorf("gone: %w", domain.ErrProfileNotFound)}
			profiles.mu.Unlock()
			service := NewRecommendationService(profiles, pairs, (&recRankerFake{}).rank, false, mode, 4)
			got, _, err := service.RecommendWithFallback(context.Background(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if want := []int{13, 11}; !reflect.DeepEqual(profileIDs(got), want) {
				t.Fatalf("order = %v, want %v", profileIDs(got), want)
			}
		})
	}
}

func TestRecommendationExclusionsBeforeRanking(t *testing.T) {
	profiles := newRecProfilesFake(
		domain.Profile{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		domain.Profile{UserID: 2, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		domain.Profile{UserID: 3, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		domain.Profile{UserID: 4, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		domain.Profile{UserID: 5, City: "Moscow", Available: false, Interests: []domain.Interest{"Go"}},
	)
	pairs := &recPairsFake{excluded: map[int]struct{}{2: {}, 3: {}}}
	ranker := &recRankerFake{}
	service := NewRecommendationService(profiles, pairs, ranker.rank, false, RecommendationModeBatch, 4)

	got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
	if err != nil || fallback {
		t.Fatalf("got err=%v fallback=%v", err, fallback)
	}
	if want := []int{4}; !reflect.DeepEqual(profileIDs(got), want) {
		t.Fatalf("result = %v, want %v", profileIDs(got), want)
	}
	if want := []int{4}; !reflect.DeepEqual(profileIDs(ranker.got), want) {
		t.Fatalf("ranker received %v, want %v", profileIDs(ranker.got), want)
	}
	if pairs.exclusionCalls != 1 || pairs.loadCalls != 0 {
		t.Fatalf("exclusionCalls=%d loadCalls=%d, want 1 and 0", pairs.exclusionCalls, pairs.loadCalls)
	}
}

func TestRecommendationWindowCapsAt100(t *testing.T) {
	profiles := []domain.Profile{{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}}}
	for id := 2; id <= 150; id++ {
		profiles = append(profiles, domain.Profile{
			UserID: id, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"},
		})
	}
	source := newRecProfilesFake(profiles...)
	source.ignoreLim = true
	ranker := &recRankerFake{}
	service := NewRecommendationService(source, &recPairsFake{}, ranker.rank, false, RecommendationModeBatch, 4)

	if _, _, err := service.RecommendWithFallback(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if source.idsLimits[0] != MaxRecommendationWindow {
		t.Fatalf("window limit = %d, want %d", source.idsLimits[0], MaxRecommendationWindow)
	}
	if len(source.batchIDCalls[0]) != MaxRecommendationWindow {
		t.Fatalf("batch ids = %d, want %d", len(source.batchIDCalls[0]), MaxRecommendationWindow)
	}
	if len(ranker.got) != MaxRecommendationWindow-1 {
		t.Fatalf("ranker candidates = %d, want %d after self filter", len(ranker.got), MaxRecommendationWindow-1)
	}
}

func TestRecommendationFallbackOnlyOnRankingFailure(t *testing.T) {
	rankingErr := errors.New("ranking unavailable")

	t.Run("rank failure with fallback enabled uses local order", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		ranker := &recRankerFake{err: rankingErr}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if !fallback {
			t.Fatal("fallback flag must be true")
		}
		if want := []int{13, 11, 12}; !reflect.DeepEqual(profileIDs(got), want) {
			t.Fatalf("local order = %v, want %v", profileIDs(got), want)
		}
	})

	t.Run("rank failure without fallback returns error", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		ranker := &recRankerFake{err: rankingErr}
		service := NewRecommendationService(profiles, pairs, ranker.rank, false, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if !errors.Is(err, rankingErr) || fallback || got != nil {
			t.Fatalf("got=%v fallback=%v err=%v", got, fallback, err)
		}
	})

	t.Run("rank success is not fallback", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		ranker := &recRankerFake{fn: func(_ context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error) {
			_ = target
			_ = candidates
			return []domain.Profile{{UserID: 11}}, nil
		}}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if err != nil || fallback {
			t.Fatalf("got=%v fallback=%v err=%v", profileIDs(got), fallback, err)
		}
		if want := []int{11}; !reflect.DeepEqual(profileIDs(got), want) {
			t.Fatalf("order = %v, want %v", profileIDs(got), want)
		}
	})

	t.Run("local ranking mode reports fallback", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		service := NewRecommendationService(profiles, pairs, nil, false, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if err != nil || !fallback {
			t.Fatalf("got=%v fallback=%v err=%v", profileIDs(got), fallback, err)
		}
		if want := []int{13, 11, 12}; !reflect.DeepEqual(profileIDs(got), want) {
			t.Fatalf("order = %v, want %v", profileIDs(got), want)
		}
	})

	t.Run("filter error is not ranking fallback", func(t *testing.T) {
		profiles, _, _ := recommendationFixture()
		pairs := &recPairsFake{err: errors.New("exclusions failed")}
		ranker := &recRankerFake{}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if err == nil || fallback || got != nil || ranker.calls != 0 {
			t.Fatalf("got=%v fallback=%v err=%v ranker=%d", got, fallback, err, ranker.calls)
		}
	})

	t.Run("candidate read error is not fallback", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		profiles.batchErr = errors.New("db read failed")
		ranker := &recRankerFake{}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
		if err == nil || fallback || got != nil || ranker.calls != 0 {
			t.Fatalf("got=%v fallback=%v err=%v ranker=%d", got, fallback, err, ranker.calls)
		}
	})

	t.Run("canceled rank never falls back", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ranker := &recRankerFake{fn: func(context.Context, domain.Profile, []domain.Profile) ([]domain.Profile, error) {
			cancel()
			return nil, rankingErr
		}}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		got, fallback, err := service.RecommendWithFallback(ctx, 1)
		if !errors.Is(err, context.Canceled) || fallback || got != nil {
			t.Fatalf("got=%v fallback=%v err=%v", got, fallback, err)
		}
	})
}

func TestRecommendationCancellation(t *testing.T) {
	t.Run("pre-canceled context", func(t *testing.T) {
		profiles, pairs, _ := recommendationFixture()
		ranker := &recRankerFake{}
		service := NewRecommendationService(profiles, pairs, ranker.rank, true, RecommendationModeBatch, 4)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		got, fallback, err := service.RecommendWithFallback(ctx, 1)
		if !errors.Is(err, context.Canceled) || fallback || got != nil {
			t.Fatalf("got=%v fallback=%v err=%v", got, fallback, err)
		}
		if sourceCalls := profiles.getCalls + profiles.idsCalls + profiles.batchCalls; sourceCalls != 0 {
			t.Fatalf("source calls = %d, want 0", sourceCalls)
		}
		if ranker.calls != 0 {
			t.Fatalf("ranker calls = %d, want 0", ranker.calls)
		}
	})

	for _, mode := range []string{RecommendationModeSequential, RecommendationModeWorkers} {
		t.Run("cancel during "+mode+" candidate reads", func(t *testing.T) {
			profiles, pairs, _ := recommendationFixture()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			profiles.onGet = func(_ context.Context, userID int) {
				if userID != 1 {
					cancel()
				}
			}
			ranker := &recRankerFake{}
			service := NewRecommendationService(profiles, pairs, ranker.rank, true, mode, 4)
			got, fallback, err := service.RecommendWithFallback(ctx, 1)
			if !errors.Is(err, context.Canceled) || fallback || got != nil {
				t.Fatalf("got=%v fallback=%v err=%v", got, fallback, err)
			}
			if ranker.calls != 0 {
				t.Fatalf("ranker calls = %d, want 0", ranker.calls)
			}
		})
	}
}

func TestRecommendationUnknownMode(t *testing.T) {
	profiles, pairs, _ := recommendationFixture()
	service := NewRecommendationService(profiles, pairs, nil, false, "parallel", 4)
	if _, _, err := service.RecommendWithFallback(context.Background(), 1); err == nil {
		t.Fatal("expected unknown mode error")
	}
}
