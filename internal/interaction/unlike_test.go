package interaction

import (
	"errors"
	"testing"
)

func TestApplyUnlike(t *testing.T) {
	pair, err := NewPair(1, 2)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("removes own like and keeps the other direction", func(t *testing.T) {
		state := State{Pair: pair, FirstLikesSecond: true, SecondLikesFirst: true}
		next, changed, err := ApplyUnlike(state, 1, 2)
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		want := State{Pair: pair, SecondLikesFirst: true}
		if next != want {
			t.Fatalf("got %+v, want %+v", next, want)
		}
		if next.IsMutual() {
			t.Fatal("pair must stop being mutual")
		}
	})

	t.Run("second direction", func(t *testing.T) {
		state := State{Pair: pair, FirstLikesSecond: true, SecondLikesFirst: true}
		next, changed, err := ApplyUnlike(state, 2, 1)
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		want := State{Pair: pair, FirstLikesSecond: true}
		if next != want {
			t.Fatalf("got %+v, want %+v", next, want)
		}
	})

	t.Run("repeat is a no-op", func(t *testing.T) {
		state := State{Pair: pair, SecondLikesFirst: true}
		next, changed, err := ApplyUnlike(state, 1, 2)
		if err != nil || changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		if next != state {
			t.Fatalf("state changed: %+v", next)
		}
	})

	t.Run("missing reaction is a no-op", func(t *testing.T) {
		next, changed, err := ApplyUnlike(State{}, 1, 2)
		if err != nil || changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		if next.Pair != pair {
			t.Fatalf("pair not canonical: %+v", next)
		}
	})

	t.Run("self pair", func(t *testing.T) {
		if _, _, err := ApplyUnlike(State{}, 1, 1); !errors.Is(err, ErrSameUser) {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("state of another pair", func(t *testing.T) {
		other, err := NewPair(1, 3)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := ApplyUnlike(State{Pair: other, FirstLikesSecond: true}, 1, 2); !errors.Is(err, ErrStatePair) {
			t.Fatalf("got %v", err)
		}
	})
}
