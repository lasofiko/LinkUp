package postgres

import (
	"context"
	"database/sql"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/usecase"
	"golang.org/x/sync/errgroup"
)

const benchmarkReadParallelism = 10

func setupDiscoveryBenchmark(b *testing.B) (*sql.DB, []domain.Profile, *PairStore) {
	b.Helper()
	db := testDB(b)
	ctx := context.Background()
	users := make([]domain.User, 0, 101)
	profiles := make([]domain.Profile, 0, 101)
	for userID := 1; userID <= 101; userID++ {
		users = append(users, domain.User{ID: userID, Name: "benchmark"})
		profiles = append(profiles, domain.Profile{
			UserID: userID, City: "Moscow", Available: true, Version: 1,
			Interests: []domain.Interest{"Go", "Music"},
		})
	}
	if err := SeedUsers(ctx, db, users); err != nil {
		b.Fatal(err)
	}
	if err := SeedProfiles(ctx, db, profiles); err != nil {
		b.Fatal(err)
	}
	for targetID := 2; targetID <= 99; targetID++ {
		pair, err := interaction.NewPair(1, targetID)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO interaction_pairs (first_user_id, second_user_id)
			VALUES ($1, $2)`, pair.FirstUserID, pair.SecondUserID); err != nil {
			b.Fatal(err)
		}
		from, to := 1, targetID
		if targetID%2 == 1 {
			from, to = to, from
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO reactions (from_user_id, to_user_id, first_user_id, second_user_id)
			VALUES ($1, $2, $3, $4)`, from, to, pair.FirstUserID, pair.SecondUserID); err != nil {
			b.Fatal(err)
		}
	}
	return db, profiles, NewPairStore(db)
}

func listProfilesWithoutInterests(ctx context.Context, db *sql.DB) ([]domain.Profile, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT user_id, city, available, version
		FROM profiles
		ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	profiles := make([]domain.Profile, 0)
	for rows.Next() {
		var profile domain.Profile
		if err := rows.Scan(&profile.UserID, &profile.City, &profile.Available, &profile.Version); err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	return profiles, rows.Err()
}

func listProfilesSequential(ctx context.Context, db *sql.DB) ([]domain.Profile, error) {
	profiles, err := listProfilesWithoutInterests(ctx, db)
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		profiles[i].Interests, err = readInterests(ctx, db, profiles[i].UserID)
		if err != nil {
			return nil, err
		}
	}
	return profiles, nil
}

func listProfilesParallel(ctx context.Context, db *sql.DB) ([]domain.Profile, error) {
	profiles, err := listProfilesWithoutInterests(ctx, db)
	if err != nil {
		return nil, err
	}
	reads, readCtx := errgroup.WithContext(ctx)
	reads.SetLimit(benchmarkReadParallelism)
	for i := range profiles {
		reads.Go(func() error {
			interests, err := readInterests(readCtx, db, profiles[i].UserID)
			if err != nil {
				return err
			}
			profiles[i].Interests = interests
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	return profiles, nil
}

type pairLoadOnly struct {
	store *PairStore
}

func (r pairLoadOnly) Load(ctx context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	return r.store.Load(ctx, pair)
}

func filterPairsParallel(ctx context.Context, userID int, candidates []domain.Profile, store *PairStore) ([]domain.Profile, error) {
	keep := make([]bool, len(candidates))
	reads, readCtx := errgroup.WithContext(ctx)
	reads.SetLimit(benchmarkReadParallelism)
	for i, candidate := range candidates {
		if candidate.UserID == userID || !candidate.Available {
			continue
		}
		pair, err := interaction.NewPair(userID, candidate.UserID)
		if err != nil {
			return nil, err
		}
		reads.Go(func() error {
			state, found, err := store.Load(readCtx, pair)
			if err != nil {
				return err
			}
			if found {
				if state.Pair != pair {
					return interaction.ErrStatePair
				}
				if state.Blocked || state.HasLike(userID, candidate.UserID) || state.IsMutual() {
					return nil
				}
			}
			keep[i] = true
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	result := make([]domain.Profile, 0, len(candidates))
	for i, candidate := range candidates {
		if keep[i] {
			result = append(result, candidate)
		}
	}
	return matching.FilterRestrictedCandidates(userID, result, nil, nil), nil
}

func BenchmarkDiscoveryRepositoryReads(b *testing.B) {
	db, candidates, store := setupDiscoveryBenchmark(b)
	ctx := context.Background()
	profiles := NewProfileRepository(db)

	b.Run("profiles/sequential_n_plus_1", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := listProfilesSequential(ctx, db); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("profiles/parallel_10_n_plus_1", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := listProfilesParallel(ctx, db); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("profiles/batch_join", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := profiles.ListProfiles(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("pairs/sequential_n_plus_1", func(b *testing.B) {
		b.ReportAllocs()
		reader := pairLoadOnly{store: store}
		for b.Loop() {
			if _, err := usecase.FilterPairCandidates(ctx, 1, candidates, reader); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("pairs/parallel_10_n_plus_1", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := filterPairsParallel(ctx, 1, candidates, store); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("pairs/batch_exclusions", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := usecase.FilterPairCandidates(ctx, 1, candidates, store); err != nil {
				b.Fatal(err)
			}
		}
	})
}
