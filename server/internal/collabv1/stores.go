package collabv1

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/audit"
)

// AuditCategoryCollab is the audit category for collaboration-domain events.
const AuditCategoryCollab = "collab"

// AuditCategoryCollabSecurity is the platform-level security audit category
// for collaboration identity/tenant resolution denials that have no trusted
// tenant attribution. Records use an empty TenantID and never a target tenant.
const AuditCategoryCollabSecurity = "collab_security"

// AuditRecord is a desensitized security audit record emitted on denied
// authorization and privileged reads. Metadata must never contain request
// bodies or tokens.
type AuditRecord struct {
	OccurredAt  time.Time
	TenantID    string
	WorkspaceID string
	ProjectID   string
	Category    string
	Action      string
	ActorType   string
	ActorID     string
	TargetType  string
	TargetID    string
	Result      string
	ReasonCode  string
	RequestID   string
	IP          string
	Metadata    map[string]any
}

// AuditSink receives audit records. The HTTP layer supplies an adapter backed
// by the existing audit table; tests use MemoryAuditSink.
type AuditSink interface {
	Record(ctx context.Context, rec AuditRecord)
}

// AuditTxSink optionally records audit records through a caller-owned
// transaction and reports write failures so the caller can roll back the
// associated mutation. Transactional event consumers require this capability
// when diagnostics must not outlive a rolled-back transaction.
type AuditTxSink interface {
	RecordTx(ctx context.Context, tx audit.Execer, rec AuditRecord) error
}

// NopAuditSink discards records.
type NopAuditSink struct{}

func (NopAuditSink) Record(context.Context, AuditRecord) {}

// MemoryAuditSink captures records for assertions.
type MemoryAuditSink struct {
	mu      sync.Mutex
	records []AuditRecord
}

func NewMemoryAuditSink() *MemoryAuditSink { return &MemoryAuditSink{} }

func (s *MemoryAuditSink) Record(_ context.Context, rec AuditRecord) {
	if rec.OccurredAt.IsZero() {
		rec.OccurredAt = time.Now().UTC()
	}
	s.mu.Lock()
	s.records = append(s.records, rec)
	s.mu.Unlock()
}

func (s *MemoryAuditSink) Records() []AuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditRecord, len(s.records))
	copy(out, s.records)
	return out
}

func (s *MemoryAuditSink) Reset() {
	s.mu.Lock()
	s.records = nil
	s.mu.Unlock()
}

// PGAuditSink writes collaboration audit records to the existing audit table
// through audit.Record. It is saturated only with desensitized fields. Write
// failures are logged through Logger (slog.Default when nil) so a missing
// security audit row is observable rather than silently dropped.
type PGAuditSink struct {
	DB     audit.Execer
	Logger *slog.Logger
}

func NewDBAuditSink(db audit.Execer) *PGAuditSink { return &PGAuditSink{DB: bindTxExecer(db)} }

type contextTxExecer struct {
	db audit.Execer
}

func bindTxExecer(db audit.Execer) audit.Execer {
	if db == nil {
		return nil
	}
	if _, ok := db.(*contextTxExecer); ok {
		return db
	}
	return &contextTxExecer{db: db}
}

func (e *contextTxExecer) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.Exec(ctx, sql, args...)
	}
	return e.db.Exec(ctx, sql, args...)
}

// Record writes an audit record best-effort through the configured database
// handle, matching the non-transactional AuditSink contract.
func (s *PGAuditSink) Record(ctx context.Context, rec AuditRecord) {
	if s == nil || s.DB == nil {
		return
	}
	_ = s.record(ctx, s.DB, rec)
}

// RecordTx writes an audit record through the caller-owned transaction and
// returns any write failure so the caller can roll back the mutation.
func (s *PGAuditSink) RecordTx(ctx context.Context, tx audit.Execer, rec AuditRecord) error {
	if s == nil {
		return fmt.Errorf("collabv1: audit sink is required")
	}
	if tx == nil {
		return fmt.Errorf("collabv1: audit transaction is required")
	}
	return s.record(ctx, tx, rec)
}

func (s *PGAuditSink) record(ctx context.Context, db audit.Execer, rec AuditRecord) error {
	if db == nil {
		return fmt.Errorf("collabv1: audit database is required")
	}
	category := rec.Category
	if category == "" {
		category = AuditCategoryCollab
	}
	targetType := rec.TargetType
	if targetType == "" {
		targetType = "scope"
	}
	actorType := rec.ActorType
	if actorType == "" {
		actorType = audit.ActorUser
	}
	result := rec.Result
	// Collaboration services use "failed" for failed operations; the shared
	// audit_event constraint stores that outcome as "failure".
	if result == "failed" {
		result = audit.ResultFailure
	}
	err := audit.Record(ctx, db, audit.Event{
		OccurredAt:  rec.OccurredAt,
		TenantID:    rec.TenantID,
		WorkspaceID: rec.WorkspaceID,
		ProjectID:   rec.ProjectID,
		Category:    category,
		Action:      rec.Action,
		ActorType:   actorType,
		ActorID:     rec.ActorID,
		TargetType:  targetType,
		TargetID:    rec.TargetID,
		Result:      result,
		ReasonCode:  rec.ReasonCode,
		Metadata:    rec.Metadata,
		RequestID:   rec.RequestID,
		IP:          rec.IP,
	})
	if err != nil {
		logger := s.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.ErrorContext(ctx, "collab audit record write failed",
			"category", category,
			"action", rec.Action,
			"result", rec.Result,
			"target_type", targetType,
			"error", err)
		return err
	}
	return nil
}

// ---- idempotency ----

// IdempotencyRecord is a completed write result stored for replay.
type IdempotencyRecord struct {
	Fingerprint string
	Status      int
	Body        []byte
	ContentType string
}

// IdempotencyStore implements the contract's replay rules after authorization
// has succeeded: same key and same request returns the original result, same
// key with a different request body returns 409 KEY_REUSED, and retries with
// the original key after a transient failure execute again.
type IdempotencyStore interface {
	// Begin returns a completed record to replay, or nil when the caller
	// should execute the handler. It returns 409 KEY_REUSED on a body mismatch
	// or a concurrent in-flight request with the same key.
	Begin(ctx context.Context, tenantID, key, fingerprint string) (*IdempotencyRecord, *Error)
	// Complete stores the handler response. Non-2xx responses release the key.
	Complete(ctx context.Context, tenantID, key, fingerprint string, status int, contentType string, body []byte) *Error
	// Abort releases a reservation without storing a result.
	Abort(ctx context.Context, tenantID, key, fingerprint string) *Error
}

type idempotencyEntry struct {
	fingerprint string
	done        bool
	record      IdempotencyRecord
}

// MemoryIdempotencyStore is a process-local IdempotencyStore for the contract
// skeleton and tests.
type MemoryIdempotencyStore struct {
	mu      sync.Mutex
	entries map[string]*idempotencyEntry
}

func NewMemoryIdempotencyStore() *MemoryIdempotencyStore {
	return &MemoryIdempotencyStore{entries: map[string]*idempotencyEntry{}}
}

func idempotencyMapKey(tenantID, key string) string { return tenantID + "\x00" + key }

func (s *MemoryIdempotencyStore) Begin(_ context.Context, tenantID, key, fingerprint string) (*IdempotencyRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[idempotencyMapKey(tenantID, key)]
	if !ok {
		s.entries[idempotencyMapKey(tenantID, key)] = &idempotencyEntry{fingerprint: fingerprint}
		return nil, nil
	}
	if entry.fingerprint != fingerprint {
		return nil, ErrKeyReused()
	}
	if !entry.done {
		return nil, ErrKeyReused()
	}
	replay := entry.record
	replay.Body = append([]byte(nil), entry.record.Body...)
	return &replay, nil
}

func (s *MemoryIdempotencyStore) Complete(_ context.Context, tenantID, key, fingerprint string, status int, contentType string, body []byte) *Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mapKey := idempotencyMapKey(tenantID, key)
	entry, ok := s.entries[mapKey]
	if !ok || entry.fingerprint != fingerprint {
		return nil
	}
	if status < 200 || status >= 300 {
		delete(s.entries, mapKey)
		return nil
	}
	entry.done = true
	entry.record = IdempotencyRecord{
		Fingerprint: fingerprint,
		Status:      status,
		ContentType: contentType,
		Body:        append([]byte(nil), body...),
	}
	return nil
}

func (s *MemoryIdempotencyStore) Abort(_ context.Context, tenantID, key, fingerprint string) *Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mapKey := idempotencyMapKey(tenantID, key)
	if entry, ok := s.entries[mapKey]; ok && entry.fingerprint == fingerprint && !entry.done {
		delete(s.entries, mapKey)
	}
	return nil
}
