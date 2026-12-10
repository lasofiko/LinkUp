package interaction

// ApplyBlock is the same pure transition for the memory and PostgreSQL stores.
// A block never changes existing reactions and cannot be undone by this API.
func ApplyBlock(state State, pair Pair) (State, bool, error) {
	if err := ValidatePair(pair); err != nil {
		return State{}, false, err
	}
	if state.Pair != (Pair{}) && state.Pair != pair {
		return State{}, false, ErrStatePair
	}
	if state.Blocked {
		return state, false, nil
	}
	state.Pair = pair
	state.Blocked = true
	return state, true, nil
}
