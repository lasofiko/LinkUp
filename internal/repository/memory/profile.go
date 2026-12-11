package memory

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type Profiles struct {
	mu    sync.RWMutex
	items []domain.Profile
}

func NewProfiles(size []domain.Profile) *Profiles {
	items := make([]domain.Profile, len(size))
	for i, p := range size {
		items[i] = clone(p)
	}
	return &Profiles{items: items}
}

func (r *Profiles) GetProfile(ctx context.Context, userID int) (domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.items {
		if p.UserID == userID {
			return clone(p), nil
		}
	}
	return domain.Profile{}, fmt.Errorf("profile of user %d: %w", userID, domain.ErrProfileNotFound)
}

func (r *Profiles) ListProfiles(ctx context.Context) ([]domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.Profile, len(r.items))
	for i, p := range r.items {
		out[i] = clone(p)
	}
	return out, nil
}

func (r *Profiles) UpdateProfile(ctx context.Context, userID int, version int64, city string, interests []domain.Interest) (domain.Profile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	for i, p := range r.items {
		if p.UserID != userID {
			continue
		}
		if p.Version != version {
			return domain.Profile{}, domain.ErrVersionConflict
		}
		p.City, p.Interests, p.Version = city, slices.Clone(interests), p.Version+1
		r.items[i] = p
		return clone(p), nil
	}
	return domain.Profile{}, domain.ErrProfileNotFound
}

func clone(p domain.Profile) domain.Profile {
	p.Interests = slices.Clone(p.Interests)
	return p
}
