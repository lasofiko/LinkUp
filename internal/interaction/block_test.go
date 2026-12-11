package interaction

import (
	"errors"
	"testing"
)

func TestApplyBlock(t *testing.T) {
	pair := Pair{FirstUserID: 1, SecondUserID: 2}
	for _, before := range []State{
		{},
		{Pair: pair, FirstLikesSecond: true},
		{Pair: pair, FirstLikesSecond: true, SecondLikesFirst: true},
	} {
		want := before
		want.Pair = pair
		want.Blocked = true
		next, changed, err := ApplyBlock(before, pair)
		if err != nil || !changed || next != want || next.IsMutual() {
			t.Fatalf("block %+v: %+v, changed=%v, err=%v", before, next, changed, err)
		}
		again, changed, err := ApplyBlock(next, pair)
		if err != nil || changed || again != next {
			t.Fatalf("repeat: %+v, changed=%v, err=%v", again, changed, err)
		}
	}
	if _, _, err := ApplyBlock(State{}, Pair{}); !errors.Is(err, ErrInvalidPair) {
		t.Fatalf("invalid pair: %v", err)
	}
	if _, _, err := ApplyBlock(State{Pair: Pair{FirstUserID: 1, SecondUserID: 3}}, pair); !errors.Is(err, ErrStatePair) {
		t.Fatalf("wrong pair: %v", err)
	}
}
