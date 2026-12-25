package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
)

type pairStoreFixture map[interaction.Pair]interaction.State

var _ interaction.Reader = pairStoreFixture{}

func (s pairStoreFixture) Load(_ context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	state, found := s[pair]
	return state, found, nil
}

func TestPairDiscoveryReadsSavedChanges(t *testing.T) {
	profiles := memory.NewProfiles([]domain.Profile{
		{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		{UserID: 2, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
		{UserID: 3, City: "Moscow", Available: false, Interests: []domain.Interest{"Go"}},
		{UserID: 4, City: "Other", Available: true, Interests: []domain.Interest{"Go"}},
	})
	store := memory.NewPairStore()
	service := NewPairDiscoveryService(matching.NewDiscoveryService(profiles), store)
	check := func(userID, want int) {
		t.Helper()
		got, err := service.Discover(context.Background(), userID)
		if err != nil || got == nil || len(got) != want {
			t.Fatalf("user %d: got %#v, %v; want %d candidates", userID, got, err, want)
		}
		if want == 1 && got[0].UserID != 3-userID {
			t.Fatalf("unexpected candidate: %#v", got)
		}
	}
	check(1, 1)
	check(2, 1)
	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range [][2]int{{1, 2}, {2, 1}, {1, 2}, {2, 1}} {
		next, err := store.Update(context.Background(), pair, func(state interaction.State) (interaction.State, bool, error) {
			return interaction.ApplyLike(state, command[0], command[1])
		})
		if err != nil {
			t.Fatal(err)
		}
		check(1, 0)
		if next.IsMutual() {
			check(2, 0)
		} else {
			check(2, 1)
		}
	}
}

type failingPairCandidates struct{ err error }

func (s failingPairCandidates) RecommendFiltered(context.Context, int, matching.CandidateFilter) ([]domain.Profile, bool, error) {
	return nil, false, s.err
}

func TestPairDiscoverySearchError(t *testing.T) {
	root := errors.New("search failed")
	service := NewPairDiscoveryService(failingPairCandidates{root}, nil)
	got, err := service.Discover(context.Background(), 1)
	if got != nil || !errors.Is(err, root) {
		t.Fatalf("got %#v, %v; want original search error", got, err)
	}
}

type pairReaderStub struct {
	state interaction.State
	found bool
	err   error
}

func (r *pairReaderStub) Load(_ context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	return r.state, r.found, r.err
}

func TestPairCandidatesStates(t *testing.T) {
	pair, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name                      string
		found, outgoing, incoming bool
		wantA, wantB              int
	}{
		{"before likes", false, false, false, 1, 1},
		{"one like", true, true, false, 0, 1},
		{"match", true, true, true, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reader := &pairReaderStub{state: interaction.State{Pair: pair, FirstLikesSecond: tt.outgoing, SecondLikesFirst: tt.incoming}, found: tt.found}
			profiles := []domain.Profile{{UserID: 1, Available: true, Interests: []domain.Interest{"Go"}}, {UserID: 2, Available: true, Interests: []domain.Interest{"Go"}}, {UserID: 3}}
			for _, side := range []struct{ id, want int }{{1, tt.wantA}, {2, tt.wantB}} {
				got, err := FilterPairCandidates(context.Background(), side.id, profiles, reader)
				if err != nil {
					t.Fatal(err)
				}
				if got == nil || len(got) != side.want {
					t.Fatalf("user %d: got %#v, want length %d", side.id, got, side.want)
				}
				if len(got) > 0 {
					got[0].Interests[0] = "Changed"
					again, err := FilterPairCandidates(context.Background(), side.id, profiles, reader)
					if err != nil {
						t.Fatal(err)
					}
					if again[0].Interests[0] != "Go" {
						t.Fatal("result changed source")
					}
				}
			}
		})
	}
}

func TestPairCandidatesReadErrors(t *testing.T) {
	root := errors.New("read failed")
	for _, reader := range []*pairReaderStub{
		{err: root},
		{found: true, state: interaction.State{Pair: interaction.Pair{FirstUserID: 1, SecondUserID: 3}}},
	} {
		got, err := FilterPairCandidates(context.Background(), 1, []domain.Profile{{UserID: 2, Available: true}}, reader)
		if got != nil || err == nil {
			t.Fatalf("expected error and nil result, got %#v, %v", got, err)
		}
		if reader.err != nil && !errors.Is(err, root) {
			t.Fatal("lost source error")
		}
		if reader.err == nil && !errors.Is(err, interaction.ErrStatePair) {
			t.Fatal("lost pair error")
		}
	}
}

func TestPairCandidatesRepeatedTransitions(t *testing.T) {
	reader := &pairReaderStub{}
	profiles := []domain.Profile{{UserID: 1, Available: true}, {UserID: 2, Available: true}}
	for _, command := range [][2]int{{1, 2}, {2, 1}, {1, 2}, {2, 1}} {
		next, changed, err := interaction.ApplyLike(reader.state, command[0], command[1])
		if err != nil {
			t.Fatal(err)
		}
		if reader.state.IsMutual() && changed {
			t.Fatal("repeated like changed mutual state")
		}
		reader.state, reader.found = next, true
		for _, id := range []int{1, 2} {
			got, err := FilterPairCandidates(context.Background(), id, profiles, reader)
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if id == 2 && !next.IsMutual() {
				want = 1
			}
			if got == nil || len(got) != want {
				t.Fatalf("user %d: got %#v", id, got)
			}
		}
	}
}

type isolatedPairReader struct{ state interaction.State }

func (r isolatedPairReader) Load(_ context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	if pair == r.state.Pair {
		return r.state, true, nil
	}
	return interaction.State{}, false, nil
}

func TestPairCandidatesUnrelatedPairs(t *testing.T) {
	state, _, err := interaction.ApplyLike(interaction.State{}, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := FilterPairCandidates(context.Background(), 3, []domain.Profile{{UserID: 2, Available: true}, {UserID: 1, Available: true}}, isolatedPairReader{state: state})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].UserID != 2 || got[1].UserID != 1 {
		t.Fatalf("unrelated pair affected order or candidates: %#v", got)
	}
}

func TestPairDiscoveryFiltersCandidatesBeforeRanking(t *testing.T) {
	profiles := memory.NewProfiles([]domain.Profile{
		{UserID: 1, Available: true},
		{UserID: 2, Available: true},
		{UserID: 3, Available: true},
		{UserID: 4, Available: true},
	})
	liked, err := interaction.NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := interaction.NewPair(1, 3)
	if err != nil {
		t.Fatal(err)
	}
	store := pairStoreFixture{
		liked:   {Pair: liked, FirstLikesSecond: true},
		blocked: {Pair: blocked, Blocked: true},
	}
	rank := func(_ context.Context, _ domain.Profile, candidates []domain.Profile) ([]domain.Profile, error) {
		if len(candidates) != 1 || candidates[0].UserID != 4 {
			t.Fatalf("ranking received %#v; want only user 4", candidates)
		}
		return candidates, nil
	}
	service := NewPairDiscoveryService(matching.NewRPCDiscoveryService(profiles, rank), store)

	got, err := service.Discover(context.Background(), 1)
	if err != nil || len(got) != 1 || got[0].UserID != 4 {
		t.Fatalf("Discover() = %#v, %v; want only user 4", got, err)
	}
}

type batchPairReader struct {
	excluded       map[int]struct{}
	err            error
	exclusionCalls int
	loadCalls      int
}

func (r *batchPairReader) Load(context.Context, interaction.Pair) (interaction.State, bool, error) {
	r.loadCalls++
	return interaction.State{}, false, nil
}

func (r *batchPairReader) DiscoveryExclusions(context.Context, int) (map[int]struct{}, error) {
	r.exclusionCalls++
	return r.excluded, r.err
}

func TestPairCandidatesUsesBatchExclusions(t *testing.T) {
	reader := &batchPairReader{excluded: map[int]struct{}{3: {}}}
	candidates := make([]domain.Profile, 0, 101)
	for userID := 1; userID <= 101; userID++ {
		candidates = append(candidates, domain.Profile{UserID: userID, Available: true})
	}

	got, err := FilterPairCandidates(context.Background(), 1, candidates, reader)
	if err != nil {
		t.Fatal(err)
	}
	if reader.exclusionCalls != 1 || reader.loadCalls != 0 {
		t.Fatalf("batch reads=%d, individual loads=%d; want 1 and 0", reader.exclusionCalls, reader.loadCalls)
	}
	if len(got) != 99 {
		t.Fatalf("got %d candidates, want 99 after self and excluded candidate filtering", len(got))
	}
}

func TestPairCandidatesBatchFailureStopsDiscovery(t *testing.T) {
	failure := errors.New("cannot read pair restrictions")
	reader := &batchPairReader{err: failure}
	got, err := FilterPairCandidates(context.Background(), 1, []domain.Profile{{UserID: 2, Available: true}}, reader)
	if !errors.Is(err, failure) || got != nil || reader.loadCalls != 0 {
		t.Fatalf("batch failure: got %+v, err=%v, individual reads=%d", got, err, reader.loadCalls)
	}
}
