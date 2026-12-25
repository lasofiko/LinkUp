package profilemock

import (
	"context"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type profileResponse struct {
	UserID    int      `json:"user_id"`
	City      string   `json:"city"`
	Interests []string `json:"interests"`
	Available bool     `json:"available"`
}

// demoProfileSource provides the fixed profiles used in HTTP dependency tests.
type demoProfileSource struct{}

func (demoProfileSource) GetProfile(ctx context.Context, userID int) (domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, err
	}
	p := domain.Profile{UserID: userID, City: "Moscow", Available: true, Interests: []domain.Interest{}}
	switch userID {
	case 1:
		p.Interests = []domain.Interest{"Go", "Music"}
	case 2:
		p.Interests = []domain.Interest{"Go"}
	case 3:
		p.Available = false
	case 4, 5:
		// Available profiles without interests in the HTTP fixture.
	default:
		return domain.Profile{}, domain.ErrProfileNotFound
	}
	return p, nil
}
