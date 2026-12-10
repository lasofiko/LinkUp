package interaction

import (
	"context"
	"sync"
)

type Memory struct {
	mu     sync.RWMutex
	states map[Pair]State
}

var (
	_ Reader = (*Memory)(nil)
	_ Store  = (*Memory)(nil)
)

func NewMemory() *Memory {
	return &Memory{states: make(map[Pair]State)}
}

func (m *Memory) Load(ctx context.Context, pair Pair) (State, bool, error) {
	if err := ctx.Err(); err != nil {
		return State{}, false, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	state, found := m.states[pair]
	return state, found, nil
}

func (m *Memory) Save(ctx context.Context, state State) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.states[state.Pair] = state
	return nil
}

type FailingSave struct {
	*Memory
	Err error
}

var _ Store = FailingSave{}

func (s FailingSave) Save(context.Context, State) error {
	return s.Err
}
