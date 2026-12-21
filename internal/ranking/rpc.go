package ranking

import (
	"context"
	"fmt"
	"net"
	"net/rpc"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/profileclient"
)

// Small standard-library RPC contract, with the existing ranking algorithm.
type Request struct {
	Target     domain.Profile
	Candidates []domain.Profile
}

type Service struct{}

func (Service) Ping(_ bool, reply *bool) error {
	*reply = true
	return nil
}

func (Service) Rank(req Request, reply *[]domain.Profile) error {
	*reply = matching.MatchCandidates(req.Target, req.Candidates)
	return nil
}

type Client struct{ Address string }

func (c Client) call(ctx context.Context, method string, args, reply any) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.Address)
	if err != nil {
		return fmt.Errorf("%w: %w", profileclient.ErrDependency, err)
	}
	client := rpc.NewClient(conn)
	defer func() { _ = client.Close() }()
	// Cancel the transport even if sending or receiving is blocked.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	call := client.Go("Ranking."+method, args, reply, make(chan *rpc.Call, 1))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case result := <-call.Done:
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.Error != nil {
			return fmt.Errorf("%w: %w", profileclient.ErrDependency, result.Error)
		}
		return ctx.Err()
	}
}

func (c Client) Ping(ctx context.Context) error {
	var ok bool
	if err := c.call(ctx, "Ping", true, &ok); err != nil {
		return err
	}
	if !ok {
		return domain.ErrNotReady
	}
	return nil
}

func (c Client) Rank(ctx context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error) {
	var result []domain.Profile
	err := c.call(ctx, "Rank", Request{Target: target, Candidates: candidates}, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}
