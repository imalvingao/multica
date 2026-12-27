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

// stubReleaseContent is an in-memory authoritative ReleaseContentReader for
// non-iteration release content kinds. It records calls and supports
// deterministic fault injection.
type stubReleaseContent struct {
	mu        sync.RWMutex
	infos     map[string]ReleaseContentInfo
	err       *Error
	calls     int
	transform func(call int, kind string, info ReleaseContentInfo) (ReleaseContentInfo, *Error)
}

func newStubReleaseContent() *stubReleaseContent {
	return &stubReleaseContent{infos: map[string]ReleaseContentInfo{}}
}

func releaseContentKey(kind string, id uuid.UUID) string { return kind + ":" + id.String() }

func (s *stubReleaseContent) set(info ReleaseContentInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.infos[releaseContentKey(info.Kind, info.ID)] = info
}

func (s *stubReleaseContent) add(kind string, id uuid.UUID, scope Scope, state string, rev int64, perm Permission) {
	s.set(ReleaseContentInfo{Kind: kind, ID: id, Scope: scope, State: state, Rev: rev, ReadPermission: perm})
}

func (s *stubReleaseContent) remove(kind string, id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.infos, releaseContentKey(kind, id))
}

func (s *stubReleaseContent) setErr(err *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *stubReleaseContent) setTransform(fn func(call int, kind string, info ReleaseContentInfo) (ReleaseContentInfo, *Error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transform = fn
}

func (s *stubReleaseContent) LoadReleaseContent(_ context.Context, kind string, id uuid.UUID) (ReleaseContentInfo, *Error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	err := s.err
	info, ok := s.infos[releaseContentKey(kind, id)]
	transform := s.transform
	s.mu.Unlock()
	if err != nil {
		return ReleaseContentInfo{}, err
	}
	if !ok {
		return ReleaseContentInfo{}, ErrNotFound()
	}
	if transform != nil {
		return transform(call, kind, info)
	}
	return info, nil
}

// LoadReleaseContentTx models a transaction-aware in-memory release content
// reader for planning PostgreSQL tests whose external content domains are
// stubs. Production readers must lock their target row in the supplied
// transaction.
func (s *stubReleaseContent) LoadReleaseContentTx(ctx context.Context, _ RequirementQueryer, kind string, id uuid.UUID) (ReleaseContentInfo, *Error) {
	return s.LoadReleaseContent(ctx, kind, id)
}

func (s *stubReleaseContent) callCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.calls
}
