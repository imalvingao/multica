package notice

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

const systemActorUUID = "00000000-0000-4000-8000-000000000000"

// PGStore persists notices and outbox rows in PostgreSQL tables collab.notice
// and collab.outbox.
type PGStore struct {
	DB trace.DBQuerier
}

// NewPGStore returns a PostgreSQL-backed notice store.
func NewPGStore(db trace.DBQuerier) *PGStore {
	return &PGStore{DB: db}
}

// WithQuerier returns a store bound to a transaction querier so notice
// consumption and outbox rows can commit atomically with the source event.
func (s *PGStore) WithQuerier(db trace.DBQuerier) Store {
	return &PGStore{DB: db}
}

// MarkEventConsumed records the notice consumer marker in collab.inbox_event.
func (s *PGStore) MarkEventConsumed(ctx context.Context, tenantID, eventID string, scope collabv1.Scope, createdBy string, at time.Time) (bool, error) {
	if s == nil || s.DB == nil {
		return false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(eventID) {
		return false, fmt.Errorf("consumed event requires canonical tenant and event UUIDs")
	}
	if err := scope.Validate(); err != nil {
		return false, fmt.Errorf("invalid consumed event scope: %s", err.Message)
	}
	if scope.TenantID != tenantID {
		return false, fmt.Errorf("consumed event scope tenant mismatch")
	}
	if !canonicalUUID(createdBy) {
		createdBy = systemActorUUID
	}
	at = at.UTC()
	ws, proj := nullableScopeIDs(scope)
	var id string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO collab.inbox_event (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at, consumer, event_id
		) VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid,
			1, $7::uuid, $7::uuid, $8, $8, $9, $10::uuid)
		ON CONFLICT (tenant_id, consumer, event_id) DO NOTHING
		RETURNING id::text
	`, uuid.NewString(), tenantID, string(scope.Kind), ws, proj, scopeKey(scope),
		createdBy, at, NoticeConsumer, eventID).Scan(&id)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return false, fmt.Errorf("mark notice event consumed: %w", err)
}

func scopeKey(scope collabv1.Scope) string {
	switch scope.Kind {
	case collabv1.ScopeKindWorkspace:
		return scope.WorkspaceID
	case collabv1.ScopeKindProject:
		return scope.ProjectID
	default:
		return scope.TenantID
	}
}

func nullableScopeIDs(scope collabv1.Scope) (workspaceID, projectID *string) {
	if scope.WorkspaceID != "" {
		w := scope.WorkspaceID
		workspaceID = &w
	}
	if scope.ProjectID != "" {
		p := scope.ProjectID
		projectID = &p
	}
	return workspaceID, projectID
}

type rowScanner interface {
	Scan(dest ...any) error
}

const noticeColumns = `id::text, tenant_id::text, scope_kind,
	COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
	rev, created_by::text, updated_by::text, created_at, updated_at,
	event_id::text, user_id::text, read_at`

func (s *PGStore) CreateNotice(ctx context.Context, rec NoticeRecord) (NoticeRecord, bool, error) {
	if s == nil || s.DB == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(rec.TenantID) || !canonicalUUID(rec.EventID) || !canonicalUUID(rec.UserID) {
		return NoticeRecord{}, false, fmt.Errorf("notice requires canonical tenant, event and user UUIDs")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if !canonicalUUID(rec.ID) {
		return NoticeRecord{}, false, fmt.Errorf("notice id must be a canonical UUID")
	}
	if rec.Rev <= 0 {
		rec.Rev = 1
	}
	if err := rec.Scope.Validate(); err != nil {
		return NoticeRecord{}, false, fmt.Errorf("invalid notice scope: %s", err.Message)
	}
	createdBy := rec.CreatedBy
	if !canonicalUUID(createdBy) {
		createdBy = systemActorUUID
	}
	updatedBy := rec.UpdatedBy
	if !canonicalUUID(updatedBy) {
		updatedBy = createdBy
	}
	now := time.Now().UTC()
	if !rec.CreatedAt.IsZero() {
		now = rec.CreatedAt.UTC()
	}
	updatedAt := rec.UpdatedAt.UTC()
	if rec.UpdatedAt.IsZero() {
		updatedAt = now
	}
	ws, proj := nullableScopeIDs(rec.Scope)
	var out NoticeRecord
	err := scanNoticeInto(s.DB.QueryRow(ctx, `
		INSERT INTO collab.notice (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at, event_id, user_id
		) VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid,
			$7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13::uuid)
		ON CONFLICT (tenant_id, event_id, user_id) DO NOTHING
		RETURNING `+noticeColumns,
		rec.ID, rec.TenantID, string(rec.Scope.Kind), ws, proj, scopeKey(rec.Scope),
		rec.Rev, createdBy, updatedBy, now, updatedAt, rec.EventID, rec.UserID,
	), &out)
	if err == nil {
		return out, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return NoticeRecord{}, false, fmt.Errorf("insert notice: %w", err)
	}
	existing, found, getErr := s.getNoticeByUnique(ctx, rec.TenantID, rec.EventID, rec.UserID)
	if getErr != nil {
		return NoticeRecord{}, false, getErr
	}
	if !found {
		return NoticeRecord{}, false, fmt.Errorf("notice dedupe conflict without stored row")
	}
	return existing, false, nil
}

// scanNoticeInto scans the standard noticeColumns into rec, deriving Scope.
func scanNoticeInto(row rowScanner, rec *NoticeRecord) error {
	var (
		scopeKind, workspaceID, projectID string
		createdAt, updatedAt              time.Time
		readAt                            *time.Time
	)
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &scopeKind, &workspaceID, &projectID,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &createdAt, &updatedAt,
		&rec.EventID, &rec.UserID, &readAt,
	); err != nil {
		return err
	}
	rec.Scope = collabv1.Scope{
		Kind:        collabv1.ScopeKind(scopeKind),
		TenantID:    rec.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	}
	rec.CreatedAt = createdAt.UTC()
	rec.UpdatedAt = updatedAt.UTC()
	if readAt != nil {
		t := readAt.UTC()
		rec.ReadAt = &t
	} else {
		rec.ReadAt = nil
	}
	return nil
}

func (s *PGStore) getNoticeByUnique(ctx context.Context, tenantID, eventID, userID string) (NoticeRecord, bool, error) {
	var rec NoticeRecord
	err := scanNoticeInto(s.DB.QueryRow(ctx, `
		SELECT `+noticeColumns+`
		  FROM collab.notice
		 WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND user_id = $3::uuid
	`, tenantID, eventID, userID), &rec)
	if errors.Is(err, pgx.ErrNoRows) {
		return NoticeRecord{}, false, nil
	}
	if err != nil {
		return NoticeRecord{}, false, fmt.Errorf("load notice by unique key: %w", err)
	}
	return rec, true, nil
}

func (s *PGStore) GetNotice(ctx context.Context, tenantID, userID, noticeID string) (NoticeRecord, bool, error) {
	if s == nil || s.DB == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(userID) || !canonicalUUID(noticeID) {
		return NoticeRecord{}, false, nil
	}
	var rec NoticeRecord
	err := scanNoticeInto(s.DB.QueryRow(ctx, `
		SELECT `+noticeColumns+`
		  FROM collab.notice
		 WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND id = $3::uuid
	`, tenantID, userID, noticeID), &rec)
	if errors.Is(err, pgx.ErrNoRows) {
		return NoticeRecord{}, false, nil
	}
	if err != nil {
		return NoticeRecord{}, false, fmt.Errorf("load notice: %w", err)
	}
	return rec, true, nil
}

func (s *PGStore) UpdateNoticeRead(ctx context.Context, tenantID, userID, noticeID string, expectedRev int64, at time.Time, updatedBy string) (NoticeRecord, bool, error) {
	if s == nil || s.DB == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(userID) || !canonicalUUID(noticeID) {
		return NoticeRecord{}, false, nil
	}
	if !canonicalUUID(updatedBy) {
		updatedBy = userID
	}
	at = at.UTC()
	var rec NoticeRecord
	err := scanNoticeInto(s.DB.QueryRow(ctx, `
		UPDATE collab.notice
		   SET read_at = COALESCE(read_at, $4), updated_at = $4, updated_by = $5::uuid, rev = rev + 1
		 WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND id = $3::uuid
		   AND read_at IS NULL AND rev = $6
		RETURNING `+noticeColumns,
		tenantID, userID, noticeID, at, updatedBy, expectedRev), &rec)
	if err == nil {
		return rec, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return NoticeRecord{}, false, fmt.Errorf("update notice read state: %w", err)
	}
	current, found, getErr := s.GetNotice(ctx, tenantID, userID, noticeID)
	if getErr != nil {
		return NoticeRecord{}, false, getErr
	}
	if !found {
		return NoticeRecord{}, false, nil
	}
	return current, false, nil
}

func (s *PGStore) ListNotices(ctx context.Context, filter NoticeFilter, afterTime time.Time, afterID string, limit int) ([]NoticeRecord, bool, error) {
	if s == nil || s.DB == nil {
		return nil, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(filter.TenantID) || !canonicalUUID(filter.UserID) {
		return nil, false, fmt.Errorf("list notices requires canonical tenant and user UUIDs")
	}
	if limit <= 0 {
		limit = 50
	}
	args := []any{filter.TenantID, filter.UserID}
	conds := []string{"tenant_id = $1::uuid", "user_id = $2::uuid"}
	add := func(value any, condFmt string) string {
		args = append(args, value)
		return fmt.Sprintf(condFmt, len(args))
	}
	if filter.ID != "" {
		if !canonicalUUID(filter.ID) {
			return nil, false, nil
		}
		conds = append(conds, "id = "+add(filter.ID, "$%d::uuid"))
	}
	switch filter.State {
	case NoticeStateUnread:
		conds = append(conds, "read_at IS NULL")
	case NoticeStateRead:
		conds = append(conds, "read_at IS NOT NULL")
	}
	if filter.Scope != nil {
		switch filter.Scope.Kind {
		case collabv1.ScopeKindWorkspace:
			conds = append(conds, "scope_kind IN ('workspace', 'project')")
			conds = append(conds, "workspace_id = "+add(filter.Scope.WorkspaceID, "$%d::uuid"))
		case collabv1.ScopeKindProject:
			conds = append(conds, "scope_kind = 'project'")
			conds = append(conds, "workspace_id = "+add(filter.Scope.WorkspaceID, "$%d::uuid"))
			conds = append(conds, "project_id = "+add(filter.Scope.ProjectID, "$%d::uuid"))
		}
	}
	if !afterTime.IsZero() || afterID != "" {
		if !afterTime.IsZero() && canonicalUUID(afterID) {
			timeArg := add(afterTime.UTC(), "$%d")
			idArg := add(afterID, "$%d::uuid")
			conds = append(conds, "(created_at < "+timeArg+" OR (created_at = "+timeArg+" AND id < "+idArg+"))")
		}
	}
	limitArg := add(limit+1, "$%d")
	rows, err := s.DB.Query(ctx, `
		SELECT `+noticeColumns+`
		  FROM collab.notice
		 WHERE `+strings.Join(conds, " AND ")+`
		 ORDER BY created_at DESC, id DESC
		 LIMIT `+limitArg, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list notices: %w", err)
	}
	defer rows.Close()
	out := make([]NoticeRecord, 0, limit)
	for rows.Next() {
		var rec NoticeRecord
		if scanErr := scanNoticeInto(rows, &rec); scanErr != nil {
			return nil, false, fmt.Errorf("scan notice: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate notices: %w", err)
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

const outboxColumns = `id::text, tenant_id::text, scope_kind,
	COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
	rev, created_by::text, updated_by::text, created_at, updated_at,
	event_id::text, destination, attempt, next_at, lease, status`

func scanOutboxInto(row rowScanner, rec *OutboxRecord) error {
	var (
		scopeKind, workspaceID, projectID string
		createdAt, updatedAt, nextAt      time.Time
		lease                             *time.Time
	)
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &scopeKind, &workspaceID, &projectID,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &createdAt, &updatedAt,
		&rec.EventID, &rec.Destination, &rec.Attempt, &nextAt, &lease, &rec.Status,
	); err != nil {
		return err
	}
	rec.Scope = collabv1.Scope{
		Kind:        collabv1.ScopeKind(scopeKind),
		TenantID:    rec.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	}
	rec.CreatedAt = createdAt.UTC()
	rec.UpdatedAt = updatedAt.UTC()
	rec.NextAt = nextAt.UTC()
	if lease != nil {
		t := lease.UTC()
		rec.Lease = &t
	} else {
		rec.Lease = nil
	}
	return nil
}

func (s *PGStore) EnqueueOutbox(ctx context.Context, rec OutboxRecord) (OutboxRecord, bool, error) {
	if s == nil || s.DB == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(rec.TenantID) || !canonicalUUID(rec.EventID) || strings.TrimSpace(rec.Destination) == "" {
		return OutboxRecord{}, false, fmt.Errorf("outbox row requires canonical tenant and event UUIDs and a destination")
	}
	if err := rec.Scope.Validate(); err != nil {
		return OutboxRecord{}, false, fmt.Errorf("invalid outbox scope: %s", err.Message)
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if !canonicalUUID(rec.ID) {
		return OutboxRecord{}, false, fmt.Errorf("outbox id must be a canonical UUID")
	}
	if rec.Rev <= 0 {
		rec.Rev = 1
	}
	if rec.Status == "" {
		rec.Status = OutboxPending
	}
	createdBy := rec.CreatedBy
	if !canonicalUUID(createdBy) {
		createdBy = systemActorUUID
	}
	updatedBy := rec.UpdatedBy
	if !canonicalUUID(updatedBy) {
		updatedBy = createdBy
	}
	now := time.Now().UTC()
	if !rec.CreatedAt.IsZero() {
		now = rec.CreatedAt.UTC()
	}
	updatedAt := rec.UpdatedAt.UTC()
	if rec.UpdatedAt.IsZero() {
		updatedAt = now
	}
	nextAt := rec.NextAt.UTC()
	if rec.NextAt.IsZero() {
		nextAt = now
	}
	ws, proj := nullableScopeIDs(rec.Scope)
	var out OutboxRecord
	err := scanOutboxInto(s.DB.QueryRow(ctx, `
		INSERT INTO collab.outbox (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			event_id, destination, attempt, next_at, lease, status
		) VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid,
			$7, $8::uuid, $9::uuid, $10, $11,
			$12::uuid, $13, $14, $15, NULL, $16)
		ON CONFLICT (tenant_id, event_id, destination) DO NOTHING
		RETURNING `+outboxColumns,
		rec.ID, rec.TenantID, string(rec.Scope.Kind), ws, proj, scopeKey(rec.Scope),
		rec.Rev, createdBy, updatedBy, now, updatedAt,
		rec.EventID, rec.Destination, rec.Attempt, nextAt, rec.Status,
	), &out)
	if err == nil {
		return out, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return OutboxRecord{}, false, fmt.Errorf("insert outbox row: %w", err)
	}
	existing, found, getErr := s.getOutboxByUnique(ctx, rec.TenantID, rec.EventID, rec.Destination)
	if getErr != nil {
		return OutboxRecord{}, false, getErr
	}
	if !found {
		return OutboxRecord{}, false, fmt.Errorf("outbox dedupe conflict without stored row")
	}
	return existing, false, nil
}

func (s *PGStore) getOutboxByUnique(ctx context.Context, tenantID, eventID, destination string) (OutboxRecord, bool, error) {
	var rec OutboxRecord
	err := scanOutboxInto(s.DB.QueryRow(ctx, `
		SELECT `+outboxColumns+`
		  FROM collab.outbox
		 WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3
	`, tenantID, eventID, destination), &rec)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxRecord{}, false, nil
	}
	if err != nil {
		return OutboxRecord{}, false, fmt.Errorf("load outbox row: %w", err)
	}
	return rec, true, nil
}

func (s *PGStore) ClaimOutbox(ctx context.Context, filter OutboxClaimFilter, now, leaseUntil time.Time) ([]OutboxRecord, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("notice store database is required")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	now = now.UTC()
	leaseUntil = leaseUntil.UTC()
	args := []any{now, leaseUntil, limit}
	conds := []string{
		"destination LIKE 'notice:%'",
		"((status = 'pending' AND next_at <= $1) OR (status = 'leased' AND lease IS NOT NULL AND lease <= $1))",
	}
	if filter.TenantID != "" {
		if !canonicalUUID(filter.TenantID) {
			return []OutboxRecord{}, nil
		}
		args = append(args, filter.TenantID)
		conds = append(conds, fmt.Sprintf("tenant_id = $%d::uuid", len(args)))
	}
	if filter.EventID != "" {
		if !canonicalUUID(filter.EventID) {
			return []OutboxRecord{}, nil
		}
		args = append(args, filter.EventID)
		conds = append(conds, fmt.Sprintf("event_id = $%d::uuid", len(args)))
	}
	rows, err := s.DB.Query(ctx, `
		WITH claimed AS (
			SELECT id
			  FROM collab.outbox
			 WHERE `+strings.Join(conds, " AND ")+`
			 ORDER BY next_at ASC, id ASC
			 LIMIT $3
			 FOR UPDATE SKIP LOCKED
		)
		UPDATE collab.outbox AS o
		   SET status = 'leased',
		       lease = $2,
		       attempt = o.attempt + 1,
		       rev = o.rev + 1,
		       updated_at = $1
		  FROM claimed AS c
		 WHERE o.id = c.id
		RETURNING `+prefixedOutboxColumns("o"), args...)
	if err != nil {
		return nil, fmt.Errorf("claim outbox rows: %w", err)
	}
	defer rows.Close()
	out := make([]OutboxRecord, 0, limit)
	for rows.Next() {
		var rec OutboxRecord
		if scanErr := scanOutboxInto(rows, &rec); scanErr != nil {
			return nil, fmt.Errorf("scan claimed outbox row: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed outbox rows: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].NextAt.Equal(out[j].NextAt) {
			return out[i].NextAt.Before(out[j].NextAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func prefixedOutboxColumns(alias string) string {
	return strings.Join([]string{
		alias + ".id::text",
		alias + ".tenant_id::text",
		alias + ".scope_kind",
		"COALESCE(" + alias + ".workspace_id::text, '')",
		"COALESCE(" + alias + ".project_id::text, '')",
		alias + ".rev",
		alias + ".created_by::text",
		alias + ".updated_by::text",
		alias + ".created_at",
		alias + ".updated_at",
		alias + ".event_id::text",
		alias + ".destination",
		alias + ".attempt",
		alias + ".next_at",
		alias + ".lease",
		alias + ".status",
	}, ", ")
}

func (s *PGStore) CompleteOutbox(ctx context.Context, tenantID, outboxID string, attempt int, claimRev int64, status string, nextAt time.Time, lease *time.Time, now time.Time, updatedBy string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(outboxID) {
		return fmt.Errorf("outbox requires canonical tenant and id UUIDs")
	}
	if !canonicalUUID(updatedBy) {
		updatedBy = systemActorUUID
	}
	now = now.UTC()
	nextAt = nextAt.UTC()
	var leaseVal *time.Time
	if lease != nil {
		t := lease.UTC()
		leaseVal = &t
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE collab.outbox
		   SET status = $5, next_at = $6, lease = $7, updated_at = $8,
		       updated_by = $9::uuid, rev = rev + 1
		 WHERE tenant_id = $1::uuid AND id = $2::uuid AND attempt = $3 AND rev = $4
		   AND status = 'leased' AND lease IS NOT NULL AND destination LIKE 'notice:%'
	`, tenantID, outboxID, attempt, claimRev, status, nextAt, leaseVal, now, updatedBy)
	if err != nil {
		return fmt.Errorf("complete outbox row: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("outbox row %s claim attempt %d rev %d no longer matches", outboxID, attempt, claimRev)
	}
	return nil
}

func (s *PGStore) GetOutbox(ctx context.Context, tenantID, outboxID string) (OutboxRecord, bool, error) {
	if s == nil || s.DB == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(outboxID) {
		return OutboxRecord{}, false, nil
	}
	var rec OutboxRecord
	err := scanOutboxInto(s.DB.QueryRow(ctx, `
		SELECT `+outboxColumns+`
		  FROM collab.outbox
		 WHERE tenant_id = $1::uuid AND id = $2::uuid
	`, tenantID, outboxID), &rec)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxRecord{}, false, nil
	}
	if err != nil {
		return OutboxRecord{}, false, fmt.Errorf("load outbox row: %w", err)
	}
	return rec, true, nil
}

func (s *PGStore) RetryOutbox(ctx context.Context, tenantID, outboxID string, now time.Time, updatedBy string) (OutboxRecord, bool, error) {
	if s == nil || s.DB == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(outboxID) {
		return OutboxRecord{}, false, nil
	}
	if !canonicalUUID(updatedBy) {
		updatedBy = systemActorUUID
	}
	now = now.UTC()
	var rec OutboxRecord
	err := scanOutboxInto(s.DB.QueryRow(ctx, `
		UPDATE collab.outbox
		   SET status = 'pending', attempt = 0, lease = NULL, next_at = $3,
		       updated_at = $3, updated_by = $4::uuid, rev = rev + 1
		 WHERE tenant_id = $1::uuid AND id = $2::uuid
		   AND destination LIKE 'notice:%'
		   AND status IN ('failed', 'dead') AND lease IS NULL
		RETURNING `+outboxColumns,
		tenantID, outboxID, now, updatedBy), &rec)
	if err == nil {
		return rec, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return OutboxRecord{}, false, fmt.Errorf("retry outbox row: %w", err)
	}
	current, found, getErr := s.GetOutbox(ctx, tenantID, outboxID)
	if getErr != nil {
		return OutboxRecord{}, false, getErr
	}
	if !found {
		return OutboxRecord{}, false, nil
	}
	return current, false, nil
}

func (s *PGStore) ListOutboxForEvent(ctx context.Context, tenantID, eventID string) ([]OutboxRecord, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("notice store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(eventID) {
		return []OutboxRecord{}, nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT `+outboxColumns+`
		  FROM collab.outbox
		 WHERE tenant_id = $1::uuid AND event_id = $2::uuid
		 ORDER BY id ASC
	`, tenantID, eventID)
	if err != nil {
		return nil, fmt.Errorf("list outbox rows for event: %w", err)
	}
	defer rows.Close()
	out := make([]OutboxRecord, 0)
	for rows.Next() {
		var rec OutboxRecord
		if scanErr := scanOutboxInto(rows, &rec); scanErr != nil {
			return nil, fmt.Errorf("scan outbox row: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate outbox rows: %w", err)
	}
	return out, nil
}

func canonicalUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && strings.ToLower(value) == parsed.String()
}
