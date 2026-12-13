// Package testutil provides a real gRPC ranking server test double with an
// accepted-request barrier and release signal for cross-package shutdown tests.
package testutil

import (
	"context"
	"sync"

	"github.com/lasofiko/LinkUp/internal/ranking"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc/status"
)

// HeldRanking responds to Ping immediately but holds Rank until Release.
// Wait for <-Accepted before starting shutdown, then call Unblock to release it.
type HeldRanking struct {
	pb.UnimplementedRankingServer
	Accepted     chan struct{}
	Release      chan struct{}
	acceptedOnce sync.Once
	releaseOnce  sync.Once
}

func NewHeldRanking() *HeldRanking {
	return &HeldRanking{Accepted: make(chan struct{}), Release: make(chan struct{})}
}

func (h *HeldRanking) Ping(ctx context.Context, req *pb.PingRequest) (*pb.PingResponse, error) {
	return (ranking.Service{}).Ping(ctx, req)
}
func (h *HeldRanking) Rank(ctx context.Context, req *pb.RankRequest) (*pb.RankResponse, error) {
	h.acceptedOnce.Do(func() { close(h.Accepted) })
	select {
	case <-h.Release:
		return (ranking.Service{}).Rank(ctx, req)
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}
func (h *HeldRanking) Unblock() { h.releaseOnce.Do(func() { close(h.Release) }) }
