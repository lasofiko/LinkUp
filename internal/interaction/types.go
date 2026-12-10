package interaction

import (
	"context"
	"errors"
)

var (
	ErrSameUser    = errors.New("interaction requires two different users")
	ErrStatePair   = errors.New("state belongs to another pair")
	ErrInvalidPair = errors.New("invalid canonical pair")
	ErrPairBlocked = errors.New("pair is blocked")
)

// Pair is a canonical, unordered identity for one interaction between two users.
// FirstUserID is always smaller than SecondUserID.
type Pair struct {
	FirstUserID  int
	SecondUserID int
}

func NewPair(userID, otherUserID int) (Pair, error) {
	if userID == otherUserID {
		return Pair{}, ErrSameUser
	}
	if userID > otherUserID {
		userID, otherUserID = otherUserID, userID
	}
	return Pair{FirstUserID: userID, SecondUserID: otherUserID}, nil
}

// State — общий тип результата пары: направленные лайки, блокировка
// и сохранённый match (активность и ID). A zero State means that there
// has been no interaction yet. MatchID is zero while the pair has no
// stored match.
type State struct {
	Pair             Pair
	FirstLikesSecond bool
	SecondLikesFirst bool
	Blocked          bool
	MatchActive      bool
	MatchID          int64
}

func (s State) HasLike(fromUserID, toUserID int) bool {
	if fromUserID == s.Pair.FirstUserID && toUserID == s.Pair.SecondUserID {
		return s.FirstLikesSecond
	}
	if fromUserID == s.Pair.SecondUserID && toUserID == s.Pair.FirstUserID {
		return s.SecondLikesFirst
	}
	return false
}

func (s State) IsMutual() bool {
	return !s.Blocked && s.FirstLikesSecond && s.SecondLikesFirst
}

// Reader is the only dependency needed by candidate filtering (contract B).
type Reader interface {
	Load(ctx context.Context, pair Pair) (State, bool, error)
}

// ContextReader extends the LR2 contract without breaking legacy stores.
type ContextReader interface {
	LoadContext(ctx context.Context, pair Pair) (State, bool, error)
}

func ReadState(ctx context.Context, reader Reader, pair Pair) (State, bool, error) {
	if err := ctx.Err(); err != nil {
		return State{}, false, err
	}
	if contextual, ok := reader.(ContextReader); ok {
		return contextual.LoadContext(ctx, pair)
	}
	return reader.Load(pair)
}

// ValidatePair protects storage boundaries without changing the LR2 NewPair contract.
func ValidatePair(pair Pair) error {
	if pair.FirstUserID <= 0 || pair.FirstUserID >= pair.SecondUserID {
		return ErrInvalidPair
	}
	return nil
}

// ValidateUpdate prevents a stale write from undoing a committed block.
func ValidateUpdate(pair Pair, previous, next State) error {
	if err := ValidatePair(pair); err != nil {
		return err
	}
	if next.Pair != pair || (previous.Pair != (Pair{}) && previous.Pair != pair) {
		return ErrStatePair
	}
	if previous.Blocked && previous != next {
		return ErrPairBlocked
	}
	return nil
}

// Store is the dependency used by the reaction command (contract C).
// Save receives a fully formed state and must not partially mutate storage on error.
type Store interface {
	Reader
	Save(ctx context.Context, state State) error
}

// Commander is the transactional command dependency: Update performs an
// atomic read-modify-write of one pair state. apply is called with the
// current state inside the pair guard; returning changed=false skips the
// write. The returned state is the persisted one (including a newly
// assigned MatchID when the store saves matches).
type Commander interface {
	Update(
		ctx context.Context,
		pair Pair,
		apply func(State) (State, bool, error),
	) (State, error)
}
