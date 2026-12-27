package collabv1

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// stubRequirements is an in-memory authoritative RequirementReader for
// contract and integration tests. It records calls so fail-closed and
// isolation ordering can be asserted.
type stubRequirements struct {
	mu        sync.RWMutex
	infos     map[uuid.UUID]RequirementInfo
	err       *Error
	calls     int
	transform func(call int, info RequirementInfo) (RequirementInfo, *Error)
}

func newStubRequirements() *stubRequirements {
	return &stubRequirements{infos: map[uuid.UUID]RequirementInfo{}}
}

func (s *stubRequirements) set(info RequirementInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.infos[info.ID] = info
}

func (s *stubRequirements) add(id uuid.UUID, scope Scope, state string, rev int64, editable bool) {
	s.set(RequirementInfo{ID: id, Scope: scope, State: state, Rev: rev, Editable: editable})
}

func (s *stubRequirements) setTransform(fn func(call int, info RequirementInfo) (RequirementInfo, *Error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transform = fn
}

func (s *stubRequirements) LoadRequirement(_ context.Context, id uuid.UUID) (RequirementInfo, *Error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	err := s.err
	info, ok := s.infos[id]
	transform := s.transform
	s.mu.Unlock()
	if err != nil {
		return RequirementInfo{}, err
	}
	if !ok {
		return RequirementInfo{}, ErrNotFound()
	}
	if transform != nil {
		return transform(call, info)
	}
	return info, nil
}

func (s *stubRequirements) callCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.calls
}
