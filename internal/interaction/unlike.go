package interaction

// ApplyUnlike is pure: it removes one directed like and performs no I/O.
// Changed is false when the directed like was not recorded, so revoking
// a missing reaction (including an idempotent retry) is a safe no-op.
func ApplyUnlike(state State, fromUserID, toUserID int) (next State, changed bool, err error) {
	pair, err := NewPair(fromUserID, toUserID)
	if err != nil {
		return State{}, false, err
	}

	if state.Pair != (Pair{}) && state.Pair != pair {
		return State{}, false, ErrStatePair
	}

	next = state
	next.Pair = pair
	if fromUserID == pair.FirstUserID {
		if !next.FirstLikesSecond {
			return next, false, nil
		}
		next.FirstLikesSecond = false
		return next, true, nil
	}

	if !next.SecondLikesFirst {
		return next, false, nil
	}
	next.SecondLikesFirst = false
	return next, true, nil
}
