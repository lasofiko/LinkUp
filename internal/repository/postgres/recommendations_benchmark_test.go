package postgres

import (
	"context"
	"testing"

	"github.com/lasofiko/LinkUp/internal/domain"
	"golang.org/x/sync/errgroup"
)

func BenchmarkRecommendationFeatureReads(b *testing.B) {
	db, _, _ := setupDiscoveryBenchmark(b)
	repo := NewProfileRepository(db)
	ctx := context.Background()
	ids, err := repo.ListProfileIDs(ctx, 100)
	if err != nil {
		b.Fatal(err)
	}
	if len(ids) != 100 {
		b.Fatalf("window ids = %d, want 100", len(ids))
	}

	b.Run("sequential", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var profiles []domain.Profile
			for _, id := range ids {
				profile, err := repo.GetProfile(ctx, id)
				if err != nil {
					b.Fatal(err)
				}
				profiles = append(profiles, profile)
			}
			if len(profiles) != len(ids) {
				b.Fatalf("profiles = %d, want %d", len(profiles), len(ids))
			}
		}
	})

	for _, workers := range []int{4, 8} {
		name := "workers-" + string(rune('0'+workers))
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				results := make([]domain.Profile, len(ids))
				group, groupCtx := errgroup.WithContext(ctx)
				group.SetLimit(workers)
				for index := range ids {
					index := index
					group.Go(func() error {
						profile, err := repo.GetProfile(groupCtx, ids[index])
						if err != nil {
							return err
						}
						results[index] = profile
						return nil
					})
				}
				if err := group.Wait(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	b.Run("batch", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			profiles, err := repo.ListProfilesByIDs(ctx, ids)
			if err != nil {
				b.Fatal(err)
			}
			if len(profiles) != len(ids) {
				b.Fatalf("profiles = %d, want %d", len(profiles), len(ids))
			}
		}
	})
}
