package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ---- notes ----

const (
	NoteKindComment       = "comment"
	NoteKindClarification = "clarification"
	NoteKindTransition    = "transition"

	maxNoteBodyBytes = 40000
)

// NoteRecord is a comment, clarification note, or transition comment attached
// to a requirement. Notes have their own rev and soft archive state; creating
// or editing a note does not advance the requirement rev.
type NoteRecord struct {
	ID            string
	Scope         Scope
	RequirementID string
	Kind          string
	Body          string
	FileRefs      []string
	ArchivedAt    *time.Time
	ArchivedBy    string
	Rev           int64
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (n NoteRecord) Archived() bool { return n.ArchivedAt != nil }

// NoteView is the API representation of a note.
type NoteView struct {
	ID            string   `json:"id"`
	Scope         Scope    `json:"scope"`
	RequirementID string   `json:"requirement_id"`
	Kind          string   `json:"kind"`
	Body          string   `json:"body"`
	FileRefs      []string `json:"file_refs"`
	Archived      bool     `json:"archived"`
	Rev           int64    `json:"rev"`
	CreatedBy     string   `json:"created_by"`
	UpdatedBy     string   `json:"updated_by"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

func (n NoteRecord) View() NoteView {
	return NoteView{
		ID:            n.ID,
		Scope:         n.Scope,
		RequirementID: n.RequirementID,
		Kind:          n.Kind,
		Body:          n.Body,
		FileRefs:      dedupeStrings(n.FileRefs),
		Archived:      n.Archived(),
		Rev:           n.Rev,
		CreatedBy:     n.CreatedBy,
		UpdatedBy:     n.UpdatedBy,
		CreatedAt:     formatTime(n.CreatedAt),
		UpdatedAt:     formatTime(n.UpdatedAt),
	}
}

func cloneNoteRecord(rec NoteRecord) NoteRecord {
	rec.FileRefs = dedupeStrings(rec.FileRefs)
	if rec.ArchivedAt != nil {
		t := *rec.ArchivedAt
		rec.ArchivedAt = &t
	}
	return rec
}

// NoteStore persists requirement notes.
type NoteStore interface {
	Create(ctx context.Context, rec NoteRecord, actor string, now time.Time) (NoteRecord, *Error)
	GetByID(ctx context.Context, id string) (NoteRecord, *Error)
	ListByRequirement(ctx context.Context, tenantID, requirementID string, includeArchived bool) ([]NoteRecord, *Error)
	Update(ctx context.Context, tenantID, id string, expectedRev int64, body string, fileRefs []string, actor string, now time.Time) (NoteRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (NoteRecord, *Error)
}

type MemoryNoteStore struct {
	mu      sync.RWMutex
	records map[string]NoteRecord
}

func NewMemoryNoteStore() *MemoryNoteStore {
	return &MemoryNoteStore{records: map[string]NoteRecord{}}
}

func (s *MemoryNoteStore) Create(_ context.Context, rec NoteRecord, actor string, now time.Time) (NoteRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Kind == "" {
		rec.Kind = NoteKindComment
	}
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	rec = cloneNoteRecord(rec)
	s.records[rec.ID] = rec
	return cloneNoteRecord(rec), nil
}

// DeleteNote removes a note from the in-memory fixture. It supports rollback of
// a transition whose lifecycle event append failed after the note was written.
func (s *MemoryNoteStore) DeleteNote(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.records, id)
	s.mu.Unlock()
}

func (s *MemoryNoteStore) GetByID(_ context.Context, id string) (NoteRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return NoteRecord{}, ErrNotFound()
	}
	return cloneNoteRecord(rec), nil
}

func (s *MemoryNoteStore) ListByRequirement(_ context.Context, tenantID, requirementID string, includeArchived bool) ([]NoteRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]NoteRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || rec.RequirementID != requirementID {
			continue
		}
		if rec.Archived() && !includeArchived {
			continue
		}
		out = append(out, cloneNoteRecord(rec))
	}
	sortNotesAsc(out)
	return out, nil
}

func sortNotesAsc(records []NoteRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0; j-- {
			a, b := records[j-1], records[j]
			if a.CreatedAt.Before(b.CreatedAt) || (a.CreatedAt.Equal(b.CreatedAt) && a.ID <= b.ID) {
				break
			}
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

func (s *MemoryNoteStore) Update(_ context.Context, tenantID, id string, expectedRev int64, body string, fileRefs []string, actor string, now time.Time) (NoteRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return NoteRecord{}, ErrNotFound()
	}
	if existing.Archived() {
		return NoteRecord{}, ErrInvalidEdge("note is archived and cannot be modified")
	}
	if existing.Kind == NoteKindTransition {
		return NoteRecord{}, ErrInvalidEdge("transition note is immutable and cannot be modified")
	}
	if existing.Rev != expectedRev {
		return NoteRecord{}, ErrRevConflict("")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated := cloneNoteRecord(existing)
	updated.Body = body
	updated.FileRefs = dedupeStrings(fileRefs)
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now.UTC()
	s.records[id] = updated
	return cloneNoteRecord(updated), nil
}

func (s *MemoryNoteStore) Archive(_ context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (NoteRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[id]
	if !ok || existing.Scope.TenantID != tenantID {
		return NoteRecord{}, ErrNotFound()
	}
	if existing.Archived() {
		return NoteRecord{}, ErrInvalidEdge("note is already archived")
	}
	if existing.Kind == NoteKindTransition {
		return NoteRecord{}, ErrInvalidEdge("transition note is immutable and cannot be modified")
	}
	if existing.Rev != expectedRev {
		return NoteRecord{}, ErrRevConflict("")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated := cloneNoteRecord(existing)
	at := now.UTC()
	updated.ArchivedAt = &at
	updated.ArchivedBy = actor
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = at
	s.records[id] = updated
	return cloneNoteRecord(updated), nil
}

const noteColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	requirement_id::text, kind, body, file_refs_json, archived_at, COALESCE(archived_by::text, '')`

func scanNote(row interface{ Scan(dest ...any) error }) (NoteRecord, error) {
	var rec NoteRecord
	var scopeKey string
	var fileRefsJSON []byte
	var archivedAt pgtype.Timestamptz
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.RequirementID, &rec.Kind, &rec.Body, &fileRefsJSON, &archivedAt, &rec.ArchivedBy,
	)
	if err != nil {
		return NoteRecord{}, err
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		rec.ArchivedAt = &t
	}
	if len(fileRefsJSON) > 0 {
		if err := json.Unmarshal(fileRefsJSON, &rec.FileRefs); err != nil {
			return NoteRecord{}, err
		}
	}
	rec.FileRefs = dedupeStrings(rec.FileRefs)
	return rec, nil
}

func scanNoteRow(row interface{ Scan(dest ...any) error }) (NoteRecord, *Error) {
	rec, err := scanNote(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return NoteRecord{}, ErrNotFound()
	}
	return NoteRecord{}, ErrInternal()
}

func requirementChildWriteError(ctx context.Context, db PGExecutor, tenantID, requirementID string) *Error {
	if db == nil {
		return ErrInternal()
	}
	var archived bool
	err := db.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, requirementID).Scan(&archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound()
	}
	if err != nil {
		return ErrInternal()
	}
	if archived {
		return requirementArchivedError()
	}
	return nil
}

func insertNoteWith(ctx context.Context, q PGExecutor, rec NoteRecord, actor string, now time.Time) (NoteRecord, *Error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Kind == "" {
		rec.Kind = NoteKindComment
	}
	refs, err := json.Marshal(dedupeStrings(rec.FileRefs))
	if err != nil {
		return NoteRecord{}, ErrInternal()
	}
	query := `INSERT INTO collab.note (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, requirement_id, kind, body, file_refs_json
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz, $8::uuid, $9::text, $10::text, $11::jsonb)
	RETURNING ` + noteColumns
	return scanNoteRow(q.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.RequirementID, rec.Kind, rec.Body, refs,
	))
}

type PGNoteStore struct{ db PGExecutor }

func NewPGNoteStore(db PGExecutor) *PGNoteStore { return &PGNoteStore{db: bindTxDB(db)} }

func (s *PGNoteStore) Create(ctx context.Context, rec NoteRecord, actor string, now time.Time) (NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return NoteRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Kind == "" {
		rec.Kind = NoteKindComment
	}
	refs, err := json.Marshal(dedupeStrings(rec.FileRefs))
	if err != nil {
		return NoteRecord{}, ErrInternal()
	}
	query := `INSERT INTO collab.note (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, requirement_id, kind, body, file_refs_json
	) SELECT $1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz, $8::uuid, $9::text, $10::text, $11::jsonb
	FROM collab.requirement AS r
	WHERE r.tenant_id = $1::uuid AND r.id = $8::uuid AND r.archived_at IS NULL
	FOR SHARE
	RETURNING ` + noteColumns
	created, recErr := scanNoteRow(s.db.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.RequirementID, rec.Kind, rec.Body, refs,
	))
	if recErr == nil {
		return created, nil
	}
	if recErr.Code == CodeNotFound {
		if parentErr := requirementChildWriteError(ctx, s.db, rec.Scope.TenantID, rec.RequirementID); parentErr != nil {
			return NoteRecord{}, parentErr
		}
		return NoteRecord{}, ErrInternal()
	}
	return NoteRecord{}, recErr
}

func (s *PGNoteStore) GetByID(ctx context.Context, id string) (NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return NoteRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return NoteRecord{}, ErrNotFound()
	}
	return scanNoteRow(s.db.QueryRow(ctx, `SELECT `+noteColumns+` FROM collab.note WHERE id = $1::uuid`, id))
}

func (s *PGNoteStore) ListByRequirement(ctx context.Context, tenantID, requirementID string, includeArchived bool) ([]NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	query := `SELECT ` + noteColumns + ` FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`
	if !includeArchived {
		query += ` AND archived_at IS NULL`
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(ctx, query, tenantID, requirementID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]NoteRecord, 0)
	for rows.Next() {
		rec, recErr := scanNoteRow(rows)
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

func (s *PGNoteStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, body string, fileRefs []string, actor string, now time.Time) (NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return NoteRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return NoteRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	refs, err := json.Marshal(dedupeStrings(fileRefs))
	if err != nil {
		return NoteRecord{}, ErrInternal()
	}
	query := `WITH parent AS (
		SELECT r.tenant_id AS parent_tenant_id, r.id AS parent_id
		FROM collab.requirement AS r
		WHERE r.tenant_id = $5::uuid
			AND r.id = (
				SELECT n.requirement_id FROM collab.note AS n
				WHERE n.tenant_id = $5::uuid AND n.id = $6::uuid
			)
			AND r.archived_at IS NULL
		FOR SHARE
	)
	UPDATE collab.note AS n SET body = $1::text, file_refs_json = $2::jsonb,
		rev = n.rev + 1, updated_by = $3::uuid, updated_at = $4::timestamptz
	FROM parent AS p
	WHERE n.tenant_id = $5::uuid AND n.id = $6::uuid AND n.rev = $7 AND n.archived_at IS NULL
		AND n.kind <> 'transition'
		AND n.tenant_id = p.parent_tenant_id AND n.requirement_id = p.parent_id
	RETURNING ` + noteColumns
	rec, recErr := scanNoteRow(s.db.QueryRow(ctx, query, body, refs, actor, now.UTC(), tenantID, id, expectedRev))
	if recErr == nil {
		return rec, nil
	}
	if recErr.Code != CodeNotFound {
		return NoteRecord{}, recErr
	}
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return NoteRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return NoteRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return NoteRecord{}, ErrInvalidEdge("note is archived and cannot be modified")
	}
	if current.Kind == NoteKindTransition {
		return NoteRecord{}, ErrInvalidEdge("transition note is immutable and cannot be modified")
	}
	if parentErr := requirementChildWriteError(ctx, s.db, tenantID, current.RequirementID); parentErr != nil {
		return NoteRecord{}, parentErr
	}
	return NoteRecord{}, ErrRevConflict("")
}

func (s *PGNoteStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (NoteRecord, *Error) {
	if s == nil || s.db == nil {
		return NoteRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return NoteRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `WITH parent AS (
		SELECT r.tenant_id AS parent_tenant_id, r.id AS parent_id
		FROM collab.requirement AS r
		WHERE r.tenant_id = $3::uuid
			AND r.id = (
				SELECT n.requirement_id FROM collab.note AS n
				WHERE n.tenant_id = $3::uuid AND n.id = $4::uuid
			)
			AND r.archived_at IS NULL
		FOR SHARE
	)
	UPDATE collab.note AS n SET archived_at = $1::timestamptz, archived_by = $2::uuid,
		rev = n.rev + 1, updated_by = $2::uuid, updated_at = $1::timestamptz
	FROM parent AS p
	WHERE n.tenant_id = $3::uuid AND n.id = $4::uuid AND n.rev = $5 AND n.archived_at IS NULL
		AND n.kind <> 'transition'
		AND n.tenant_id = p.parent_tenant_id AND n.requirement_id = p.parent_id
	RETURNING ` + noteColumns
	rec, recErr := scanNoteRow(s.db.QueryRow(ctx, query, now.UTC(), actor, tenantID, id, expectedRev))
	if recErr == nil {
		return rec, nil
	}
	if recErr.Code != CodeNotFound {
		return NoteRecord{}, recErr
	}
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return NoteRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return NoteRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return NoteRecord{}, ErrInvalidEdge("note is already archived")
	}
	if current.Kind == NoteKindTransition {
		return NoteRecord{}, ErrInvalidEdge("transition note is immutable and cannot be modified")
	}
	if parentErr := requirementChildWriteError(ctx, s.db, tenantID, current.RequirementID); parentErr != nil {
		return NoteRecord{}, parentErr
	}
	return NoteRecord{}, ErrRevConflict("")
}

// ---- attachments ----

const (
	MaxAttachmentBytes = 50 << 20

	MaxAttachmentBodyBytes = MaxAttachmentBytes + 1<<20
)

// AttachmentRecord is one uploaded file bound to a requirement and optionally
// to a note. The scope is inherited from the requirement.
type AttachmentRecord struct {
	ID            string
	Scope         Scope
	RequirementID string
	NoteID        string
	Filename      string
	ContentType   string
	SizeBytes     int64
	SHA256        string
	Content       []byte
	Rev           int64
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// AttachmentView is the metadata representation of an attachment.
type AttachmentView struct {
	ID            string  `json:"id"`
	Scope         Scope   `json:"scope"`
	RequirementID string  `json:"requirement_id"`
	NoteID        *string `json:"note_id"`
	Filename      string  `json:"filename"`
	ContentType   string  `json:"content_type"`
	SizeBytes     int64   `json:"size_bytes"`
	SHA256        string  `json:"sha256"`
	Rev           int64   `json:"rev"`
	CreatedBy     string  `json:"created_by"`
	UpdatedBy     string  `json:"updated_by"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
}

func (a AttachmentRecord) View() AttachmentView {
	view := AttachmentView{
		ID:            a.ID,
		Scope:         a.Scope,
		RequirementID: a.RequirementID,
		Filename:      a.Filename,
		ContentType:   a.ContentType,
		SizeBytes:     a.SizeBytes,
		SHA256:        a.SHA256,
		Rev:           a.Rev,
		CreatedBy:     a.CreatedBy,
		UpdatedBy:     a.UpdatedBy,
		CreatedAt:     formatTime(a.CreatedAt),
		UpdatedAt:     formatTime(a.UpdatedAt),
	}
	if a.NoteID != "" {
		noteID := a.NoteID
		view.NoteID = &noteID
	}
	return view
}

// AttachmentFilter narrows attachment list queries.
type AttachmentFilter struct {
	RequirementID string
	NoteID        string
}

// AttachmentStore persists uploaded attachments. List returns metadata without
// content; GetByID returns content for downloads.
type AttachmentStore interface {
	Create(ctx context.Context, rec AttachmentRecord, actor string, now time.Time) (AttachmentRecord, *Error)
	GetByID(ctx context.Context, id string) (AttachmentRecord, *Error)
	GetMeta(ctx context.Context, id string) (AttachmentRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter AttachmentFilter) ([]AttachmentRecord, *Error)
}

type MemoryAttachmentStore struct {
	mu      sync.RWMutex
	records map[string]AttachmentRecord
}

func NewMemoryAttachmentStore() *MemoryAttachmentStore {
	return &MemoryAttachmentStore{records: map[string]AttachmentRecord{}}
}

func cloneAttachment(rec AttachmentRecord, withContent bool) AttachmentRecord {
	if rec.ID == "" {
		return rec
	}
	if withContent {
		rec.Content = append([]byte(nil), rec.Content...)
	} else {
		rec.Content = nil
	}
	return rec
}

func (s *MemoryAttachmentStore) Create(_ context.Context, rec AttachmentRecord, actor string, now time.Time) (AttachmentRecord, *Error) {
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
	rec = cloneAttachment(rec, true)
	s.records[rec.ID] = rec
	return cloneAttachment(rec, true), nil
}

func (s *MemoryAttachmentStore) GetByID(_ context.Context, id string) (AttachmentRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return AttachmentRecord{}, ErrNotFound()
	}
	return cloneAttachment(rec, true), nil
}

func (s *MemoryAttachmentStore) GetMeta(_ context.Context, id string) (AttachmentRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return AttachmentRecord{}, ErrNotFound()
	}
	return cloneAttachment(rec, false), nil
}

func (s *MemoryAttachmentStore) List(_ context.Context, tenantID string, scope Scope, filter AttachmentFilter) ([]AttachmentRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AttachmentRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if filter.RequirementID != "" && rec.RequirementID != filter.RequirementID {
			continue
		}
		if filter.NoteID != "" && rec.NoteID != filter.NoteID {
			continue
		}
		out = append(out, cloneAttachment(rec, false))
	}
	sortAttachmentsDesc(out)
	return out, nil
}

func sortAttachmentsDesc(records []AttachmentRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0; j-- {
			a, b := records[j-1], records[j]
			if a.CreatedAt.After(b.CreatedAt) || (a.CreatedAt.Equal(b.CreatedAt) && a.ID > b.ID) {
				break
			}
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

const attachmentMetaColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	requirement_id::text, COALESCE(note_id::text, ''), filename, content_type, size_bytes, sha256`

const attachmentColumns = attachmentMetaColumns + `, content`

func scanAttachment(row interface{ Scan(dest ...any) error }, withContent bool) (AttachmentRecord, error) {
	var rec AttachmentRecord
	var scopeKey string
	dest := []any{
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.RequirementID, &rec.NoteID, &rec.Filename, &rec.ContentType, &rec.SizeBytes, &rec.SHA256,
	}
	if withContent {
		dest = append(dest, &rec.Content)
	}
	if err := row.Scan(dest...); err != nil {
		return AttachmentRecord{}, err
	}
	return rec, nil
}

func scanAttachmentRow(row interface{ Scan(dest ...any) error }, withContent bool) (AttachmentRecord, *Error) {
	rec, err := scanAttachment(row, withContent)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AttachmentRecord{}, ErrNotFound()
	}
	return AttachmentRecord{}, ErrInternal()
}

type PGAttachmentStore struct{ db PGExecutor }

func NewPGAttachmentStore(db PGExecutor) *PGAttachmentStore {
	return &PGAttachmentStore{db: bindTxDB(db)}
}

func (s *PGAttachmentStore) Create(ctx context.Context, rec AttachmentRecord, actor string, now time.Time) (AttachmentRecord, *Error) {
	if s == nil || s.db == nil {
		return AttachmentRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `INSERT INTO collab.attachment (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, note_id, filename, content_type, size_bytes, sha256, content
	) SELECT $1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::uuid, $10::text, $11::text, $12, $13::text, $14::bytea
	FROM collab.requirement AS r
	WHERE r.tenant_id = $1::uuid AND r.id = $8::uuid AND r.archived_at IS NULL
	FOR SHARE
	RETURNING ` + attachmentColumns
	created, recErr := scanAttachmentRow(s.db.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.RequirementID, nullableScopeUUID(rec.NoteID), rec.Filename, rec.ContentType, rec.SizeBytes, rec.SHA256, rec.Content,
	), true)
	if recErr == nil {
		return created, nil
	}
	if recErr.Code == CodeNotFound {
		if parentErr := requirementChildWriteError(ctx, s.db, rec.Scope.TenantID, rec.RequirementID); parentErr != nil {
			return AttachmentRecord{}, parentErr
		}
		return AttachmentRecord{}, ErrInternal()
	}
	return AttachmentRecord{}, recErr
}

func (s *PGAttachmentStore) GetByID(ctx context.Context, id string) (AttachmentRecord, *Error) {
	if s == nil || s.db == nil {
		return AttachmentRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return AttachmentRecord{}, ErrNotFound()
	}
	return scanAttachmentRow(s.db.QueryRow(ctx, `SELECT `+attachmentColumns+` FROM collab.attachment WHERE id = $1::uuid`, id), true)
}

func (s *PGAttachmentStore) GetMeta(ctx context.Context, id string) (AttachmentRecord, *Error) {
	if s == nil || s.db == nil {
		return AttachmentRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return AttachmentRecord{}, ErrNotFound()
	}
	return scanAttachmentRow(s.db.QueryRow(ctx, `SELECT `+attachmentMetaColumns+` FROM collab.attachment WHERE id = $1::uuid`, id), false)
}

func (s *PGAttachmentStore) List(ctx context.Context, tenantID string, scope Scope, filter AttachmentFilter) ([]AttachmentRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + attachmentMetaColumns + ` FROM collab.attachment WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := 2
	switch scope.Kind {
	case ScopeKindWorkspace:
		sb.WriteString(` AND workspace_id = $2::uuid AND scope_kind IN ('workspace', 'project')`)
		args = append(args, scope.WorkspaceID)
		next = 3
	case ScopeKindProject:
		sb.WriteString(` AND scope_kind = 'project' AND workspace_id = $2::uuid AND project_id = $3::uuid`)
		args = append(args, scope.WorkspaceID, scope.ProjectID)
		next = 4
	}
	if filter.RequirementID != "" {
		sb.WriteString(` AND requirement_id = $` + strconv.Itoa(next) + `::uuid`)
		args = append(args, filter.RequirementID)
		next++
	}
	if filter.NoteID != "" {
		sb.WriteString(` AND note_id = $` + strconv.Itoa(next) + `::uuid`)
		args = append(args, filter.NoteID)
	}
	sb.WriteString(` ORDER BY created_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]AttachmentRecord, 0)
	for rows.Next() {
		rec, recErr := scanAttachmentRow(rows, false)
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

// ---- reviews ----

const (
	ReviewResultPassed   = "passed"
	ReviewResultReturned = "returned"
	ReviewResultRejected = "rejected"

	maxReviewOpinionBytes = 4000
)

// ReviewRecord is an immutable review conclusion attached to a requirement.
type ReviewRecord struct {
	ID            string
	Scope         Scope
	RequirementID string
	Result        string
	Opinion       string
	ReviewerID    string
	ReviewerType  string
	Rev           int64
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ReviewView is the API representation of a review record.
type ReviewView struct {
	ID            string `json:"id"`
	Scope         Scope  `json:"scope"`
	RequirementID string `json:"requirement_id"`
	Result        string `json:"result"`
	Opinion       string `json:"opinion"`
	ReviewerID    string `json:"reviewer_id"`
	ReviewerType  string `json:"reviewer_type"`
	Rev           int64  `json:"rev"`
	CreatedBy     string `json:"created_by"`
	UpdatedBy     string `json:"updated_by"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

func (r ReviewRecord) View() ReviewView {
	return ReviewView{
		ID:            r.ID,
		Scope:         r.Scope,
		RequirementID: r.RequirementID,
		Result:        r.Result,
		Opinion:       r.Opinion,
		ReviewerID:    r.ReviewerID,
		ReviewerType:  r.ReviewerType,
		Rev:           r.Rev,
		CreatedBy:     r.CreatedBy,
		UpdatedBy:     r.UpdatedBy,
		CreatedAt:     formatTime(r.CreatedAt),
		UpdatedAt:     formatTime(r.UpdatedAt),
	}
}

// ReviewStore persists immutable review records.
type ReviewStore interface {
	Create(ctx context.Context, rec ReviewRecord, actor string, now time.Time) (ReviewRecord, *Error)
	GetByID(ctx context.Context, id string) (ReviewRecord, *Error)
	ListByRequirement(ctx context.Context, tenantID, requirementID string) ([]ReviewRecord, *Error)
}

type MemoryReviewStore struct {
	mu      sync.RWMutex
	records map[string]ReviewRecord
}

func NewMemoryReviewStore() *MemoryReviewStore {
	return &MemoryReviewStore{records: map[string]ReviewRecord{}}
}

func (s *MemoryReviewStore) Create(_ context.Context, rec ReviewRecord, actor string, now time.Time) (ReviewRecord, *Error) {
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
	s.records[rec.ID] = rec
	return rec, nil
}

func (s *MemoryReviewStore) GetByID(_ context.Context, id string) (ReviewRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return ReviewRecord{}, ErrNotFound()
	}
	return rec, nil
}

func (s *MemoryReviewStore) ListByRequirement(_ context.Context, tenantID, requirementID string) ([]ReviewRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ReviewRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || rec.RequirementID != requirementID {
			continue
		}
		out = append(out, rec)
	}
	sortReviewsAsc(out)
	return out, nil
}

func sortReviewsAsc(records []ReviewRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0; j-- {
			a, b := records[j-1], records[j]
			if a.CreatedAt.Before(b.CreatedAt) || (a.CreatedAt.Equal(b.CreatedAt) && a.ID <= b.ID) {
				break
			}
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

const reviewColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	requirement_id::text, result, opinion, reviewer_id::text, reviewer_type`

func scanReview(row interface{ Scan(dest ...any) error }) (ReviewRecord, error) {
	var rec ReviewRecord
	var scopeKey string
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.RequirementID, &rec.Result, &rec.Opinion, &rec.ReviewerID, &rec.ReviewerType,
	)
	if err != nil {
		return ReviewRecord{}, err
	}
	return rec, nil
}

func scanReviewRow(row interface{ Scan(dest ...any) error }) (ReviewRecord, *Error) {
	rec, err := scanReview(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ReviewRecord{}, ErrNotFound()
	}
	return ReviewRecord{}, ErrInternal()
}

type PGReviewStore struct{ db PGExecutor }

func NewPGReviewStore(db PGExecutor) *PGReviewStore { return &PGReviewStore{db: bindTxDB(db)} }

func (s *PGReviewStore) Create(ctx context.Context, rec ReviewRecord, actor string, now time.Time) (ReviewRecord, *Error) {
	if s == nil || s.db == nil {
		return ReviewRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `INSERT INTO collab.review (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, result, opinion, reviewer_id, reviewer_type
	) SELECT $1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::text, $10::text, $11::uuid, $12::text
	FROM collab.requirement AS r
	WHERE r.tenant_id = $1::uuid AND r.id = $8::uuid AND r.archived_at IS NULL
	FOR SHARE
	RETURNING ` + reviewColumns
	created, recErr := scanReviewRow(s.db.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.RequirementID, rec.Result, rec.Opinion, rec.ReviewerID, rec.ReviewerType,
	))
	if recErr == nil {
		return created, nil
	}
	if recErr.Code == CodeNotFound {
		if parentErr := requirementChildWriteError(ctx, s.db, rec.Scope.TenantID, rec.RequirementID); parentErr != nil {
			return ReviewRecord{}, parentErr
		}
		return ReviewRecord{}, ErrInternal()
	}
	return ReviewRecord{}, recErr
}

func (s *PGReviewStore) GetByID(ctx context.Context, id string) (ReviewRecord, *Error) {
	if s == nil || s.db == nil {
		return ReviewRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return ReviewRecord{}, ErrNotFound()
	}
	return scanReviewRow(s.db.QueryRow(ctx, `SELECT `+reviewColumns+` FROM collab.review WHERE id = $1::uuid`, id))
}

func (s *PGReviewStore) ListByRequirement(ctx context.Context, tenantID, requirementID string) ([]ReviewRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	query := `SELECT ` + reviewColumns + ` FROM collab.review WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(ctx, query, tenantID, requirementID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]ReviewRecord, 0)
	for rows.Next() {
		rec, recErr := scanReviewRow(rows)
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
