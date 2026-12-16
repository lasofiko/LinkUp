package handler

import (
	"context"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
)

type Discovery interface {
	Discover(ctx context.Context, userID int) ([]domain.Profile, error)
}

type Reactions interface {
	React(ctx context.Context, fromUserID, toUserID int) (interaction.State, error)
}

type Pairs = interaction.Reader

type Blocks interface {
	Block(ctx context.Context, actorID, targetID int) (interaction.State, error)
}

type Unlikes interface {
	Unlike(ctx context.Context, actorID, targetID int) (interaction.State, error)
}

// BlockResponse is kept as a compatibility alias. All pair routes use PairResponse.
type BlockResponse = PairResponse

type DiscoveryItem struct {
	UserID    int      `json:"user_id"`
	City      string   `json:"city"`
	Interests []string `json:"interests"`
}

type DiscoveryResponse struct {
	Items    []DiscoveryItem `json:"items"`
	Limit    int             `json:"limit"`
	Offset   int             `json:"offset"`
	Fallback *bool           `json:"fallback,omitempty"`
}

type PairResponse struct {
	TargetID int     `json:"target_id"`
	Liked    bool    `json:"liked"`
	LikedBy  bool    `json:"liked_by"`
	Mutual   bool    `json:"mutual"`
	Blocked  bool    `json:"blocked"`
	MatchID  *string `json:"match_id"`
}

type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
