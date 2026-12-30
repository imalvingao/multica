package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RequirementRole binds one workflow role to a list of assigned user ids.
type RequirementRole struct {
	Role  string   `json:"role"`
	Users []string `json:"users"`
}

// RequirementRecord is the persisted representation of one requirement pinned
// to a template version. Template bindings (template_id, template_version,
// template_rev) are immutable after creation.
type RequirementRecord struct {
	ID              string
	Scope           Scope
	Type            string
	TemplateID      string
	TemplateVersion int64
	TemplateRev     int64
	Title           string
	Owner           string
	Priority        string
	Values          map[string]any
	Roles           []RequirementRole
	State           string
	CurrentBaseline string
	HandoverLockID  string
	ArchivedAt      *time.Time
	ArchivedBy      string
	Rev             int64
	CreatedBy       string
	UpdatedBy       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Archived reports whether the requirement has been soft archived.
func (r RequirementRecord) Archived() bool { return r.ArchivedAt != nil }

// RequirementView is the API representation of a requirement. Field visibility
// follows the pinned template state's visible_fields (empty means all fields
// are visible). title and roles are always included.
type RequirementView struct {
	ID              string            `json:"id"`
	Scope           Scope             `json:"scope"`
	Type            string            `json:"type"`
	TemplateID      string            `json:"template_id"`
	TemplateVersion int64             `json:"template_version"`
	TemplateRev     int64             `json:"template_rev"`
	Title           string            `json:"title"`
	Owner           *string           `json:"owner"`
	Priority        *string           `json:"priority"`
	Values          map[string]any    `json:"values"`
	Roles           []RequirementRole `json:"roles"`
	State           string            `json:"state"`
	CurrentBaseline *string           `json:"current_baseline"`
	HandoverLocked  bool              `json:"handover_locked"`
	HandoverID      string            `json:"handover_id,omitempty"`
	Archived        bool              `json:"archived"`
	Rev             int64             `json:"rev"`
	CreatedBy       string            `json:"created_by"`
	UpdatedBy       string            `json:"updated_by"`
	CreatedAt       string            `json:"created_at"`
	UpdatedAt       string            `json:"updated_at"`
}

// View renders a requirement for the given state definition, filtering hidden
// fields. An empty visible_fields list on a resolved state means all fields are
// visible; a nil state definition (unknown template state) hides optional
// fields instead of widening visibility.
func (r RequirementRecord) View(st *StateDef) RequirementView {
	visible := map[string]bool{}
	allVisible := false
	if st != nil {
		if len(st.VisibleFields) == 0 {
			allVisible = true
		} else {
			for _, f := range st.VisibleFields {
				visible[f] = true
			}
		}
	}
	show := func(field string) bool { return allVisible || visible[field] }
	view := RequirementView{
		ID:              r.ID,
		Scope:           r.Scope,
		Type:            r.Type,
		TemplateID:      r.TemplateID,
		TemplateVersion: r.TemplateVersion,
		TemplateRev:     r.TemplateRev,
		Title:           r.Title,
		Values:          map[string]any{},
		Roles:           cloneRequirementRoles(r.Roles),
		State:           r.State,
		HandoverLocked:  r.HandoverLockID != "",
		HandoverID:      r.HandoverLockID,
		Archived:        r.Archived(),
		Rev:             r.Rev,
		CreatedBy:       r.CreatedBy,
		UpdatedBy:       r.UpdatedBy,
		CreatedAt:       formatTime(r.CreatedAt),
		UpdatedAt:       formatTime(r.UpdatedAt),
	}
	if r.CurrentBaseline != "" {
		cb := r.CurrentBaseline
		view.CurrentBaseline = &cb
	}
	if r.Owner != "" && show("owner") {
		owner := r.Owner
		view.Owner = &owner
	}
	if r.Priority != "" && show("priority") {
		priority := r.Priority
		view.Priority = &priority
	}
	for key, val := range r.Values {
		if !show(key) || key == "title" || key == "owner" || key == "priority" {
			continue
		}
		view.Values[key] = val
	}
	return view
}

func cloneRequirementRoles(roles []RequirementRole) []RequirementRole {
	out := make([]RequirementRole, 0, len(roles))
	for _, role := range roles {
		out = append(out, RequirementRole{Role: role.Role, Users: dedupeStrings(role.Users)})
	}
	return out
}

func cloneValues(values map[string]any) map[string]any {
	out := map[string]any{}
	if len(values) == 0 {
		return out
	}
	data, err := json.Marshal(values)
	if err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func cloneRequirementRecord(rec RequirementRecord) RequirementRecord {
	rec.Values = cloneValues(rec.Values)
	rec.Roles = cloneRequirementRoles(rec.Roles)
	if rec.ArchivedAt != nil {
		t := *rec.ArchivedAt
		rec.ArchivedAt = &t
	}
	return rec
}

// RequirementWriteGuard runs inside the requirement write lock/transaction
// after the current row has been reloaded and validated. Returning an error
// aborts the write with no state change.
type RequirementWriteGuard func(ctx context.Context, rec RequirementRecord) *Error

// RequirementFilter narrows requirement list queries.
type RequirementFilter struct {
	Type            string
	State           string
	Owner           string
	Priority        string
	Q               string
	IDs             []string
	HandoverPending *bool
	IncludeArchived bool
}

// RequirementStore persists requirements with optimistic concurrency on rev,
// unique active titles per exact scope, soft archive, and the in-flight
// handover lock primitive.
type RequirementStore interface {
	Create(ctx context.Context, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error)
	GetByID(ctx context.Context, id string) (RequirementRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter RequirementFilter) ([]RequirementRecord, *Error)
	// Update writes mutable content fields (title, owner, priority, values,
	// roles, state) while preserving template bindings and lock metadata.
	Update(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error)
	// ApplyTransition updates a requirement and, when note is non-nil, inserts
	// that transition note atomically with the requirement update. Implementations
	// must leave the requirement, note table, and caller-visible state unchanged
	// when the note write fails; notes is used by in-memory implementations.
	ApplyTransition(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore) (RequirementRecord, *NoteRecord, *Error)
	ApplyTransitionGuarded(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore, guard RequirementWriteGuard) (RequirementRecord, *NoteRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (RequirementRecord, *Error)
	ArchiveGuarded(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time, guard RequirementWriteGuard) (RequirementRecord, *Error)
	AcquireHandoverLock(ctx context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error)
	ReleaseHandoverLock(ctx context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error)
	// CompleteHandover applies the handover-frozen content and target state
	// atomically, clears the matching handover lock, and inserts the optional
	// transition note in the same transaction.
	CompleteHandover(ctx context.Context, tenantID, id, lockID string, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore) (RequirementRecord, *NoteRecord, *Error)
}

func normalizedTitleKey(title string) string {
	return strings.ToLower(strings.TrimSpace(title))
}

func sameScopeBucket(a, b Scope) bool {
	return a.TenantID == b.TenantID && a.Kind == b.Kind && a.ScopeKey() == b.ScopeKey()
}

func requirementArchivedError() *Error {
	return ErrInvalidEdge("requirement is archived and cannot be modified")
}

func requirementLockedError() *Error {
	return ErrHandoverLocked("requirement has an in-flight handover and is locked")
}

func requirementTitleConflict() *Error {
	return ErrInvalidField("title", "duplicate title in scope")
}

func applyRequirementMutable(dst *RequirementRecord, src RequirementRecord) {
	dst.Title = src.Title
	dst.Owner = src.Owner
	dst.Priority = src.Priority
	dst.Values = cloneValues(src.Values)
	dst.Roles = cloneRequirementRoles(src.Roles)
	if src.State != "" {
		dst.State = src.State
	}
}

// MemoryRequirementStore is a concurrency-safe in-memory RequirementStore.
type MemoryRequirementStore struct {
	mu      sync.RWMutex
	records map[string]RequirementRecord
}

func NewMemoryRequirementStore() *MemoryRequirementStore {
	return &MemoryRequirementStore{records: map[string]RequirementRecord{}}
}

func (s *MemoryRequirementStore) titleTakenLocked(rec RequirementRecord, excludeID string) bool {
	key := normalizedTitleKey(rec.Title)
	for id, existing := range s.records {
		if id == excludeID || existing.Archived() {
			continue
		}
		if sameScopeBucket(existing.Scope, rec.Scope) && normalizedTitleKey(existing.Title) == key {
			return true
		}
	}
	return false
}

func (s *MemoryRequirementStore) Create(_ context.Context, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	rec.Values = cloneValues(rec.Values)
	rec.Roles = cloneRequirementRoles(rec.Roles)
	if s.titleTakenLocked(rec, "") {
		return RequirementRecord{}, requirementTitleConflict()
	}
	s.records[rec.ID] = cloneRequirementRecord(rec)
	return cloneRequirementRecord(rec), nil
}

func (s *MemoryRequirementStore) GetByID(_ context.Context, id string) (RequirementRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return RequirementRecord{}, ErrNotFound()
	}
	return cloneRequirementRecord(rec), nil
}

func (s *MemoryRequirementStore) List(_ context.Context, tenantID string, scope Scope, filter RequirementFilter) ([]RequirementRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]RequirementRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !filter.IncludeArchived && rec.Archived() {
			continue
		}
		if filter.Type != "" && rec.Type != filter.Type {
			continue
		}
		if filter.State != "" && rec.State != filter.State {
			continue
		}
		if filter.Owner != "" && rec.Owner != filter.Owner {
			continue
		}
		if filter.Priority != "" && rec.Priority != filter.Priority {
			continue
		}
		if !MatchQueryText(filter.Q, rec.ID, rec.Title) {
			continue
		}
		if !matchesFilterIDs(filter.IDs, rec.ID) {
			continue
		}
		if filter.HandoverPending != nil {
			pending := rec.HandoverLockID != ""
			if *filter.HandoverPending != pending {
				continue
			}
		}
		out = append(out, cloneRequirementRecord(rec))
	}
	sortRequirementRecords(out)
	return out, nil
}

func sortRequirementRecords(records []RequirementRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0; j-- {
			a, b := records[j-1], records[j]
			if a.UpdatedAt.After(b.UpdatedAt) || (a.UpdatedAt.Equal(b.UpdatedAt) && a.ID > b.ID) {
				break
			}
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

func (s *MemoryRequirementStore) Update(_ context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	if existing.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if existing.HandoverLockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	if existing.Rev != expectedRev {
		return RequirementRecord{}, ErrRevConflict("")
	}
	updated := cloneRequirementRecord(existing)
	applyRequirementMutable(&updated, rec)
	if s.titleTakenLocked(updated, id) {
		return RequirementRecord{}, requirementTitleConflict()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now.UTC()
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), nil
}

func (s *MemoryRequirementStore) ApplyTransition(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore) (RequirementRecord, *NoteRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyTransitionLocked(ctx, tenantID, id, expectedRev, rec, actor, now, note, notes, nil)
}

func (s *MemoryRequirementStore) ApplyTransitionGuarded(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore, guard RequirementWriteGuard) (RequirementRecord, *NoteRecord, *Error) {
	unlock := lockRequirementSubject(tenantID, id)
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyTransitionLocked(ctx, tenantID, id, expectedRev, rec, actor, now, note, notes, guard)
}

func (s *MemoryRequirementStore) applyTransitionLocked(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore, guard RequirementWriteGuard) (RequirementRecord, *NoteRecord, *Error) {
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, nil, ErrNotFound()
	}
	if existing.Archived() {
		return RequirementRecord{}, nil, requirementArchivedError()
	}
	if existing.HandoverLockID != "" {
		return RequirementRecord{}, nil, requirementLockedError()
	}
	if existing.Rev != expectedRev {
		return RequirementRecord{}, nil, ErrRevConflict("")
	}
	if guard != nil {
		if gerr := guard(ctx, cloneRequirementRecord(existing)); gerr != nil {
			return RequirementRecord{}, nil, gerr
		}
	}
	updated := cloneRequirementRecord(existing)
	applyRequirementMutable(&updated, rec)
	if s.titleTakenLocked(updated, id) {
		return RequirementRecord{}, nil, requirementTitleConflict()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now.UTC()
	var createdNote *NoteRecord
	if note != nil {
		if notes == nil {
			return RequirementRecord{}, nil, ErrInternal()
		}
		prepared := cloneNoteRecord(*note)
		prepared.Scope = updated.Scope
		prepared.RequirementID = updated.ID
		if prepared.Kind == "" {
			prepared.Kind = NoteKindTransition
		}
		created, noteErr := notes.Create(ctx, prepared, actor, now)
		if noteErr != nil {
			return RequirementRecord{}, nil, noteErr
		}
		createdNote = &created
	}
	// Publish the requirement update only after the note write succeeds so a
	// failed transition leaves no partial state.
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), createdNote, nil
}

func (s *MemoryRequirementStore) Archive(_ context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (RequirementRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.archiveLocked(tenantID, id, expectedRev, actor, now, nil)
}

func (s *MemoryRequirementStore) ArchiveGuarded(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time, guard RequirementWriteGuard) (RequirementRecord, *Error) {
	unlock := lockRequirementSubject(tenantID, id)
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.archiveLocked(tenantID, id, expectedRev, actor, now, func() *Error {
		if guard == nil {
			return nil
		}
		existing := s.records[id]
		return guard(ctx, cloneRequirementRecord(existing))
	})
}

func (s *MemoryRequirementStore) archiveLocked(tenantID, id string, expectedRev int64, actor string, now time.Time, guard func() *Error) (RequirementRecord, *Error) {
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	if existing.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if existing.HandoverLockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	if existing.Rev != expectedRev {
		return RequirementRecord{}, ErrRevConflict("")
	}
	if guard != nil {
		if gerr := guard(); gerr != nil {
			return RequirementRecord{}, gerr
		}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated := cloneRequirementRecord(existing)
	at := now.UTC()
	updated.ArchivedAt = &at
	updated.ArchivedBy = actor
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = at
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), nil
}

func (s *MemoryRequirementStore) AcquireHandoverLock(_ context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	if existing.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if existing.HandoverLockID != "" && existing.HandoverLockID != lockID {
		return RequirementRecord{}, requirementLockedError()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated := cloneRequirementRecord(existing)
	updated.HandoverLockID = lockID
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now.UTC()
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), nil
}

func (s *MemoryRequirementStore) ReleaseHandoverLock(_ context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	if existing.HandoverLockID != lockID {
		return RequirementRecord{}, requirementLockedError()
	}
	updated := cloneRequirementRecord(existing)
	updated.HandoverLockID = ""
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated.UpdatedAt = now.UTC()
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), nil
}

func (s *MemoryRequirementStore) CompleteHandover(ctx context.Context, tenantID, id, lockID string, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, notes NoteStore) (RequirementRecord, *NoteRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return RequirementRecord{}, nil, ErrNotFound()
	}
	if existing.Archived() {
		return RequirementRecord{}, nil, requirementArchivedError()
	}
	if existing.HandoverLockID == "" || existing.HandoverLockID != lockID {
		return RequirementRecord{}, nil, requirementLockedError()
	}
	updated := cloneRequirementRecord(existing)
	applyRequirementMutable(&updated, rec)
	if s.titleTakenLocked(updated, id) {
		return RequirementRecord{}, nil, requirementTitleConflict()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated.HandoverLockID = ""
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now.UTC()
	var createdNote *NoteRecord
	if note != nil {
		if notes == nil {
			return RequirementRecord{}, nil, ErrInternal()
		}
		prepared := cloneNoteRecord(*note)
		prepared.Scope = updated.Scope
		prepared.RequirementID = updated.ID
		if prepared.Kind == "" {
			prepared.Kind = NoteKindTransition
		}
		created, noteErr := notes.Create(ctx, prepared, actor, now)
		if noteErr != nil {
			return RequirementRecord{}, nil, noteErr
		}
		createdNote = &created
	}
	s.records[id] = cloneRequirementRecord(updated)
	return cloneRequirementRecord(updated), createdNote, nil
}

// ---- PostgreSQL requirement store ----

const requirementColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	type, template_id::text, template_version, template_rev, title, COALESCE(owner::text, ''), COALESCE(priority, ''),
	values_json, roles_json, state, COALESCE(current_baseline::text, ''), COALESCE(handover_lock_id::text, ''), archived_at, COALESCE(archived_by::text, '')`

func scanRequirement(row interface{ Scan(dest ...any) error }) (RequirementRecord, error) {
	var rec RequirementRecord
	var scopeKey string
	var valuesJSON, rolesJSON []byte
	var archivedAt pgtype.Timestamptz
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.Type, &rec.TemplateID, &rec.TemplateVersion, &rec.TemplateRev, &rec.Title, &rec.Owner, &rec.Priority,
		&valuesJSON, &rolesJSON, &rec.State, &rec.CurrentBaseline, &rec.HandoverLockID, &archivedAt, &rec.ArchivedBy,
	)
	if err != nil {
		return RequirementRecord{}, err
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		rec.ArchivedAt = &t
	}
	if len(valuesJSON) > 0 {
		if err := json.Unmarshal(valuesJSON, &rec.Values); err != nil {
			return RequirementRecord{}, err
		}
	}
	if rec.Values == nil {
		rec.Values = map[string]any{}
	}
	if len(rolesJSON) > 0 {
		if err := json.Unmarshal(rolesJSON, &rec.Roles); err != nil {
			return RequirementRecord{}, err
		}
	}
	if rec.Roles == nil {
		rec.Roles = []RequirementRole{}
	}
	return rec, nil
}

func scanRequirementRow(row interface{ Scan(dest ...any) error }) (RequirementRecord, *Error) {
	rec, err := scanRequirement(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return RequirementRecord{}, ErrNotFound()
	}
	return RequirementRecord{}, ErrInternal()
}

// PGTxBeginner starts a PostgreSQL transaction for multi-statement writes.
type PGTxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PGRequirementStore persists requirements in collab.requirement.
type PGRequirementStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGRequirementStore(db PGExecutor) *PGRequirementStore {
	return NewPGRequirementStoreWithTx(db, nil)
}

func NewPGRequirementStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGRequirementStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGRequirementStore{db: db, tx: bindTxStarter(tx)}
}

// TxStarter exposes the transaction beginner used by the store so requirement
// services can wrap a store write and its process event in one transaction.
func (s *PGRequirementStore) TxStarter() PGTxBeginner {
	if s == nil {
		return nil
	}
	return s.tx
}

func (s *PGRequirementStore) Create(ctx context.Context, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	values, err := json.Marshal(cloneValues(rec.Values))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	roles, err := json.Marshal(cloneRequirementRoles(rec.Roles))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	query := `INSERT INTO collab.requirement (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		type, template_id, template_version, template_rev, title,
		owner, priority, values_json, roles_json, state
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::text, $9::uuid, $10, $11, $12::text,
		$13::uuid, NULLIF($14::text, ''), $15::jsonb, $16::jsonb, $17::text
	) RETURNING ` + requirementColumns
	row := s.db.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.Type, rec.TemplateID, rec.TemplateVersion, rec.TemplateRev, rec.Title,
		nullableScopeUUID(rec.Owner), rec.Priority, values, roles, rec.State,
	)
	out, scanErr := scanRequirement(row)
	if scanErr == nil {
		return out, nil
	}
	if requirementUniqueViolation(scanErr) {
		return RequirementRecord{}, requirementTitleConflict()
	}
	return RequirementRecord{}, ErrInternal()
}

func (s *PGRequirementStore) GetByID(ctx context.Context, id string) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	return scanRequirementRow(s.db.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE id = $1::uuid`, id))
}

func (s *PGRequirementStore) List(ctx context.Context, tenantID string, scope Scope, filter RequirementFilter) ([]RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + requirementColumns + ` FROM collab.requirement WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := 2
	switch scope.Kind {
	case ScopeKindWorkspace:
		sb.WriteString(fmt.Sprintf(` AND workspace_id = $%d::uuid AND scope_kind IN ('workspace', 'project')`, next))
		args = append(args, scope.WorkspaceID)
		next++
	case ScopeKindProject:
		sb.WriteString(fmt.Sprintf(` AND scope_kind = 'project' AND workspace_id = $%d::uuid AND project_id = $%d::uuid`, next, next+1))
		args = append(args, scope.WorkspaceID, scope.ProjectID)
		next += 2
	}
	if !filter.IncludeArchived {
		sb.WriteString(` AND archived_at IS NULL`)
	}
	if filter.Type != "" {
		sb.WriteString(fmt.Sprintf(` AND type = $%d::text`, next))
		args = append(args, filter.Type)
		next++
	}
	if filter.State != "" {
		sb.WriteString(fmt.Sprintf(` AND state = $%d::text`, next))
		args = append(args, filter.State)
		next++
	}
	if filter.Owner != "" {
		sb.WriteString(fmt.Sprintf(` AND owner = $%d::uuid`, next))
		args = append(args, filter.Owner)
		next++
	}
	if filter.Priority != "" {
		sb.WriteString(fmt.Sprintf(` AND priority = $%d::text`, next))
		args = append(args, filter.Priority)
		next++
	}
	if filter.HandoverPending != nil {
		if *filter.HandoverPending {
			sb.WriteString(` AND handover_lock_id IS NOT NULL`)
		} else {
			sb.WriteString(` AND handover_lock_id IS NULL`)
		}
	}
	appendQCondition(&sb, "id", []string{"title"}, filter.Q, &args, &next)
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]RequirementRecord, 0)
	for rows.Next() {
		rec, recErr := scanRequirementRow(rows)
		if recErr != nil {
			return nil, recErr
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGRequirementStore) classifyMiss(ctx context.Context, tenantID, id string) *Error {
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return getErr
	}
	if current.Scope.TenantID != tenantID {
		return ErrNotFound()
	}
	if current.Archived() {
		return requirementArchivedError()
	}
	if current.HandoverLockID != "" {
		return requirementLockedError()
	}
	return ErrRevConflict("")
}

func requirementUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return true
	}
	return isUniqueViolation(err)
}

func updateRequirementWith(ctx context.Context, q PGExecutor, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	values, err := json.Marshal(cloneValues(rec.Values))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	roles, err := json.Marshal(cloneRequirementRoles(rec.Roles))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	query := `UPDATE collab.requirement SET
		title = $1::text, owner = $2::uuid, priority = NULLIF($3::text, ''),
		values_json = $4::jsonb, roles_json = $5::jsonb, state = $6::text,
		rev = rev + 1, updated_by = $7::uuid, updated_at = $8::timestamptz
	WHERE tenant_id = $9::uuid AND id = $10::uuid AND rev = $11
		AND archived_at IS NULL AND handover_lock_id IS NULL
	RETURNING ` + requirementColumns
	row := q.QueryRow(ctx, query,
		rec.Title, nullableScopeUUID(rec.Owner), rec.Priority, values, roles, rec.State,
		actor, now.UTC(), tenantID, id, expectedRev,
	)
	out, scanErr := scanRequirement(row)
	if scanErr == nil {
		return out, nil
	}
	if requirementUniqueViolation(scanErr) {
		return RequirementRecord{}, requirementTitleConflict()
	}
	if errors.Is(scanErr, pgx.ErrNoRows) {
		return RequirementRecord{}, ErrNotFound()
	}
	return RequirementRecord{}, ErrInternal()
}

func completeRequirementHandoverWith(ctx context.Context, q PGExecutor, tenantID, id, lockID string, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	values, err := json.Marshal(cloneValues(rec.Values))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	roles, err := json.Marshal(cloneRequirementRoles(rec.Roles))
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	query := `UPDATE collab.requirement SET
		title = $1::text, owner = $2::uuid, priority = NULLIF($3::text, ''),
		values_json = $4::jsonb, roles_json = $5::jsonb, state = $6::text,
		handover_lock_id = NULL,
		rev = rev + 1, updated_by = $7::uuid, updated_at = $8::timestamptz
	WHERE tenant_id = $9::uuid AND id = $10::uuid AND handover_lock_id = $11::uuid
		AND archived_at IS NULL
	RETURNING ` + requirementColumns
	row := q.QueryRow(ctx, query,
		rec.Title, nullableScopeUUID(rec.Owner), rec.Priority, values, roles, rec.State,
		actor, now.UTC(), tenantID, id, lockID,
	)
	out, scanErr := scanRequirement(row)
	if scanErr == nil {
		return out, nil
	}
	if requirementUniqueViolation(scanErr) {
		return RequirementRecord{}, requirementTitleConflict()
	}
	return RequirementRecord{}, ErrInternal()
}

func releaseRequirementHandoverLockWith(ctx context.Context, q PGExecutor, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error) {
	query := `UPDATE collab.requirement SET
		handover_lock_id = NULL, rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz
	WHERE tenant_id = $3::uuid AND id = $4::uuid AND handover_lock_id = $5::uuid
	RETURNING ` + requirementColumns
	return scanRequirementRow(q.QueryRow(ctx, query, actor, now.UTC(), tenantID, id, lockID))
}

func (s *PGRequirementStore) classifyUpdateMiss(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord) *Error {
	miss := s.classifyMiss(ctx, tenantID, id)
	if miss.Code == CodeRevConflict {
		// Try once more to distinguish a unique-title conflict on the same rev.
		current, getErr := s.GetByID(ctx, id)
		if getErr == nil && current.Scope.TenantID == tenantID && current.Rev == expectedRev && !current.Archived() {
			checkQuery := `SELECT EXISTS (
				SELECT 1 FROM collab.requirement
				WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid
				  AND lower(btrim(title)) = lower(btrim($4::text)) AND archived_at IS NULL AND id <> $5::uuid
			)`
			var taken bool
			if scanErr := s.db.QueryRow(ctx, checkQuery, tenantID, string(rec.Scope.Kind), rec.Scope.ScopeKey(), rec.Title, id).Scan(&taken); scanErr == nil && taken {
				return requirementTitleConflict()
			}
		}
	}
	return miss
}

func (s *PGRequirementStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated, updateErr := updateRequirementWith(ctx, s.db, tenantID, id, expectedRev, rec, actor, now)
	if updateErr == nil {
		return updated, nil
	}
	if updateErr.Code != CodeNotFound {
		return RequirementRecord{}, updateErr
	}
	return RequirementRecord{}, s.classifyUpdateMiss(ctx, tenantID, id, expectedRev, rec)
}

func (s *PGRequirementStore) ApplyTransitionGuarded(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, _ NoteStore, guard RequirementWriteGuard) (RequirementRecord, *NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, nil, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.tx == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	existing, scanErr := scanRequirementRow(tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, id))
	if scanErr != nil {
		return RequirementRecord{}, nil, scanErr
	}
	if existing.Archived() {
		return RequirementRecord{}, nil, requirementArchivedError()
	}
	if existing.HandoverLockID != "" {
		return RequirementRecord{}, nil, requirementLockedError()
	}
	if existing.Rev != expectedRev {
		return RequirementRecord{}, nil, ErrRevConflict("")
	}
	guardCtx := withContextTx(ctx, tx)
	if guard != nil {
		if gerr := guard(guardCtx, cloneRequirementRecord(existing)); gerr != nil {
			return RequirementRecord{}, nil, gerr
		}
	}
	updated, updateErr := updateRequirementWith(guardCtx, tx, tenantID, id, expectedRev, rec, actor, now)
	if updateErr != nil {
		if updateErr.Code == CodeNotFound {
			return RequirementRecord{}, nil, ErrRevConflict("")
		}
		return RequirementRecord{}, nil, updateErr
	}
	var createdNote *NoteRecord
	if note != nil {
		prepared := cloneNoteRecord(*note)
		prepared.Scope = updated.Scope
		prepared.RequirementID = updated.ID
		if prepared.Kind == "" {
			prepared.Kind = NoteKindTransition
		}
		created, noteErr := insertNoteWith(guardCtx, tx, prepared, actor, now)
		if noteErr != nil {
			return RequirementRecord{}, nil, noteErr
		}
		createdNote = &created
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	return updated, createdNote, nil
}

func (s *PGRequirementStore) ArchiveGuarded(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time, guard RequirementWriteGuard) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.tx == nil {
		return RequirementRecord{}, ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	existing, scanErr := scanRequirementRow(tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, id))
	if scanErr != nil {
		return RequirementRecord{}, scanErr
	}
	if existing.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if existing.HandoverLockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	if existing.Rev != expectedRev {
		return RequirementRecord{}, ErrRevConflict("")
	}
	guardCtx := withContextTx(ctx, tx)
	if guard != nil {
		if gerr := guard(guardCtx, cloneRequirementRecord(existing)); gerr != nil {
			return RequirementRecord{}, gerr
		}
	}
	query := `UPDATE collab.requirement SET
		archived_at = $1::timestamptz, archived_by = $2::uuid,
		rev = rev + 1, updated_by = $2::uuid, updated_at = $1::timestamptz
	WHERE tenant_id = $3::uuid AND id = $4::uuid AND rev = $5
		AND archived_at IS NULL AND handover_lock_id IS NULL
	RETURNING ` + requirementColumns
	out, recErr := scanRequirementRow(tx.QueryRow(ctx, query, now.UTC(), actor, tenantID, id, expectedRev))
	if recErr != nil {
		if recErr.Code == CodeNotFound {
			return RequirementRecord{}, ErrRevConflict("")
		}
		return RequirementRecord{}, recErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return RequirementRecord{}, ErrInternal()
	}
	return out, nil
}

func (s *PGRequirementStore) ApplyTransition(ctx context.Context, tenantID, id string, expectedRev int64, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, _ NoteStore) (RequirementRecord, *NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, nil, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if note == nil {
		updated, updateErr := s.Update(ctx, tenantID, id, expectedRev, rec, actor, now)
		return updated, nil, updateErr
	}
	if s.tx == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	updated, updateErr := updateRequirementWith(ctx, tx, tenantID, id, expectedRev, rec, actor, now)
	if updateErr != nil {
		_ = tx.Rollback(ctx)
		if updateErr.Code == CodeNotFound {
			return RequirementRecord{}, nil, s.classifyUpdateMiss(ctx, tenantID, id, expectedRev, rec)
		}
		return RequirementRecord{}, nil, updateErr
	}
	prepared := cloneNoteRecord(*note)
	prepared.Scope = updated.Scope
	prepared.RequirementID = updated.ID
	if prepared.Kind == "" {
		prepared.Kind = NoteKindTransition
	}
	created, noteErr := insertNoteWith(ctx, tx, prepared, actor, now)
	if noteErr != nil {
		_ = tx.Rollback(ctx)
		return RequirementRecord{}, nil, noteErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	return updated, &created, nil
}

func (s *PGRequirementStore) CompleteHandover(ctx context.Context, tenantID, id, lockID string, rec RequirementRecord, actor string, now time.Time, note *NoteRecord, _ NoteStore) (RequirementRecord, *NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	if !ValidUUID(id) || !ValidUUID(lockID) {
		return RequirementRecord{}, nil, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if note == nil {
		updated, updateErr := completeRequirementHandoverWith(ctx, s.db, tenantID, id, lockID, rec, actor, now)
		if updateErr != nil {
			if updateErr.Code == CodeInvalidField {
				return RequirementRecord{}, nil, updateErr
			}
			return RequirementRecord{}, nil, s.classifyHandoverMiss(ctx, tenantID, id, lockID)
		}
		return updated, nil, nil
	}
	if s.tx == nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	updated, updateErr := completeRequirementHandoverWith(ctx, tx, tenantID, id, lockID, rec, actor, now)
	if updateErr != nil {
		_ = tx.Rollback(ctx)
		if updateErr.Code == CodeInvalidField {
			return RequirementRecord{}, nil, updateErr
		}
		return RequirementRecord{}, nil, s.classifyHandoverMiss(ctx, tenantID, id, lockID)
	}
	prepared := cloneNoteRecord(*note)
	prepared.Scope = updated.Scope
	prepared.RequirementID = updated.ID
	if prepared.Kind == "" {
		prepared.Kind = NoteKindTransition
	}
	created, noteErr := insertNoteWith(ctx, tx, prepared, actor, now)
	if noteErr != nil {
		_ = tx.Rollback(ctx)
		return RequirementRecord{}, nil, noteErr
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return RequirementRecord{}, nil, ErrInternal()
	}
	return updated, &created, nil
}

func (s *PGRequirementStore) classifyHandoverMiss(ctx context.Context, tenantID, id, lockID string) *Error {
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return getErr
	}
	if current.Scope.TenantID != tenantID {
		return ErrNotFound()
	}
	if current.Archived() {
		return requirementArchivedError()
	}
	if current.HandoverLockID != lockID {
		return requirementLockedError()
	}
	return ErrInternal()
}

func (s *PGRequirementStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `UPDATE collab.requirement SET
		archived_at = $1::timestamptz, archived_by = $2::uuid,
		rev = rev + 1, updated_by = $2::uuid, updated_at = $1::timestamptz
	WHERE tenant_id = $3::uuid AND id = $4::uuid AND rev = $5
		AND archived_at IS NULL AND handover_lock_id IS NULL
	RETURNING ` + requirementColumns
	out, recErr := scanRequirementRow(s.db.QueryRow(ctx, query, now.UTC(), actor, tenantID, id, expectedRev))
	if recErr == nil {
		return out, nil
	}
	if recErr.Code != CodeNotFound {
		return RequirementRecord{}, recErr
	}
	return RequirementRecord{}, s.classifyMiss(ctx, tenantID, id)
}

func (s *PGRequirementStore) AcquireHandoverLock(ctx context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	if !ValidUUID(lockID) {
		return RequirementRecord{}, ErrInvalidField("lock_id", "lock_id must be a UUID")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `UPDATE collab.requirement SET
		handover_lock_id = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
	WHERE tenant_id = $4::uuid AND id = $5::uuid AND archived_at IS NULL
		AND (handover_lock_id IS NULL OR handover_lock_id = $1::uuid)
	RETURNING ` + requirementColumns
	out, recErr := scanRequirementRow(s.db.QueryRow(ctx, query, lockID, actor, now.UTC(), tenantID, id))
	if recErr == nil {
		return out, nil
	}
	if recErr.Code != CodeNotFound {
		return RequirementRecord{}, recErr
	}
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return RequirementRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	return RequirementRecord{}, requirementLockedError()
}

func (s *PGRequirementStore) ReleaseHandoverLock(ctx context.Context, tenantID, id, lockID, actor string, now time.Time) (RequirementRecord, *Error) {
	if s == nil || s.db == nil {
		return RequirementRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return RequirementRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	out, recErr := releaseRequirementHandoverLockWith(ctx, s.db, tenantID, id, lockID, actor, now)
	if recErr == nil {
		return out, nil
	}
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return RequirementRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return RequirementRecord{}, ErrNotFound()
	}
	return RequirementRecord{}, requirementLockedError()
}
