package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PGSplitStore persists split.v1 state in the collab.split_* tables. All
// statements route through the ambient request transaction when present.
type PGSplitStore struct {
	db PGExecutor
}

var _ SplitStore = (*PGSplitStore)(nil)

// NewPGSplitStore builds a PostgreSQL-backed split store.
func NewPGSplitStore(db PGExecutor) *PGSplitStore {
	return &PGSplitStore{db: bindTxDB(db)}
}

func (s *PGSplitStore) GetPolicy(ctx context.Context, templateID string) (int64, SplitPolicyConfig, *Error) {
	if s == nil || s.db == nil || !ValidUUID(templateID) {
		return 0, DefaultSplitPolicy(), nil
	}
	var rev int64
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT rev, config FROM collab.split_policy WHERE template_id = $1::uuid`, templateID).Scan(&rev, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, DefaultSplitPolicy(), nil
	}
	if err != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	cfg, perr := decodeSplitPolicy(raw)
	if perr != nil {
		return 0, SplitPolicyConfig{}, perr
	}
	return rev, cfg, nil
}

func (s *PGSplitStore) PutPolicy(ctx context.Context, templateID string, expectedRev int64, cfg SplitPolicyConfig, actor string, now time.Time) (int64, SplitPolicyConfig, *Error) {
	if s == nil || s.db == nil || !ValidUUID(templateID) {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	raw, jerr := json.Marshal(cfg)
	if jerr != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	var curRev int64
	err := s.db.QueryRow(ctx, `SELECT rev FROM collab.split_policy WHERE template_id = $1::uuid`, templateID).Scan(&curRev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	if err != nil {
		curRev = 0
	}
	if expectedRev >= 0 && expectedRev != curRev {
		curCfg := DefaultSplitPolicy()
		if curRev > 0 {
			var curRaw []byte
			if rerr := s.db.QueryRow(ctx, `SELECT config FROM collab.split_policy WHERE template_id = $1::uuid`, templateID).Scan(&curRaw); rerr == nil {
				if parsed, perr := decodeSplitPolicy(curRaw); perr == nil {
					curCfg = parsed
				}
			}
		}
		return curRev, curCfg, ErrRevConflict("split policy rev changed")
	}
	var tenantID string
	if terr := s.db.QueryRow(ctx, `SELECT tenant_id FROM collab.template WHERE id = $1::uuid`, templateID).Scan(&tenantID); terr != nil {
		return 0, SplitPolicyConfig{}, ErrNotFound()
	}
	rev := curRev + 1
	updatedBy := nullableScopeUUID(actor)
	if updatedBy == nil {
		updatedBy = "00000000-0000-0000-0000-000000000000"
	}
	if _, xerr := s.db.Exec(ctx, `INSERT INTO collab.split_policy (template_id, tenant_id, rev, config, updated_by, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::jsonb, $5::uuid, $6::timestamptz)
		ON CONFLICT (template_id) DO UPDATE SET rev = EXCLUDED.rev, config = EXCLUDED.config,
			updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
		WHERE collab.split_policy.rev = $7`,
		templateID, tenantID, rev, raw, updatedBy, now.UTC(), curRev); xerr != nil {
		return 0, SplitPolicyConfig{}, ErrInternal()
	}
	return rev, cloneSplitPolicy(cfg), nil
}

func splitScopeKey(scope Scope) string {
	switch scope.Kind {
	case ScopeKindProject:
		return scope.ProjectID
	case ScopeKindWorkspace:
		return scope.WorkspaceID
	default:
		return scope.TenantID
	}
}

func splitNullableUUID(v string) any {
	if !ValidUUID(v) {
		return nil
	}
	return v
}

func (s *PGSplitStore) CreateBatch(ctx context.Context, b SplitBatch) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	snapshot, _ := json.Marshal(b.Snapshot)
	steps, _ := json.Marshal(append([]SplitStep{}, b.Steps...))
	var result any
	if b.Result != nil {
		raw, _ := json.Marshal(b.Result)
		result = raw
	}
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_batch (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, source_kind, source_id, source_rev,
		baseline_id, template_rev, snapshot_hash, snapshot, steps, include_children, existing_primary_id,
		status, rev, tree_hash, actor_kind, actor_id, confirmed_by, confirmed_at, result, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9,
			$10::uuid, $11, $12, $13::jsonb, $14::jsonb, $15, $16::uuid,
			$17, $18, $19, $20, $21::uuid, $22::uuid, $23::timestamptz, $24::jsonb, $25::timestamptz, $26::timestamptz)`,
		b.ID, b.TenantID, string(b.Scope.Kind), splitNullableUUID(b.Scope.WorkspaceID), splitNullableUUID(b.Scope.ProjectID),
		splitScopeKey(b.Scope), b.Source.Kind, b.Source.ID, b.Source.Rev,
		splitNullableUUID(b.BaselineID), b.TemplateRev, b.SnapshotHash, snapshot, steps, b.IncludeChildren, splitNullableUUID(b.ExistingPrimaryID),
		b.Status, b.Rev, b.TreeHash, b.ActorKind, b.ActorID, splitNullableUUID(b.ConfirmedBy), b.ConfirmedAt, result, b.CreatedAt.UTC(), b.UpdatedAt.UTC())
	if err != nil {
		return ErrInternal()
	}
	for i, n := range b.Nodes {
		if xerr := s.upsertNode(ctx, b.ID, b.TenantID, i, n, b.CreatedAt); xerr != nil {
			return xerr
		}
	}
	for _, a := range b.Attempts {
		if xerr := s.AddAttempt(ctx, a); xerr != nil {
			return xerr
		}
	}
	return nil
}

func (s *PGSplitStore) upsertNode(ctx context.Context, batchID, tenantID string, ordinal int, n SplitNode, now time.Time) *Error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	fields, _ := json.Marshal(n.Fields)
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_node
		(batch_id, tenant_id, local_id, parent_local_id, ordinal, kind, fields, reason, origin, attempt_id, edited, target_id, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11, $12::uuid, $13::timestamptz, $14::timestamptz)
		ON CONFLICT (batch_id, local_id) DO UPDATE SET parent_local_id = EXCLUDED.parent_local_id, ordinal = EXCLUDED.ordinal,
			kind = EXCLUDED.kind, fields = EXCLUDED.fields, reason = EXCLUDED.reason, origin = EXCLUDED.origin,
			attempt_id = EXCLUDED.attempt_id, edited = EXCLUDED.edited, target_id = EXCLUDED.target_id, updated_at = EXCLUDED.updated_at`,
		batchID, tenantID, n.LocalID, n.ParentLocalID, ordinal, n.Kind, fields, n.Reason, n.Origin, n.AttemptID, n.Edited,
		splitNullableUUIDPtr(n.TargetID), now.UTC(), now.UTC())
	if err != nil {
		return ErrInternal()
	}
	return nil
}

func splitNullableUUIDPtr(v *string) any {
	if v == nil || !ValidUUID(*v) {
		return nil
	}
	return *v
}

func (s *PGSplitStore) GetBatch(ctx context.Context, tenantID, id string) (SplitBatch, *Error) {
	if s == nil || s.db == nil || !ValidUUID(id) || !ValidUUID(tenantID) {
		return SplitBatch{}, ErrNotFound()
	}
	var b SplitBatch
	var scopeKind string
	var workspaceID, projectID, baselineID, existingPrimary, confirmedBy *string
	var snapshot, steps, result []byte
	var confirmedAt *time.Time
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, scope_kind, workspace_id, project_id, source_kind, source_id, source_rev,
		baseline_id, template_rev, snapshot_hash, snapshot, steps, include_children, existing_primary_id,
		status, rev, tree_hash, actor_kind, actor_id, confirmed_by, confirmed_at, result, created_at, updated_at
		FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, id).Scan(
		&b.ID, &b.TenantID, &scopeKind, &workspaceID, &projectID, &b.Source.Kind, &b.Source.ID, &b.Source.Rev,
		&baselineID, &b.TemplateRev, &b.SnapshotHash, &snapshot, &steps, &b.IncludeChildren, &existingPrimary,
		&b.Status, &b.Rev, &b.TreeHash, &b.ActorKind, &b.ActorID, &confirmedBy, &confirmedAt, &result, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitBatch{}, ErrNotFound()
	}
	if err != nil {
		return SplitBatch{}, ErrInternal()
	}
	b.Scope = Scope{Kind: ScopeKind(scopeKind), TenantID: tenantID}
	if workspaceID != nil {
		b.Scope.WorkspaceID = *workspaceID
	}
	if projectID != nil {
		b.Scope.ProjectID = *projectID
	}
	if baselineID != nil {
		b.BaselineID = *baselineID
	}
	if existingPrimary != nil {
		b.ExistingPrimaryID = *existingPrimary
	}
	if confirmedBy != nil {
		b.ConfirmedBy = *confirmedBy
	}
	b.ConfirmedAt = confirmedAt
	if len(snapshot) > 0 {
		_ = json.Unmarshal(snapshot, &b.Snapshot)
	}
	b.Steps = []SplitStep{}
	if len(steps) > 0 {
		_ = json.Unmarshal(steps, &b.Steps)
	}
	b.Result = nil
	if len(result) > 0 {
		b.Result = []SplitResultItem{}
		_ = json.Unmarshal(result, &b.Result)
	}
	nodes, nerr := s.loadNodes(ctx, id)
	if nerr != nil {
		return SplitBatch{}, nerr
	}
	b.Nodes = nodes
	attempts, aerr := s.loadAttempts(ctx, id)
	if aerr != nil {
		return SplitBatch{}, aerr
	}
	b.Attempts = attempts
	return b, nil
}

func (s *PGSplitStore) loadNodes(ctx context.Context, batchID string) ([]SplitNode, *Error) {
	rows, err := s.db.Query(ctx, `SELECT local_id, parent_local_id, kind, fields, reason, origin, attempt_id, edited, target_id
		FROM collab.split_node WHERE batch_id = $1::uuid ORDER BY ordinal, local_id`, batchID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SplitNode{}
	for rows.Next() {
		var n SplitNode
		var fields []byte
		var targetID *string
		if serr := rows.Scan(&n.LocalID, &n.ParentLocalID, &n.Kind, &fields, &n.Reason, &n.Origin, &n.AttemptID, &n.Edited, &targetID); serr != nil {
			return nil, ErrInternal()
		}
		if len(fields) > 0 {
			_ = json.Unmarshal(fields, &n.Fields)
		}
		n.TargetID = targetID
		out = append(out, n)
	}
	if rows.Err() != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitStore) loadAttempts(ctx context.Context, batchID string) ([]SplitAttempt, *Error) {
	rows, err := s.db.Query(ctx, `SELECT batch_id, tenant_id, step, attempt, agent_id, task_id, run_id, input_hash, output_hash,
		status, deadline, error_code, created_at, updated_at FROM collab.split_attempt
		WHERE batch_id = $1::uuid ORDER BY created_at, attempt`, batchID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SplitAttempt{}
	for rows.Next() {
		var a SplitAttempt
		var agentID string
		var taskID, runID *string
		var deadline *time.Time
		if serr := rows.Scan(&a.BatchID, &a.TenantID, &a.Step, &a.Attempt, &agentID, &taskID, &runID, &a.InputHash, &a.OutputHash,
			&a.Status, &deadline, &a.ErrorCode, &a.CreatedAt, &a.UpdatedAt); serr != nil {
			return nil, ErrInternal()
		}
		a.AgentID = agentID
		if taskID != nil {
			a.TaskID = *taskID
		}
		if runID != nil {
			a.RunID = *runID
		}
		a.Deadline = deadline
		out = append(out, a)
	}
	if rows.Err() != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitStore) SaveBatch(ctx context.Context, b SplitBatch, expectedRev int64) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	snapshot, _ := json.Marshal(b.Snapshot)
	steps, _ := json.Marshal(append([]SplitStep{}, b.Steps...))
	var result any
	if b.Result != nil {
		raw, _ := json.Marshal(b.Result)
		result = raw
	}
	tag, err := s.db.Exec(ctx, `UPDATE collab.split_batch SET
		status = $3, rev = $4, tree_hash = $5, include_children = $6, existing_primary_id = $7::uuid,
		steps = $8::jsonb, snapshot = $9::jsonb, snapshot_hash = $10, baseline_id = $11::uuid,
		confirmed_by = $12::uuid, confirmed_at = $13::timestamptz, result = $14::jsonb, updated_at = $15::timestamptz
		WHERE tenant_id = $1::uuid AND id = $2::uuid AND rev = $16`,
		b.TenantID, b.ID, b.Status, b.Rev, b.TreeHash, b.IncludeChildren, splitNullableUUID(b.ExistingPrimaryID),
		steps, snapshot, b.SnapshotHash, splitNullableUUID(b.BaselineID), splitNullableUUID(b.ConfirmedBy), b.ConfirmedAt,
		result, b.UpdatedAt.UTC(), expectedRev)
	if err != nil {
		return ErrInternal()
	}
	if tag.RowsAffected() == 0 {
		if _, gerr := s.GetBatch(ctx, b.TenantID, b.ID); gerr != nil {
			return gerr
		}
		return ErrRevConflict("batch rev changed")
	}
	// Replace node rows with the authoritative candidate list.
	if _, derr := s.db.Exec(ctx, `DELETE FROM collab.split_node WHERE batch_id = $1::uuid`, b.ID); derr != nil {
		return ErrInternal()
	}
	for i, n := range b.Nodes {
		if xerr := s.upsertNode(ctx, b.ID, b.TenantID, i, n, b.UpdatedAt); xerr != nil {
			return xerr
		}
	}
	return nil
}

func (s *PGSplitStore) AddAttempt(ctx context.Context, a SplitAttempt) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = a.CreatedAt
	}
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_attempt
		(batch_id, tenant_id, step, attempt, agent_id, task_id, run_id, input_hash, output_hash, status, deadline, error_code, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid, $6::uuid, $7::uuid, $8, $9, $10, $11::timestamptz, $12, $13::timestamptz, $14::timestamptz)`,
		a.BatchID, a.TenantID, a.Step, a.Attempt, a.AgentID, splitNullableUUID(a.TaskID), splitNullableUUID(a.RunID),
		a.InputHash, a.OutputHash, a.Status, a.Deadline, a.ErrorCode, a.CreatedAt.UTC(), a.UpdatedAt.UTC())
	if err != nil {
		return ErrInternal()
	}
	return nil
}

func (s *PGSplitStore) UpdateAttempt(ctx context.Context, a SplitAttempt) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	tag, err := s.db.Exec(ctx, `UPDATE collab.split_attempt SET
		task_id = $4::uuid, run_id = $5::uuid, output_hash = $6, status = $7, deadline = $8::timestamptz,
		error_code = $9, updated_at = $10::timestamptz
		WHERE batch_id = $1::uuid AND tenant_id = $2::uuid AND step = $3 AND attempt = $11`,
		a.BatchID, a.TenantID, a.Step, splitNullableUUID(a.TaskID), splitNullableUUID(a.RunID), a.OutputHash,
		a.Status, a.Deadline, a.ErrorCode, a.UpdatedAt.UTC(), a.Attempt)
	if err != nil {
		return ErrInternal()
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound()
	}
	return nil
}

func (s *PGSplitStore) AddOrigin(ctx context.Context, o SplitOrigin) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_origin
		(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, parent_kind, parent_id, baseline_id, kind, fingerprint, target_id, batch_id, local_id, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13::uuid, $14, $15::timestamptz)`,
		o.ID, o.TenantID, string(o.Scope.Kind), splitNullableUUID(o.Scope.WorkspaceID), splitNullableUUID(o.Scope.ProjectID),
		splitScopeKey(o.Scope), o.ParentKind, o.ParentID, splitNullableUUID(o.BaselineID), o.Kind, o.Fingerprint,
		o.TargetID, o.BatchID, o.LocalID, o.CreatedAt.UTC())
	if err != nil {
		return ErrRevConflict("origin already exists")
	}
	return nil
}

func splitOriginColumns() string {
	return `id, tenant_id, scope_kind, workspace_id, project_id, parent_kind, parent_id, baseline_id, kind, fingerprint, target_id, batch_id, local_id, created_at`
}

func scanSplitOrigin(row pgx.Row) (SplitOrigin, error) {
	var o SplitOrigin
	var scopeKind string
	var workspaceID, projectID, baselineID *string
	if err := row.Scan(&o.ID, &o.TenantID, &scopeKind, &workspaceID, &projectID, &o.ParentKind, &o.ParentID, &baselineID,
		&o.Kind, &o.Fingerprint, &o.TargetID, &o.BatchID, &o.LocalID, &o.CreatedAt); err != nil {
		return SplitOrigin{}, err
	}
	o.Scope = Scope{Kind: ScopeKind(scopeKind), TenantID: o.TenantID}
	if workspaceID != nil {
		o.Scope.WorkspaceID = *workspaceID
	}
	if projectID != nil {
		o.Scope.ProjectID = *projectID
	}
	if baselineID != nil {
		o.BaselineID = *baselineID
	}
	return o, nil
}

func (s *PGSplitStore) FindOrigin(ctx context.Context, tenantID, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOrigin, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitOrigin{}, false, ErrInternal()
	}
	o, err := scanSplitOrigin(s.db.QueryRow(ctx, `SELECT `+splitOriginColumns()+` FROM collab.split_origin
		WHERE tenant_id = $1::uuid AND parent_kind = $2 AND parent_id = $3::uuid
		AND baseline_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid AND kind = $5 AND fingerprint = $6`,
		tenantID, parentKind, parentID, baselineID, kind, fingerprint))
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitOrigin{}, false, nil
	}
	if err != nil {
		return SplitOrigin{}, false, ErrInternal()
	}
	return o, true, nil
}

func (s *PGSplitStore) ListOriginsByBatch(ctx context.Context, tenantID, batchID string) ([]SplitOrigin, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	rows, err := s.db.Query(ctx, `SELECT `+splitOriginColumns()+` FROM collab.split_origin
		WHERE tenant_id = $1::uuid AND batch_id = $2::uuid ORDER BY local_id`, tenantID, batchID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SplitOrigin{}
	for rows.Next() {
		o, serr := scanSplitOrigin(rows)
		if serr != nil {
			return nil, ErrInternal()
		}
		out = append(out, o)
	}
	if rows.Err() != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitStore) GetReceipt(ctx context.Context, tenantID, actorID, operation, key string) (SplitReceipt, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitReceipt{}, false, ErrInternal()
	}
	var rc SplitReceipt
	var batchID *string
	var response []byte
	err := s.db.QueryRow(ctx, `SELECT tenant_id, actor, operation, key, request_hash, batch_id, status_code, response, created_at
		FROM collab.split_receipt WHERE tenant_id = $1::uuid AND actor = $2 AND operation = $3 AND key = $4`,
		tenantID, actorID, operation, key).Scan(&rc.TenantID, &rc.ActorID, &rc.Operation, &rc.Key, &rc.RequestHash, &batchID, &rc.StatusCode, &response, &rc.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitReceipt{}, false, nil
	}
	if err != nil {
		return SplitReceipt{}, false, ErrInternal()
	}
	if batchID != nil {
		rc.BatchID = *batchID
	}
	rc.Response = response
	return rc, true, nil
}

func (s *PGSplitStore) PutReceipt(ctx context.Context, r SplitReceipt) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_receipt
		(tenant_id, actor, operation, key, request_hash, batch_id, status_code, response, created_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::uuid, $7, $8::jsonb, $9::timestamptz)
		ON CONFLICT (tenant_id, actor, operation, key) DO NOTHING`,
		r.TenantID, r.ActorID, r.Operation, r.Key, r.RequestHash, splitNullableUUID(r.BatchID), r.StatusCode, r.Response, r.CreatedAt.UTC())
	if err != nil {
		return ErrInternal()
	}
	return nil
}

func (s *PGSplitStore) GetProgress(ctx context.Context, tenantID, kind, id, baselineID string) (SplitProgressRecord, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitProgressRecord{}, false, ErrInternal()
	}
	var p SplitProgressRecord
	var sourceEvent *string
	err := s.db.QueryRow(ctx, `SELECT tenant_id, kind, id, baseline_id, value, source_event, policy_rev, updated_at
		FROM collab.split_progress WHERE tenant_id = $1::uuid AND kind = $2 AND id = $3::uuid AND baseline_id = COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)`,
		tenantID, kind, id, baselineID).Scan(&p.TenantID, &p.Kind, &p.ID, &p.BaselineID, &p.Value, &sourceEvent, &p.PolicyRev, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitProgressRecord{}, false, nil
	}
	if err != nil {
		return SplitProgressRecord{}, false, ErrInternal()
	}
	if sourceEvent != nil {
		p.SourceEvent = *sourceEvent
	}
	return p, true, nil
}

func (s *PGSplitStore) ListProgress(ctx context.Context, tenantID, kind, id string) ([]SplitProgressRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	rows, err := s.db.Query(ctx, `SELECT tenant_id, kind, id, baseline_id, value, source_event, policy_rev, updated_at
		FROM collab.split_progress WHERE tenant_id = $1::uuid AND kind = $2 AND id = $3::uuid ORDER BY updated_at, baseline_id`,
		tenantID, kind, id)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SplitProgressRecord{}
	for rows.Next() {
		var p SplitProgressRecord
		var sourceEvent *string
		if serr := rows.Scan(&p.TenantID, &p.Kind, &p.ID, &p.BaselineID, &p.Value, &sourceEvent, &p.PolicyRev, &p.UpdatedAt); serr != nil {
			return nil, ErrInternal()
		}
		if sourceEvent != nil {
			p.SourceEvent = *sourceEvent
		}
		out = append(out, p)
	}
	if rows.Err() != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitStore) PutProgress(ctx context.Context, p SplitProgressRecord) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(ctx, `INSERT INTO collab.split_progress
		(tenant_id, kind, id, baseline_id, value, source_event, policy_rev, updated_at)
		VALUES ($1::uuid, $2, $3::uuid, COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid), $5, $6::uuid, $7, $8::timestamptz)
		ON CONFLICT (tenant_id, kind, id, baseline_id) DO UPDATE SET value = EXCLUDED.value, source_event = EXCLUDED.source_event,
			policy_rev = EXCLUDED.policy_rev, updated_at = EXCLUDED.updated_at`,
		p.TenantID, p.Kind, p.ID, p.BaselineID, p.Value, splitNullableUUID(p.SourceEvent), p.PolicyRev, p.UpdatedAt.UTC())
	if err != nil {
		return ErrInternal()
	}
	return nil
}

func splitSyncEventColumns() string {
	return `id, tenant_id, event_key, causal_id, target_kind, target_id, baseline_id, from_value, to_value, rule, actor_id, created_at, status, error_code`
}

func scanSplitSyncEvent(row pgx.Row) (SplitSyncEvent, error) {
	var ev SplitSyncEvent
	var baselineID *string
	if err := row.Scan(&ev.ID, &ev.TenantID, &ev.EventKey, &ev.CausalID, &ev.TargetKind, &ev.TargetID, &baselineID,
		&ev.FromValue, &ev.ToValue, &ev.Rule, &ev.ActorID, &ev.CreatedAt, &ev.Status, &ev.ErrorCode); err != nil {
		return SplitSyncEvent{}, err
	}
	if baselineID != nil {
		ev.BaselineID = *baselineID
	}
	return ev, nil
}

func (s *PGSplitStore) RecordSyncEvent(ctx context.Context, ev SplitSyncEvent) (bool, *Error) {
	if s == nil || s.db == nil {
		return false, ErrInternal()
	}
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	if ev.Status == "" {
		ev.Status = "queued"
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO collab.split_sync_event
		(id, tenant_id, event_key, causal_id, target_kind, target_id, baseline_id, from_value, to_value, rule, actor_id, created_at, status, error_code)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6::uuid, $7::uuid, $8, $9, $10, $11, $12::timestamptz, $13, $14)
		ON CONFLICT (tenant_id, event_key, target_kind, target_id) DO NOTHING`,
		ev.ID, ev.TenantID, ev.EventKey, ev.CausalID, ev.TargetKind, ev.TargetID, splitNullableUUID(ev.BaselineID),
		ev.FromValue, ev.ToValue, ev.Rule, ev.ActorID, ev.CreatedAt.UTC(), ev.Status, ev.ErrorCode)
	if err != nil {
		return false, ErrInternal()
	}
	return tag.RowsAffected() > 0, nil
}

func (s *PGSplitStore) ListSyncEvents(ctx context.Context, tenantID string, limit int) ([]SplitSyncEvent, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT `+splitSyncEventColumns()+` FROM collab.split_sync_event
		WHERE tenant_id = $1::uuid ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SplitSyncEvent{}
	for rows.Next() {
		ev, serr := scanSplitSyncEvent(rows)
		if serr != nil {
			return nil, ErrInternal()
		}
		out = append(out, ev)
	}
	if rows.Err() != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitStore) GetSyncEvent(ctx context.Context, tenantID, id string) (SplitSyncEvent, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitSyncEvent{}, false, ErrInternal()
	}
	ev, err := scanSplitSyncEvent(s.db.QueryRow(ctx, `SELECT `+splitSyncEventColumns()+` FROM collab.split_sync_event
		WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitSyncEvent{}, false, nil
	}
	if err != nil {
		return SplitSyncEvent{}, false, ErrInternal()
	}
	return ev, true, nil
}

func (s *PGSplitStore) UpdateSyncEvent(ctx context.Context, ev SplitSyncEvent) *Error {
	if s == nil || s.db == nil {
		return ErrInternal()
	}
	tag, err := s.db.Exec(ctx, `UPDATE collab.split_sync_event SET status = $3, error_code = $4, updated_at = now()
		WHERE tenant_id = $1::uuid AND id = $2::uuid`, ev.TenantID, ev.ID, ev.Status, ev.ErrorCode)
	if err != nil {
		return ErrInternal()
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound()
	}
	return nil
}
