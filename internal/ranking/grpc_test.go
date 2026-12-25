package ranking_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/ranking"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type controlledServer struct {
	pb.UnimplementedRankingServer
	ids      []int64
	fail     error
	accepted chan struct{}
	release  chan struct{}
}

func (s *controlledServer) Ping(context.Context, *pb.PingRequest) (*pb.PingResponse, error) {
	return &pb.PingResponse{Ready: true}, nil
}
func (s *controlledServer) Rank(ctx context.Context, req *pb.RankRequest) (*pb.RankResponse, error) {
	if s.accepted != nil {
		select {
		case s.accepted <- struct{}{}:
		default:
		}
	}
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	if s.fail != nil {
		return nil, s.fail
	}
	return &pb.RankResponse{UserIds: s.ids}, nil
}
func serve(t *testing.T, addr string, impl pb.RankingServer) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.MaxRecvMsgSize(ranking.MaxMessageBytes))
	pb.RegisterRankingServer(server, impl)
	finished := make(chan struct{})
	go func() { _ = server.Serve(listener); close(finished) }()
	return listener.Addr().String(), func() { server.Stop(); _ = listener.Close(); <-finished }
}
func target() domain.Profile {
	return domain.Profile{UserID: 1, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "Music"}}
}
func candidates() []domain.Profile {
	return []domain.Profile{
		{UserID: 2, City: "Moscow", Available: true, Interests: []domain.Interest{"Go", "Chess"}},
		{UserID: 3, City: "Moscow", Available: true, Interests: []domain.Interest{"Go"}},
	}
}
func newClient(t *testing.T, addr string) *ranking.Client {
	t.Helper()
	c, err := ranking.NewClient(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}
func TestRealGRPCRankingJaccardAndPing(t *testing.T) {
	addr, stop := serve(t, "127.0.0.1:0", ranking.Service{})
	defer stop()
	client := newClient(t, addr)
	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := client.Rank(context.Background(), target(), candidates())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].UserID != 3 || got[1].UserID != 2 {
		t.Fatalf("order: %+v", got)
	}
}

// Exercise the RPC service without the client's local pre-sort.
func TestRankSharedCountJaccardAndID(t *testing.T) {
	svc := ranking.Service{}
	req := &pb.RankRequest{
		TargetInterests: []string{"Go", "Music"},
		Candidates: []*pb.Candidate{
			{UserId: 2, Interests: []string{"go", "chess"}},
			{UserId: 4, Interests: []string{"music"}},
			{UserId: 3, Interests: []string{" Go "}},
			{UserId: 5, Interests: []string{"go", "music", "chess"}},
		},
	}
	resp, err := svc.Rank(context.Background(), req)
	if err != nil || !slices.Equal(resp.GetUserIds(), []int64{5, 3, 4, 2}) {
		t.Fatalf("order=%v, err=%v", resp.GetUserIds(), err)
	}

	// Empty sets have no shared interests, so only ID determines the order.
	req.TargetInterests = nil
	req.Candidates[1].Interests = nil
	resp, err = svc.Rank(context.Background(), req)
	if err != nil || !slices.Equal(resp.GetUserIds(), []int64{2, 3, 4, 5}) {
		t.Fatalf("zero overlap order=%v, err=%v", resp.GetUserIds(), err)
	}
}

type countingServer struct {
	ranking.Service
	calls atomic.Int32
}

func (s *countingServer) Rank(ctx context.Context, req *pb.RankRequest) (*pb.RankResponse, error) {
	s.calls.Add(1)
	return s.Service.Rank(ctx, req)
}

func TestGRPCClientBatchesByCountAndMessageSize(t *testing.T) {
	for _, tt := range []struct {
		name           string
		candidateCount int
		largeFeatures  bool
	}{
		{"candidate count", ranking.MaxCandidates + 1, false},
		{"encoded size", 10, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			impl := new(countingServer)
			addr, stop := serve(t, "127.0.0.1:0", impl)
			defer stop()
			client := newClient(t, addr)
			targetProfile := target()
			profiles := make([]domain.Profile, 0, tt.candidateCount)
			for i := tt.candidateCount; i > 0; i-- {
				interests := []domain.Interest{"Go"}
				if i%2 == 0 {
					interests = append(interests, "Music")
				}
				if tt.largeFeatures {
					for j := len(interests); j < domain.MaxProfileInterests; j++ {
						interests = append(interests, domain.Interest(fmt.Sprintf("%03d%s", j, strings.Repeat("x", domain.MaxInterestBytes-3))))
					}
				}
				profiles = append(profiles, domain.Profile{UserID: i + 1, City: "Moscow", Available: true, Interests: interests})
			}
			got, err := client.Rank(context.Background(), targetProfile, profiles)
			if err != nil {
				t.Fatal(err)
			}
			want := matching.MatchCandidates(targetProfile, profiles)
			if !slices.EqualFunc(got, want, func(a, b domain.Profile) bool { return a.UserID == b.UserID }) {
				t.Fatalf("ranking returned %d candidates in the wrong order, expected %d in global order", len(got), len(want))
			}
			if impl.calls.Load() < 2 {
				t.Fatal("ranking request was not split into batches")
			}
		})
	}
}

func TestLegacyProfileUsesLocalRankingInStrictMode(t *testing.T) {
	impl := new(countingServer)
	addr, stop := serve(t, "127.0.0.1:0", impl)
	defer stop()
	client := newClient(t, addr)
	profiles := candidates()
	profiles[0].Interests = append(profiles[0].Interests, domain.Interest(strings.Repeat("x", domain.MaxInterestBytes+1)))
	profiles = append(profiles, target())
	discovery := matching.NewRPCDiscoveryService(memory.NewProfiles(profiles), client.Rank)
	result, fallback, err := discovery.RecommendWithFallback(context.Background(), target().UserID)
	if err != nil || !fallback || len(result) != 2 || result[0].UserID != 3 || result[1].UserID != 2 {
		t.Fatalf("legacy discovery: result=%+v fallback=%v err=%v", result, fallback, err)
	}
	if impl.calls.Load() != 0 {
		t.Fatal("unsupported legacy profile was sent to ranking")
	}
}
func TestGRPCServerRejectsInvalidBatch(t *testing.T) {
	addr, stop := serve(t, "127.0.0.1:0", ranking.Service{})
	defer stop()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close connection: %v", err)
		}
	}()
	raw := pb.NewRankingClient(conn)
	bad := []*pb.RankRequest{
		{TargetInterests: []string{"go"}, Candidates: []*pb.Candidate{{UserId: 2}, {UserId: 2}}},
		{TargetInterests: []string{"go"}, Candidates: []*pb.Candidate{{UserId: 0}}},
		{TargetInterests: []string{"go"}, Candidates: []*pb.Candidate{{UserId: 2, Interests: []string{"go", " GO "}}}},
		{TargetInterests: []string{""}},
	}
	tooMany := &pb.RankRequest{TargetInterests: []string{"go"}}
	for i := 0; i < 101; i++ {
		tooMany.Candidates = append(tooMany.Candidates, &pb.Candidate{UserId: int64(i + 1)})
	}
	bad = append(bad, tooMany)
	for i, req := range bad {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := raw.Rank(ctx, req)
		cancel()
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("case %d: error=%v", i, err)
		}
	}
}
func TestGRPCClientRejectsCorruptPermutation(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int64
	}{
		{"missing", []int64{2}}, {"duplicate", []int64{2, 2}}, {"unknown", []int64{2, 999}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, stop := serve(t, "127.0.0.1:0", &controlledServer{ids: tc.ids})
			defer stop()
			_, err := newClient(t, addr).Rank(context.Background(), target(), candidates())
			if !errors.Is(err, ranking.ErrInvalidPermutation) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
func TestGRPCDeadlineAndParentCancellation(t *testing.T) {
	held := &controlledServer{accepted: make(chan struct{}, 1), release: make(chan struct{})}
	addr, stop := serve(t, "127.0.0.1:0", held)
	defer stop()
	client := newClient(t, addr)
	started := time.Now()
	_, err := client.Rank(context.Background(), target(), candidates())
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("want deadline, got %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("RPC missed its 300ms child budget")
	}
	select {
	case <-held.accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("deadline request was not accepted")
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := client.Rank(ctx, target(), candidates()); done <- err }()
	select {
	case <-held.accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("RPC was not accepted")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled RPC kept waiting")
	}
}
func TestFallbackAndRecovery(t *testing.T) {
	broken := &controlledServer{fail: status.Error(codes.Unavailable, "injected refusal")}
	addr, stop := serve(t, "127.0.0.1:0", broken)
	defer stop()
	client := newClient(t, addr)
	repo := memory.NewProfiles(append([]domain.Profile{target()}, candidates()...))
	service := matching.NewFallbackDiscoveryService(repo, client.Rank)
	got, fallback, err := service.RecommendWithFallback(context.Background(), 1)
	if err != nil || !fallback || len(got) != 2 || got[0].UserID != 3 {
		t.Fatalf("fallback=%v got=%v err=%v", fallback, got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, fallback, err = service.RecommendWithFallback(ctx, 1)
	if !errors.Is(err, context.Canceled) || fallback {
		t.Fatalf("canceled parent: fallback=%v err=%v", fallback, err)
	}

	stop()
	liveAddr, stop2 := serve(t, addr, ranking.Service{})
	defer stop2()
	if liveAddr != addr {
		t.Fatalf("wrong restart address: %s", liveAddr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, fallback, err = service.RecommendWithFallback(context.Background(), 1)
		if err == nil && !fallback && len(got) == 2 && got[0].UserID == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no recovery: %v fallback=%v", err, fallback)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
