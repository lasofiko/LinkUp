package ranking

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/matching"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const RPCTimeout = 300 * time.Millisecond

var ErrInvalidPermutation = errors.New("ranking returned invalid ID permutation")
var ErrInvalidFeatures = errors.New("ranking input contains invalid features")

// Client owns one reusable ClientConn. Close it once after HTTP handlers drain.
type Client struct {
	conn *grpc.ClientConn
	stub pb.RankingClient
}

func NewClient(addr string) (*Client, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, errors.New("ranking address must not be empty")
	}
	conn, err := grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<10), grpc.MaxCallSendMsgSize(64<<10)))
	if err != nil {
		return nil, fmt.Errorf("ranking client: %w", err)
	}
	return &Client{conn: conn, stub: pb.NewRankingClient(conn)}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, RPCTimeout)
	defer cancel()
	reply, err := c.stub.Ping(call, &pb.PingRequest{})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if reply == nil || !reply.GetReady() {
		return domain.ErrNotReady
	}
	return nil
}

func normalizedInterests(values []domain.Interest) ([]string, error) {
	if len(values) > 100 {
		return nil, fmt.Errorf("%w: too many interests", ErrInvalidFeatures)
	}
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		n := strings.ToLower(strings.TrimSpace(string(value)))
		if n == "" || len(n) > 128 {
			return nil, fmt.Errorf("%w: invalid interest", ErrInvalidFeatures)
		}
		if _, ok := seen[n]; ok {
			continue
		} // Same interest is one feature, not a second vote.
		seen[n] = struct{}{}
		result = append(result, n)
	}
	slices.Sort(result)
	return result, nil
}

// ValidatePermutation enforces *exactly* the input IDs, once each, in any order.
func ValidatePermutation(input, output []int64) error {
	if len(input) != len(output) {
		return fmt.Errorf("%w: size mismatch", ErrInvalidPermutation)
	}
	seen := make(map[int64]struct{}, len(input))
	for _, id := range input {
		if id <= 0 {
			return fmt.Errorf("%w: invalid input ID", ErrInvalidPermutation)
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("%w: duplicate input ID", ErrInvalidPermutation)
		}
		seen[id] = struct{}{}
	}
	for _, id := range output {
		if _, ok := seen[id]; !ok {
			return fmt.Errorf("%w: duplicate or unknown output ID %d", ErrInvalidPermutation, id)
		}
		delete(seen, id)
	}
	if len(seen) != 0 {
		return fmt.Errorf("%w: missing output IDs", ErrInvalidPermutation)
	}
	return nil
}

func (c *Client) Rank(ctx context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The backend owns eligibility (city, available, self), not the ranking service.
	eligible := matching.MatchCandidates(target, candidates)
	if len(eligible) > MaxCandidates {
		return nil, fmt.Errorf("%w: more than %d candidates", ErrInvalidFeatures, MaxCandidates)
	}
	targetInterests, err := normalizedInterests(target.Interests)
	if err != nil {
		return nil, err
	}
	request := &pb.RankRequest{TargetInterests: targetInterests, Candidates: make([]*pb.Candidate, 0, len(eligible))}
	ids := make([]int64, 0, len(eligible))
	byID := make(map[int64]domain.Profile, len(eligible))
	for _, profile := range eligible {
		if profile.UserID <= 0 {
			return nil, fmt.Errorf("%w: nonpositive ID", ErrInvalidFeatures)
		}
		id := int64(profile.UserID)
		if _, exists := byID[id]; exists {
			return nil, fmt.Errorf("%w: duplicate ID", ErrInvalidFeatures)
		}
		interests, err := normalizedInterests(profile.Interests)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		byID[id] = profile
		request.Candidates = append(request.Candidates, &pb.Candidate{UserId: id, Interests: interests})
	}
	call, cancel := context.WithTimeout(ctx, RPCTimeout)
	defer cancel()
	response, err := c.stub.Rank(call, request)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, fmt.Errorf("%w: nil response", ErrInvalidPermutation)
	}
	if err := ValidatePermutation(ids, response.GetUserIds()); err != nil {
		return nil, err
	}
	result := make([]domain.Profile, 0, len(ids))
	for _, id := range response.GetUserIds() {
		p := byID[id]
		p.Interests = slices.Clone(p.Interests)
		result = append(result, p)
	}
	return result, nil
}
