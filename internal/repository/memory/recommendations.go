package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/lasofiko/LinkUp/internal/domain"
)

func (r *Profiles) ListProfileIDs(ctx context.Context, limit int) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 1 {
		return nil, fmt.Errorf("profile window limit must be positive: %d", limit)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]int, 0, len(r.items))
	for _, p := range r.items {
		ids = append(ids, p.UserID)
	}
	slices.Sort(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (r *Profiles) ListProfilesByIDs(ctx context.Context, ids []int) ([]domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []domain.Profile{}, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	wanted := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	out := make([]domain.Profile, 0, len(wanted))
	for _, p := range r.items {
		if _, ok := wanted[p.UserID]; !ok {
			continue
		}
		out = append(out, clone(p))
	}
	slices.SortFunc(out, func(a, b domain.Profile) int {
		return cmp.Compare(a.UserID, b.UserID)
	})
	return out, nil
}
