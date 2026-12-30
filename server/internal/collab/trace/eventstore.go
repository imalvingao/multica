package trace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// EventStore is the append-only process-event persistence port. Implementations
// provide no update or delete operation; a correction is another Append with
// CorrectsEventID set.
type EventStore interface {
	Append(ctx context.Context, input EventInput) (EventEnvelope, error)
	// ListEvents returns events ordered by (occurred_at, event_id) ascending
	// starting after afterKey/afterID. The boolean is true when another match
	// exists beyond the returned slice.
	ListEvents(ctx context.Context, filter EventFilter, afterKey, afterID string, limit int) ([]EventEnvelope, bool, error)
}

// EventReader loads immutable events by tenant and ID. It is separate from
// EventStore so read-side consumers such as notices can resolve an event
// referenced by an outbox row without widening the append/list port.
type EventReader interface {
	GetEvent(ctx context.Context, tenantID, eventID string) (EventEnvelope, bool, error)
}

// EventBatchReader optionally batch-loads events for a tenant. Missing IDs are
// omitted from the returned map.
type EventBatchReader interface {
	GetEvents(ctx context.Context, tenantID string, eventIDs []string) (map[string]EventEnvelope, error)
}

// DBQuerier is satisfied by *pgxpool.Pool and pgx.Tx.
type DBQuerier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// TxBeginner is satisfied by *pgxpool.Pool and handler.TxStarter.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// MemoryEventStore is a concurrency-safe in-memory EventStore.
type MemoryEventStore struct {
	mu     sync.Mutex
	events []EventEnvelope
	seq    map[string]int64
	Now    func() time.Time
}

// NewMemoryEventStore returns an empty in-memory event store.
func NewMemoryEventStore() *MemoryEventStore {
	return &MemoryEventStore{seq: map[string]int64{}}
}

func (s *MemoryEventStore) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Append validates and stores a new event, allocating the next seq per
// (tenant, source, stream).
func (s *MemoryEventStore) Append(_ context.Context, input EventInput) (EventEnvelope, error) {
	eventID := strings.TrimSpace(input.EventID)
	if eventID == "" {
		eventID = uuid.NewString()
	}
	if !canonicalUUID(eventID) {
		return EventEnvelope{}, fmt.Errorf("event_id must be a canonical UUID")
	}
	now := s.now()
	ev, err := BuildEventEnvelope(input, eventID, 1, now)
	if err != nil {
		return EventEnvelope{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.events {
		if existing.EventID != ev.EventID {
			continue
		}
		if existing.TenantID == ev.TenantID {
			// Retrying the same event ID is idempotent and returns the stored
			// immutable event unchanged.
			return cloneEnvelope(existing), nil
		}
		return EventEnvelope{}, fmt.Errorf("event %s already exists; events are append-only", ev.EventID)
	}
	// Sequences are allocated per (tenant, source, stream) so each source
	// observes a contiguous sequence for a stream regardless of other sources.
	key := streamSeqKey(ev.TenantID, ev.Source, ev.StreamID)
	seq := s.seq[key] + 1
	ev.Seq = seq
	s.seq[key] = seq
	s.events = append(s.events, cloneEnvelope(ev))
	return cloneEnvelope(ev), nil
}

func streamSeqKey(tenantID, source, stream string) string {
	return tenantID + "\x00" + source + "\x00" + stream
}

// GetEvent returns one immutable event when it belongs to tenantID.
func (s *MemoryEventStore) GetEvent(_ context.Context, tenantID, eventID string) (EventEnvelope, bool, error) {
	if s == nil || tenantID == "" || eventID == "" {
		return EventEnvelope{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ev := range s.events {
		if ev.TenantID == tenantID && ev.EventID == eventID {
			return cloneEnvelope(ev), true, nil
		}
	}
	return EventEnvelope{}, false, nil
}

// GetEvents batch-loads immutable events for tenantID.
func (s *MemoryEventStore) GetEvents(_ context.Context, tenantID string, eventIDs []string) (map[string]EventEnvelope, error) {
	out := make(map[string]EventEnvelope, len(eventIDs))
	if s == nil || tenantID == "" || len(eventIDs) == 0 {
		return out, nil
	}
	wanted := make(map[string]bool, len(eventIDs))
	for _, id := range eventIDs {
		wanted[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ev := range s.events {
		if ev.TenantID == tenantID && wanted[ev.EventID] {
			out[ev.EventID] = cloneEnvelope(ev)
		}
	}
	return out, nil
}

// ListEvents applies filters, per-item cursor pagination and stable ordering.
func (s *MemoryEventStore) ListEvents(_ context.Context, filter EventFilter, afterKey, afterID string, limit int) ([]EventEnvelope, bool, error) {
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	s.mu.Lock()
	candidates := make([]EventEnvelope, len(s.events))
	copy(candidates, s.events)
	s.mu.Unlock()

	matched := make([]EventEnvelope, 0, len(candidates))
	for _, raw := range candidates {
		ev := cloneEnvelope(raw)
		if !matchEventFilter(ev, filter) {
			continue
		}
		if !eventAfterCursor(ev, afterKey, afterID) {
			continue
		}
		matched = append(matched, ev)
	}
	sort.Slice(matched, func(i, j int) bool {
		ti, _ := parseTime(matched[i].OccurredAt)
		tj, _ := parseTime(matched[j].OccurredAt)
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return matched[i].EventID < matched[j].EventID
	})
	hasMore := len(matched) > limit
	if hasMore {
		matched = matched[:limit]
	}
	return matched, hasMore, nil
}

func matchEventFilter(ev EventEnvelope, filter EventFilter) bool {
	if filter.TenantID != "" && ev.TenantID != filter.TenantID {
		return false
	}
	if !scopeContainsEvent(filter.Scope, ev.Scope) {
		return false
	}
	if filter.EntityType != "" || filter.EntityID != "" {
		if !eventMatchesEntity(ev, filter.EntityType, filter.EntityID) {
			return false
		}
	}
	if len(filter.Types) > 0 {
		found := false
		for _, typ := range filter.Types {
			if ev.Type == typ {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if filter.Source != "" && ev.Source != filter.Source {
		return false
	}
	if filter.ActorType != "" && ev.Actor.Type != filter.ActorType {
		return false
	}
	if filter.ActorID != "" {
		if ev.Actor.ID == nil || *ev.Actor.ID != filter.ActorID {
			return false
		}
	}
	if filter.TaskID != "" {
		taskMatched := ev.Actor.TaskID == filter.TaskID
		if !taskMatched {
			if v, ok := ev.Refs["task_id"].(string); ok && v == filter.TaskID {
				taskMatched = true
			}
		}
		if !taskMatched {
			if v, ok := ev.Payload["task_id"].(string); ok && v == filter.TaskID {
				taskMatched = true
			}
		}
		if !taskMatched {
			return false
		}
	}
	if filter.FailureKind != "" {
		if !eventMatchesFailure(ev, filter.FailureKind) {
			return false
		}
	}
	at, err := parseTime(ev.OccurredAt)
	if err != nil {
		return false
	}
	if !filter.Since.IsZero() && at.Before(filter.Since) {
		return false
	}
	if !filter.Until.IsZero() && at.After(filter.Until) {
		return false
	}
	return true
}

func eventMatchesFailure(ev EventEnvelope, kind string) bool {
	if wantType, ok := FailureEventType(kind); ok && ev.Type == wantType {
		return true
	}
	payloadKind, _ := ev.Payload["failure_kind"].(string)
	return payloadKind == kind
}

func eventAfterCursor(ev EventEnvelope, afterKey, afterID string) bool {
	if afterKey == "" && afterID == "" {
		return true
	}
	at, err := parseTime(ev.OccurredAt)
	if err != nil {
		return false
	}
	return compareCursor(at, ev.EventID, afterKey, afterID)
}

// PGEventStore persists process events in collab.event.
type PGEventStore struct {
	DB  DBQuerier
	Tx  TxBeginner
	Now func() time.Time
}

// NewPGEventStore returns a PostgreSQL-backed event store. tx supplies
// transactions for sequence allocation; when nil, DB must also implement
// TxBeginner.
func NewPGEventStore(db DBQuerier, tx TxBeginner) *PGEventStore {
	if tx == nil {
		if beginner, ok := db.(TxBeginner); ok {
			tx = beginner
		}
	}
	return &PGEventStore{DB: db, Tx: tx}
}

func (s *PGEventStore) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Append writes one immutable event in a transaction. Sequence allocation uses
// a transaction-scoped advisory lock on (tenant, source, stream) so concurrent
// writers obtain strictly increasing per-source-stream sequence numbers without
// gaps visible to committed readers.
func (s *PGEventStore) Append(ctx context.Context, input EventInput) (EventEnvelope, error) {
	if s == nil || s.DB == nil {
		return EventEnvelope{}, fmt.Errorf("event store database is required")
	}
	if s.Tx == nil {
		return EventEnvelope{}, fmt.Errorf("event store requires transaction support for sequence allocation")
	}
	tx, err := s.Tx.Begin(ctx)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("begin event transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ev, err := s.appendInTx(ctx, tx, input)
	if err != nil {
		return EventEnvelope{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return EventEnvelope{}, fmt.Errorf("commit event transaction: %w", err)
	}
	return ev, nil
}

// AppendTx appends inside a caller-owned transaction so the source business
// change and the process event commit atomically.
func (s *PGEventStore) AppendTx(ctx context.Context, tx pgx.Tx, input EventInput) (EventEnvelope, error) {
	if tx == nil {
		return EventEnvelope{}, fmt.Errorf("event transaction is required")
	}
	return s.appendInTx(ctx, tx, input)
}

func (s *PGEventStore) appendInTx(ctx context.Context, tx pgx.Tx, input EventInput) (EventEnvelope, error) {
	eventID := strings.TrimSpace(input.EventID)
	if eventID == "" {
		eventID = uuid.NewString()
	}
	if !canonicalUUID(eventID) {
		return EventEnvelope{}, fmt.Errorf("event_id must be a canonical UUID")
	}
	stream := strings.TrimSpace(input.StreamID)
	if stream == "" {
		if input.EntityType == "" || input.EntityID == "" {
			return EventEnvelope{}, fmt.Errorf("stream_id or entity_type and entity_id are required")
		}
		stream = input.EntityType + ":" + input.EntityID
	}
	// Validate the full envelope shape before taking a stream lock or writing.
	built, err := BuildEventEnvelope(input, eventID, 1, s.now())
	if err != nil {
		return EventEnvelope{}, err
	}
	// Idempotent retry: the same event_id returns the stored immutable event.
	if existing, found, loadErr := loadEventByID(ctx, tx, built.EventID); loadErr != nil {
		return EventEnvelope{}, fmt.Errorf("check existing event: %w", loadErr)
	} else if found {
		if existing.TenantID != built.TenantID {
			return EventEnvelope{}, fmt.Errorf("event %s already exists; events are append-only", built.EventID)
		}
		return existing, nil
	}
	tenantID := built.TenantID
	stream = built.StreamID
	// Sequences are allocated per (tenant, source, stream) so demand and
	// execution consumers each observe a contiguous sequence for the same
	// stream, matching the event_source_stream_seq_unique constraint.
	lockKey := tenantID + "|" + built.Source + "|" + stream
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return EventEnvelope{}, fmt.Errorf("lock event stream: %w", err)
	}
	var nextSeq int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) + 1
		  FROM collab.event
		 WHERE tenant_id = $1::uuid AND source = $2 AND stream = $3
	`, tenantID, built.Source, stream).Scan(&nextSeq); err != nil {
		return EventEnvelope{}, fmt.Errorf("allocate event seq: %w", err)
	}
	now := s.now()
	ev, err := BuildEventEnvelope(input, eventID, nextSeq, now)
	if err != nil {
		return EventEnvelope{}, err
	}
	actorRaw, err := json.Marshal(ev.Actor)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("marshal actor: %w", err)
	}
	refsRaw, err := json.Marshal(ev.Refs)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("marshal refs: %w", err)
	}
	payloadRaw, err := json.Marshal(ev.Payload)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("marshal payload: %w", err)
	}
	occurredAt, _ := parseTime(ev.OccurredAt)
	createdBy := ev.Actor.ActorUUID()
	var workspaceID, projectID any
	if ev.Scope.WorkspaceID != "" {
		workspaceID = ev.Scope.WorkspaceID
	}
	if ev.Scope.ProjectID != "" {
		projectID = ev.Scope.ProjectID
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO collab.event (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			stream, seq, type, actor, source, refs, at, payload, trace_id
		) VALUES (
			$1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid,
			1, $7::uuid, $7::uuid, $8, $8,
			$9, $10, $11, $12::jsonb, $13, $14::jsonb, $15, $16::jsonb, $17
		) ON CONFLICT (id) DO NOTHING
	`, ev.EventID, ev.TenantID, string(ev.Scope.Kind), workspaceID, projectID, ev.Scope.ScopeKey(),
		createdBy, now, ev.StreamID, ev.Seq, ev.Type, string(actorRaw), ev.Source,
		string(refsRaw), occurredAt, string(payloadRaw), ev.TraceID)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("insert event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existing, found, loadErr := loadEventByID(ctx, tx, ev.EventID)
		if loadErr != nil {
			return EventEnvelope{}, fmt.Errorf("load existing event: %w", loadErr)
		}
		if !found {
			return EventEnvelope{}, fmt.Errorf("insert event: conflict for %s", ev.EventID)
		}
		if existing.TenantID != ev.TenantID {
			return EventEnvelope{}, fmt.Errorf("event %s already exists; events are append-only", ev.EventID)
		}
		return existing, nil
	}
	return ev, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if ok := asPgError(err, &pgErr); ok {
		return pgErr.Code == "23505"
	}
	return false
}

func asPgError(err error, target **pgconn.PgError) bool {
	for err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok {
			*target = pgErr
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func loadEventByID(ctx context.Context, q DBQuerier, eventID string) (EventEnvelope, bool, error) {
	row := q.QueryRow(ctx, `
		SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		       COALESCE(project_id::text, ''), source, stream, seq, type, actor::text,
		       COALESCE(refs, '{}'::jsonb)::text, COALESCE(payload, '{}'::jsonb)::text,
		       at, COALESCE(trace_id, '')
		  FROM collab.event
		 WHERE id = $1::uuid
	`, eventID)
	ev, err := scanEvent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EventEnvelope{}, false, nil
		}
		return EventEnvelope{}, false, err
	}
	return ev, true, nil
}

// GetEvent returns one immutable event when it belongs to tenantID.
func (s *PGEventStore) GetEvent(ctx context.Context, tenantID, eventID string) (EventEnvelope, bool, error) {
	if s == nil || s.DB == nil {
		return EventEnvelope{}, false, fmt.Errorf("event store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(eventID) {
		return EventEnvelope{}, false, nil
	}
	ev, found, err := loadEventByID(ctx, s.DB, eventID)
	if err != nil {
		return EventEnvelope{}, false, fmt.Errorf("load event: %w", err)
	}
	if !found || ev.TenantID != tenantID {
		return EventEnvelope{}, false, nil
	}
	return ev, true, nil
}

// GetEvents batch-loads immutable events for tenantID.
func (s *PGEventStore) GetEvents(ctx context.Context, tenantID string, eventIDs []string) (map[string]EventEnvelope, error) {
	out := make(map[string]EventEnvelope, len(eventIDs))
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("event store database is required")
	}
	if !canonicalUUID(tenantID) || len(eventIDs) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(eventIDs))
	seen := map[string]bool{}
	for _, id := range eventIDs {
		if !canonicalUUID(id) || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, tenantID)
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		placeholders[i] = fmt.Sprintf("$%d::uuid", i+2)
	}
	rows, err := s.DB.Query(ctx, `
		SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		       COALESCE(project_id::text, ''), source, stream, seq, type, actor::text,
		       COALESCE(refs, '{}'::jsonb)::text, COALESCE(payload, '{}'::jsonb)::text,
		       at, COALESCE(trace_id, '')
		  FROM collab.event
		 WHERE tenant_id = $1::uuid AND id IN (`+strings.Join(placeholders, ", ")+`)
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("load events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		ev, scanErr := scanEvent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan event: %w", scanErr)
		}
		out[ev.EventID] = ev
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(row rowScanner) (EventEnvelope, error) {
	var (
		ev                        EventEnvelope
		scopeKind                 string
		workspaceID, projectID    string
		seq                       int64
		actorRaw, refsRaw, payRaw string
		occurredAt                time.Time
		traceID                   string
	)
	if err := row.Scan(&ev.EventID, &ev.TenantID, &scopeKind, &workspaceID, &projectID,
		&ev.Source, &ev.StreamID, &seq, &ev.Type, &actorRaw, &refsRaw, &payRaw,
		&occurredAt, &traceID); err != nil {
		return EventEnvelope{}, err
	}
	ev.Scope = collabv1.Scope{
		Kind:        collabv1.ScopeKind(scopeKind),
		TenantID:    ev.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	}
	ev.Seq = seq
	ev.SchemaVersion = EventSchemaVersion
	ev.OccurredAt = formatTime(occurredAt)
	ev.TraceID = traceID
	if actorRaw != "" {
		if err := json.Unmarshal([]byte(actorRaw), &ev.Actor); err != nil {
			return EventEnvelope{}, fmt.Errorf("decode event actor: %w", err)
		}
	}
	ev.Refs = map[string]any{}
	if refsRaw != "" {
		if err := json.Unmarshal([]byte(refsRaw), &ev.Refs); err != nil {
			return EventEnvelope{}, fmt.Errorf("decode event refs: %w", err)
		}
	}
	ev.Payload = map[string]any{}
	if payRaw != "" {
		if err := json.Unmarshal([]byte(payRaw), &ev.Payload); err != nil {
			return EventEnvelope{}, fmt.Errorf("decode event payload: %w", err)
		}
	}
	return ev, nil
}

// ListEvents queries collab.event with filters, cursor and stable ordering.
func (s *PGEventStore) ListEvents(ctx context.Context, filter EventFilter, afterKey, afterID string, limit int) ([]EventEnvelope, bool, error) {
	if s == nil || s.DB == nil {
		return nil, false, fmt.Errorf("event store database is required")
	}
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	var sb strings.Builder
	args := make([]any, 0, 16)
	add := func(cond string, value any) {
		args = append(args, value)
		fmt.Fprintf(&sb, " AND "+cond, len(args))
	}
	sb.WriteString(`SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		COALESCE(project_id::text, ''), source, stream, seq, type, actor::text,
		COALESCE(refs, '{}'::jsonb)::text, COALESCE(payload, '{}'::jsonb)::text,
		at, COALESCE(trace_id, '')
		FROM collab.event WHERE true`)
	if filter.TenantID == "" {
		return nil, false, fmt.Errorf("tenant_id is required")
	}
	add("tenant_id = $%d::uuid", filter.TenantID)
	if filter.Scope != nil {
		switch filter.Scope.Kind {
		case collabv1.ScopeKindTenant:
		case collabv1.ScopeKindWorkspace:
			add("workspace_id = $%d::uuid", filter.Scope.WorkspaceID)
		case collabv1.ScopeKindProject:
			add("workspace_id = $%d::uuid", filter.Scope.WorkspaceID)
			add("project_id = $%d::uuid", filter.Scope.ProjectID)
		default:
			return nil, false, fmt.Errorf("invalid filter scope")
		}
	}
	if filter.EntityID != "" {
		idArg := len(args) + 1
		args = append(args, filter.EntityID)
		refCond := fmt.Sprintf(`EXISTS (
			SELECT 1 FROM jsonb_each(refs) AS kv
			 WHERE kv.value = to_jsonb($%d::text)
			    OR (jsonb_typeof(kv.value) = 'array' AND kv.value @> to_jsonb(ARRAY[$%d::text]))
		)`, idArg, idArg)
		if filter.EntityType != "" {
			streamArg := len(args) + 1
			args = append(args, filter.EntityType+":"+filter.EntityID)
			sb.WriteString(fmt.Sprintf(" AND (stream = $%d OR %s)", streamArg, refCond))
		} else {
			sb.WriteString(" AND " + refCond)
		}
	}
	if len(filter.Types) > 0 {
		add("type = ANY($%d::text[])", filter.Types)
	}
	if filter.Source != "" {
		add("source = $%d", filter.Source)
	}
	if filter.ActorType != "" {
		add("actor->>'type' = $%d", filter.ActorType)
	}
	if filter.ActorID != "" {
		add("actor->>'id' = $%d", filter.ActorID)
	}
	if filter.TaskID != "" {
		taskArg := len(args) + 1
		args = append(args, filter.TaskID)
		sb.WriteString(fmt.Sprintf(" AND (actor->>'task_id' = $%d OR refs->>'task_id' = $%d OR payload->>'task_id' = $%d)", taskArg, taskArg, taskArg))
	}
	if filter.FailureKind != "" {
		kindArg := len(args) + 1
		args = append(args, filter.FailureKind)
		if typ, ok := FailureEventType(filter.FailureKind); ok {
			typeArg := len(args) + 1
			args = append(args, typ)
			sb.WriteString(fmt.Sprintf(" AND (payload->>'failure_kind' = $%d OR type = $%d)", kindArg, typeArg))
		} else {
			sb.WriteString(fmt.Sprintf(" AND payload->>'failure_kind' = $%d", kindArg))
		}
	}
	if !filter.Since.IsZero() {
		add("at >= $%d", filter.Since.UTC())
	}
	if !filter.Until.IsZero() {
		add("at <= $%d", filter.Until.UTC())
	}
	if afterKey != "" || afterID != "" {
		afterTime, err := parseTime(afterKey)
		if err != nil {
			return nil, false, fmt.Errorf("invalid cursor time: %w", err)
		}
		timeArg := len(args) + 1
		args = append(args, afterTime)
		idArg := len(args) + 1
		args = append(args, afterID)
		sb.WriteString(fmt.Sprintf(" AND (at, id) > ($%d, $%d::uuid)", timeArg, idArg))
	}
	limitArg := len(args) + 1
	args = append(args, limit+1)
	sb.WriteString(fmt.Sprintf(" ORDER BY at ASC, id ASC LIMIT $%d", limitArg))
	rows, err := s.DB.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, false, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	out := make([]EventEnvelope, 0, limit)
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, false, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate events: %w", err)
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}
