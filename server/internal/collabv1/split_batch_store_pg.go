package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// PGSplitBatchStore persists split batches, candidate nodes, attempts,
// receipts, origins and confirmation events in the isolated collab schema.
// Every batch write runs inside one transaction; node rows are updated before
// the batch row flips to committed so the split_node_guard trigger observes an
// editable batch while target ids are written.
type PGSplitBatchStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGSplitBatchStore(db PGExecutor) *PGSplitBatchStore {
	return NewPGSplitBatchStoreWithTx(db, nil)
}

func NewPGSplitBatchStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGSplitBatchStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGSplitBatchStore{db: db, tx: bindTxStarter(tx)}
}

const splitBatchSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at, actor::text,
	source_kind, source_id::text, source_rev, baseline_id::text, template_rev, snapshot_hash,
	steps, status, tree_hash, include_children, COALESCE(confirmed_by::text, ''), confirmed_at, COALESCE(result, 'null'::jsonb),
	executor, generation`

func scanSplitBatchRow(row interface{ Scan(dest ...any) error }) (SplitBatchRecord, *Error) {
	var (
		rec                   SplitBatchRecord
		scopeKind             string
		scopeKey              string
		stepsJSON, resultJSON []byte
		confirmedAt           pgtype.Timestamptz
	)
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &scopeKind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt, &rec.Actor,
		&rec.Source.Kind, &rec.Source.ID, &rec.Source.Rev, &rec.BaselineID, &rec.TemplateRev, &rec.SnapshotHash,
		&stepsJSON, &rec.Status, &rec.TreeHash, &rec.IncludeChildren, &rec.ConfirmedBy, &confirmedAt, &resultJSON,
		&rec.Executor, &rec.Generation,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitBatchRecord{}, ErrNotFound()
		}
		return SplitBatchRecord{}, ErrInternal()
	}
	rec.Scope.Kind = ScopeKind(scopeKind)
	rec.ConfirmedAt = timePtrFromPG(confirmedAt)
	rec.Executor = splitExecutorOrDefault(rec.Executor)
	if len(stepsJSON) > 0 && string(stepsJSON) != "null" {
		if uerr := json.Unmarshal(stepsJSON, &rec.Steps); uerr != nil {
			return SplitBatchRecord{}, ErrInternal()
		}
	}
	if rec.Steps == nil {
		rec.Steps = []SplitStep{}
	}
	if text := strings.TrimSpace(string(resultJSON)); text != "" && text != "null" {
		if uerr := json.Unmarshal(resultJSON, &rec.Result); uerr != nil {
			return SplitBatchRecord{}, ErrInternal()
		}
	}
	if rec.Status != SplitBatchStatusCommitted {
		rec.Result = nil
	} else if rec.Result == nil {
		rec.Result = []SplitResultItem{}
	}
	return rec, nil
}

func (s *PGSplitBatchStore) loadBatch(ctx context.Context, q PGExecutor, tenantID, batchID string, forUpdate bool) (SplitBatchRecord, *Error) {
	if s == nil || q == nil || !ValidUUID(tenantID) || !ValidUUID(batchID) {
		return SplitBatchRecord{}, ErrNotFound()
	}
	query := `SELECT ` + splitBatchSelectColumns + ` FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	rec, err := scanSplitBatchRow(q.QueryRow(ctx, query, tenantID, batchID))
	if err != nil {
		return SplitBatchRecord{}, err
	}
	nodes, nerr := loadSplitNodesPG(ctx, q, rec.Scope, rec.ID)
	if nerr != nil {
		return SplitBatchRecord{}, nerr
	}
	rec.Nodes = nodes
	attempts, aerr := loadSplitAttemptsPG(ctx, q, rec.Scope, rec.ID)
	if aerr != nil {
		return SplitBatchRecord{}, aerr
	}
	rec.Attempts = attempts
	if rec.Status == SplitBatchStatusCommitted {
		rec.Violations = []SplitViolation{}
	} else {
		rec.Violations = ComputeSplitTreeViolations(rec.Source.Kind, nil, rec.Steps, splitNodesFromRecords(rec.Nodes))
	}
	return rec, nil
}

func loadSplitNodesPG(ctx context.Context, q PGExecutor, scope Scope, batchID string) ([]SplitNodeRecord, *Error) {
	rows, err := q.Query(ctx, `SELECT local_id, parent_local_id, kind, fields, reason, origin,
		COALESCE(attempt_id::text, ''), edited, original_fields, diff, COALESCE(target_id::text, '')
		FROM collab.split_node
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid AND batch_id = $4::uuid
		ORDER BY local_id ASC`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), batchID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitNodeRecord, 0)
	for rows.Next() {
		var (
			rec                            SplitNodeRecord
			parent                         pgtype.Text
			fieldsJSON, origJSON, diffJSON []byte
		)
		if serr := rows.Scan(
			&rec.LocalID, &parent, &rec.Kind, &fieldsJSON, &rec.Reason, &rec.Origin,
			&rec.AttemptID, &rec.Edited, &origJSON, &diffJSON, &rec.TargetID,
		); serr != nil {
			return nil, ErrInternal()
		}
		if parent.Valid {
			p := parent.String
			rec.ParentLocalID = &p
		}
		if len(fieldsJSON) > 0 && string(fieldsJSON) != "null" {
			if uerr := json.Unmarshal(fieldsJSON, &rec.Fields); uerr != nil {
				return nil, ErrInternal()
			}
		}
		if len(origJSON) > 0 && string(origJSON) != "null" {
			if uerr := json.Unmarshal(origJSON, &rec.OriginalFields); uerr != nil {
				return nil, ErrInternal()
			}
		}
		if len(diffJSON) > 0 && string(diffJSON) != "null" {
			if uerr := json.Unmarshal(diffJSON, &rec.Diff); uerr != nil {
				return nil, ErrInternal()
			}
		}
		if rec.Diff == nil {
			rec.Diff = map[string]any{}
		}
		if rec.Origin == "" {
			rec.Origin = SplitNodeOriginManual
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	// Return nodes in deterministic topological order so the contract matches
	// creation order regardless of insertion history.
	byID := make(map[string]SplitNodeRecord, len(out))
	for _, rec := range out {
		byID[rec.LocalID] = rec
	}
	ordered := orderSplitNodes(splitNodesFromRecords(out))
	result := make([]SplitNodeRecord, 0, len(ordered))
	for _, node := range ordered {
		result = append(result, byID[node.LocalID])
	}
	return result, nil
}

func loadSplitAttemptsPG(ctx context.Context, q PGExecutor, scope Scope, batchID string) ([]SplitAttemptRecord, *Error) {
	rows, err := q.Query(ctx, `SELECT id::text, step, attempt, rev, agent_id::text, COALESCE(task_id::text, ''),
		COALESCE(run_id::text, ''), input_hash, output_hash, status, deadline, error_code,
		executor, COALESCE(profile_id, ''), generation, model, template_digest, policy_rev, COALESCE(call_id::text, '')
		FROM collab.split_attempt
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid AND batch_id = $4::uuid
		ORDER BY step ASC, attempt ASC, id ASC`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), batchID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitAttemptRecord, 0)
	for rows.Next() {
		var rec SplitAttemptRecord
		if serr := rows.Scan(
			&rec.ID, &rec.Step, &rec.Attempt, &rec.Rev, &rec.AgentID, &rec.TaskID,
			&rec.RunID, &rec.InputHash, &rec.OutputHash, &rec.Status, &rec.Deadline, &rec.ErrorCode,
			&rec.Executor, &rec.ProfileID, &rec.Generation, &rec.Model, &rec.TemplateDigest, &rec.PolicyRev, &rec.CallID,
		); serr != nil {
			return nil, ErrInternal()
		}
		rec.Executor = splitExecutorOrDefault(rec.Executor)
		rec.Rev = splitAttemptRev(rec.Rev)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSplitBatchStore) GetBatch(ctx context.Context, tenantID, batchID string) (SplitBatchRecord, *Error) {
	if s == nil || s.db == nil {
		return SplitBatchRecord{}, ErrInternal()
	}
	return s.loadBatch(ctx, s.db, tenantID, batchID, false)
}

// ListOrigins returns committed split_origin rows matching the reverse-lookup
// query in deterministic batch/local order.
func (s *PGSplitBatchStore) ListOrigins(ctx context.Context, query SplitOriginQuery) ([]SplitOriginRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if err := validateSplitOriginQuery(query); err != nil {
		return nil, err
	}
	where := []string{"o.tenant_id = $1::uuid", "o.scope_kind = $2::text", "o.scope_key = $3::uuid"}
	args := []any{query.Scope.TenantID, string(query.Scope.Kind), query.Scope.ScopeKey()}
	addUUID := func(column, value, field string) *Error {
		if value == "" {
			return nil
		}
		if !ValidUUID(value) {
			return ErrInvalidField(field, field+" must be a UUID")
		}
		args = append(args, value)
		where = append(where, column+" = $"+strconv.Itoa(len(args))+"::uuid")
		return nil
	}
	addText := func(column, value, field string) *Error {
		if value == "" {
			return nil
		}
		if len(value) > 64 {
			return ErrInvalidField(field, field+" is too long")
		}
		args = append(args, value)
		where = append(where, column+" = $"+strconv.Itoa(len(args))+"::text")
		return nil
	}
	for _, check := range []*Error{
		addText("o.parent_kind", query.ParentKind, "parent_kind"),
		addUUID("o.parent_id", query.ParentID, "parent_id"),
		addUUID("o.baseline_id", query.BaselineID, "baseline_id"),
		addText("o.kind", query.Kind, "kind"),
		addUUID("o.target_id", query.TargetID, "target_id"),
		addUUID("o.batch_id", query.BatchID, "batch_id"),
	} {
		if check != nil {
			return nil, check
		}
	}
	limit := splitOriginQueryLimit(query.Limit)
	args = append(args, limit)
	querySQL := `SELECT o.tenant_id::text, o.scope_kind, COALESCE(o.workspace_id::text, ''), COALESCE(o.project_id::text, ''),
		o.scope_key::text, o.parent_kind, o.parent_id::text, o.baseline_id::text, o.kind, o.fingerprint, o.target_id::text, o.batch_id::text, o.local_id, o.created_by::text
		FROM collab.split_origin o
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY o.batch_id ASC, o.local_id ASC
		LIMIT $` + strconv.Itoa(len(args))
	rows, err := s.db.Query(ctx, querySQL, args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitOriginRecord, 0)
	for rows.Next() {
		var (
			rec                 SplitOriginRecord
			scopeKind, scopeKey string
		)
		if serr := rows.Scan(
			&rec.Scope.TenantID, &scopeKind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID,
			&scopeKey, &rec.ParentKind, &rec.ParentID, &rec.BaselineID, &rec.Kind, &rec.Fingerprint,
			&rec.TargetID, &rec.BatchID, &rec.LocalID, &rec.CreatedBy,
		); serr != nil {
			return nil, ErrInternal()
		}
		rec.Scope.Kind = ScopeKind(scopeKind)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

const splitReceiptSelectColumns = `tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	actor::text, operation, key, request_hash, COALESCE(batch_id::text, ''), response, created_at`

func decodeSplitReceiptResponse(raw []byte) (int, []byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, nil, errors.New("empty receipt response")
	}
	var env struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return 0, nil, err
	}
	if env.StatusCode <= 0 {
		// Legacy raw batch payload stored without envelope.
		return 200, append([]byte{}, raw...), nil
	}
	body := []byte(env.Body)
	if strings.TrimSpace(string(body)) == "" || strings.TrimSpace(string(body)) == "null" {
		body = []byte("{}")
	}
	return env.StatusCode, body, nil
}

func scanSplitReceiptRow(row interface{ Scan(dest ...any) error }) (SplitReceiptRecord, bool, *Error) {
	var (
		rec       SplitReceiptRecord
		scopeKind string
		scopeKey  string
		raw       []byte
	)
	err := row.Scan(
		&rec.Scope.TenantID, &scopeKind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Actor, &rec.Operation, &rec.Key, &rec.RequestHash, &rec.BatchID, &raw, &rec.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitReceiptRecord{}, false, nil
		}
		return SplitReceiptRecord{}, false, ErrInternal()
	}
	rec.Scope.Kind = ScopeKind(scopeKind)
	status, body, derr := decodeSplitReceiptResponse(raw)
	if derr != nil {
		return SplitReceiptRecord{}, false, ErrInternal()
	}
	rec.StatusCode = status
	rec.Response = body
	return rec, true, nil
}

func (s *PGSplitBatchStore) GetReceipt(ctx context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitReceiptRecord{}, false, ErrInternal()
	}
	row := s.db.QueryRow(ctx, `SELECT `+splitReceiptSelectColumns+` FROM collab.split_receipt
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid
		  AND actor = $4::uuid AND operation = $5::text AND key = $6::text`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), actor, operation, key)
	return scanSplitReceiptRow(row)
}

func encodeSplitReceiptResponse(status int, body []byte) ([]byte, error) {
	if status <= 0 {
		status = 200
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || !json.Valid(body) || !strings.HasPrefix(trimmed, "{") {
		body = []byte("{}")
	}
	return json.Marshal(struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}{StatusCode: status, Body: json.RawMessage(body)})
}

func (s *PGSplitBatchStore) RunSplitTx(ctx context.Context, _ Scope, lockKeys []string, fn func(ctx context.Context, tx SplitTx) *Error) *Error {
	if s == nil || s.db == nil || s.tx == nil {
		return splitErrTxNotStarted()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return splitErrTxNotStarted()
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()
	txCtx := withContextTx(ctx, tx)
	keys := make([]string, 0, len(lockKeys))
	seen := map[string]bool{}
	for _, key := range lockKeys {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, lerr := tx.Exec(txCtx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); lerr != nil {
			return ErrInternal()
		}
	}
	splitTx := &pgSplitTx{tx: tx, db: s.db}
	if ferr := fn(txCtx, splitTx); ferr != nil {
		return ferr
	}
	if cerr := tx.Commit(txCtx); cerr != nil {
		return splitErrCommitUnknown()
	}
	committed = true
	return nil
}

type pgSplitTx struct {
	tx pgx.Tx
	db PGExecutor
}

func splitMapPGError(err error) *Error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			switch pgErr.ConstraintName {
			case "split_origin_parent_unique", "split_origin_batch_local_unique":
				return newError(409, "ALREADY_LINKED", "an identical object already exists", "nodes")
			case "split_receipt_actor_operation_key_unique":
				return ErrKeyReused()
			case "split_node_batch_local_unique":
				return ErrRevConflict("duplicate local_id")
			case "split_attempt_batch_step_attempt_unique":
				return ErrRevConflict("duplicate attempt")
			}
		}
	}
	return ErrInternal()
}

func (t *pgSplitTx) LockBatch(ctx context.Context, tenantID, batchID string) (SplitBatchRecord, *Error) {
	if t == nil || t.tx == nil || !ValidUUID(tenantID) || !ValidUUID(batchID) {
		return SplitBatchRecord{}, ErrNotFound()
	}
	return (&PGSplitBatchStore{}).loadBatch(ctx, t.tx, tenantID, batchID, true)
}

func (t *pgSplitTx) FindReceipt(ctx context.Context, scope Scope, actor, operation, key string) (SplitReceiptRecord, bool, *Error) {
	if t == nil || t.tx == nil {
		return SplitReceiptRecord{}, false, ErrInternal()
	}
	row := t.tx.QueryRow(ctx, `SELECT `+splitReceiptSelectColumns+` FROM collab.split_receipt
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid
		  AND actor = $4::uuid AND operation = $5::text AND key = $6::text`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), actor, operation, key)
	return scanSplitReceiptRow(row)
}

func (t *pgSplitTx) PutReceipt(ctx context.Context, rec SplitReceiptRecord) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	response, err := encodeSplitReceiptResponse(rec.StatusCode, rec.Response)
	if err != nil {
		return ErrInternal()
	}
	now := rec.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.split_receipt (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		actor, operation, key, request_hash, batch_id, response
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::text, $10::text, $11::text, $12::uuid, $13::jsonb
	)`,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		rec.Actor, now.UTC(),
		rec.Actor, rec.Operation, rec.Key, rec.RequestHash, nullableScopeUUID(rec.BatchID), response)
	if err != nil {
		return splitMapPGError(err)
	}
	return nil
}

func (t *pgSplitTx) CreateBatch(ctx context.Context, rec SplitBatchRecord) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	executor, generation, eerr := normalizeSplitBatchExecutor(rec.Executor, rec.Generation)
	if eerr != nil {
		return eerr
	}
	stepsJSON, err := json.Marshal(cloneSplitSteps(rec.Steps))
	if err != nil {
		return ErrInternal()
	}
	var resultArg any
	if rec.Result != nil {
		raw, merr := json.Marshal(rec.Result)
		if merr != nil {
			return ErrInternal()
		}
		resultArg = raw
	}
	createdAt := rec.CreatedAt
	updatedAt := rec.UpdatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if updatedAt.IsZero() {
		updatedAt = createdAt
	}
	actor := rec.Actor
	if actor == "" {
		actor = rec.CreatedBy
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.split_batch (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, actor,
		source_kind, source_id, source_rev, baseline_id, template_rev, snapshot_hash,
		steps, status, tree_hash, include_children, confirmed_by, confirmed_at, result,
		executor, generation
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, $7,
		$8::uuid, $9::uuid, $10::timestamptz, $11::timestamptz, $12::uuid,
		$13::text, $14::uuid, $15, $16::uuid, $17, $18::text,
		$19::jsonb, $20::text, $21::text, $22, $23::uuid, $24::timestamptz, $25::jsonb,
		$26::text, $27
	)`,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(), rec.Rev,
		rec.CreatedBy, rec.UpdatedBy, createdAt.UTC(), updatedAt.UTC(), actor,
		rec.Source.Kind, rec.Source.ID, rec.Source.Rev, rec.BaselineID, maxInt64(rec.TemplateRev, 1), rec.SnapshotHash,
		stepsJSON, rec.Status, rec.TreeHash, rec.IncludeChildren, nullableScopeUUID(rec.ConfirmedBy), nullableTimeArg(rec.ConfirmedAt), resultArg,
		executor, generation)
	if err != nil {
		return splitMapPGError(err)
	}
	if err := t.insertAttempts(ctx, rec); err != nil {
		return err
	}
	if err := t.insertNodes(ctx, rec); err != nil {
		return err
	}
	return nil
}

func splitAttemptBindingArgs(attempt SplitAttemptRecord) (*Error, string, any, int64, string, string, int64, any) {
	if err := normalizeSplitAttemptRecord(&attempt); err != nil {
		return err, "", nil, 0, "", "", 0, nil
	}
	executor := attempt.Executor
	var profileArg, callArg any
	if executor == SplitExecutorExternal {
		profileArg = attempt.ProfileID
		callArg = attempt.CallID
	}
	return nil, executor, profileArg, attempt.Generation, attempt.Model, attempt.TemplateDigest, attempt.PolicyRev, callArg
}

func (t *pgSplitTx) insertAttempts(ctx context.Context, rec SplitBatchRecord) *Error {
	for _, attempt := range rec.Attempts {
		deadline := attempt.Deadline
		if deadline.IsZero() {
			deadline = rec.UpdatedAt.Add(SplitLayerTimeout)
		}
		berr, executor, profileArg, generation, model, digest, policyRev, callArg := splitAttemptBindingArgs(attempt)
		if berr != nil {
			return berr
		}
		_, err := t.tx.Exec(ctx, `INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, batch_id,
			step, attempt, agent_id, task_id, run_id, input_hash, output_hash, status, deadline, error_code,
			executor, profile_id, generation, model, template_digest, policy_rev, call_id
		) VALUES (
			$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
			$7::uuid, $8::uuid, $9::timestamptz, $9::timestamptz, $10::uuid,
			$11::text, $12, $13::uuid, $14::uuid, $15::uuid, $16::text, $17::text, $18::text, $19::timestamptz, $20::text,
			$21::text, $22::text, $23, $24::text, $25::text, $26, $27::uuid
		)`,
			attempt.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
			rec.CreatedBy, rec.UpdatedBy, rec.CreatedAt.UTC(), rec.ID,
			attempt.Step, attempt.Attempt, attempt.AgentID, nullableScopeUUID(attempt.TaskID), nullableScopeUUID(attempt.RunID),
			attempt.InputHash, attempt.OutputHash, attempt.Status, deadline.UTC(), attempt.ErrorCode,
			executor, profileArg, generation, model, digest, policyRev, callArg)
		if err != nil {
			return splitMapPGError(err)
		}
	}
	return nil
}

func splitNodeArgsFromRecord(rec SplitBatchRecord, node SplitNodeRecord, now time.Time) ([]any, *Error) {
	fieldsJSON, err := json.Marshal(node.Fields)
	if err != nil {
		return nil, ErrInternal()
	}
	origJSON, err := json.Marshal(node.OriginalFields)
	if err != nil {
		return nil, ErrInternal()
	}
	diff := node.Diff
	if diff == nil {
		diff = map[string]any{}
	}
	diffJSON, err := json.Marshal(diff)
	if err != nil {
		return nil, ErrInternal()
	}
	origin := node.Origin
	if origin == "" {
		origin = SplitNodeOriginManual
	}
	var parent any
	if node.ParentLocalID != nil {
		parent = *node.ParentLocalID
	}
	return []any{
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		rec.UpdatedBy, now.UTC(), rec.ID, node.LocalID, parent, node.Kind, fieldsJSON, node.Reason, origin,
		nullableScopeUUID(node.AttemptID), node.Edited, origJSON, diffJSON, nullableScopeUUID(node.TargetID),
	}, nil
}

func (t *pgSplitTx) insertNodes(ctx context.Context, rec SplitBatchRecord) *Error {
	byID := make(map[string]SplitNodeRecord, len(rec.Nodes))
	for _, node := range rec.Nodes {
		byID[node.LocalID] = node
	}
	ordered := orderSplitNodes(splitNodesFromRecords(rec.Nodes))
	now := rec.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, node := range ordered {
		record := byID[node.LocalID]
		args, aerr := splitNodeArgsFromRecord(rec, record, now)
		if aerr != nil {
			return aerr
		}
		_, err := t.tx.Exec(ctx, `INSERT INTO collab.split_node (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			batch_id, local_id, parent_local_id, kind, fields, reason, origin,
			attempt_id, edited, original_fields, diff, target_id
		) VALUES (
			$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
			$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
			$8::uuid, $9::text, $10::text, $11::text, $12::jsonb, $13::text, $14::text,
			$15::uuid, $16, $17::jsonb, $18::jsonb, $19::uuid
		)`, args...)
		if err != nil {
			return splitMapPGError(err)
		}
	}
	return nil
}

func (t *pgSplitTx) UpdateBatch(ctx context.Context, rec SplitBatchRecord) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	var curRev, curGeneration int64
	var curStatus, curExecutor string
	err := t.tx.QueryRow(ctx, `SELECT rev, status, executor, generation FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`,
		rec.Scope.TenantID, rec.ID).Scan(&curRev, &curStatus, &curExecutor, &curGeneration)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound()
		}
		return ErrInternal()
	}
	if curStatus == SplitBatchStatusCommitted {
		return ErrRevConflict("committed batch is frozen")
	}
	if rec.Rev != curRev+1 {
		return ErrRevConflict("")
	}
	executor, generation, eerr := normalizeSplitBatchExecutor(rec.Executor, rec.Generation)
	if eerr != nil {
		return eerr
	}
	if curExecutor == "" {
		curExecutor = SplitExecutorLocal
	}
	if executor != curExecutor {
		return ErrRevConflict("batch executor is immutable")
	}
	if generation < curGeneration {
		return ErrRevConflict("batch generation must not decrease")
	}
	updatedAt := rec.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	// Attempts are upserted by (batch, step, attempt).
	for _, attempt := range rec.Attempts {
		deadline := attempt.Deadline
		if deadline.IsZero() {
			deadline = updatedAt.Add(SplitLayerTimeout)
		}
		berr, executor, profileArg, generation, model, digest, policyRev, callArg := splitAttemptBindingArgs(attempt)
		if berr != nil {
			return berr
		}
		_, aerr := t.tx.Exec(ctx, `INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, batch_id,
			step, attempt, agent_id, task_id, run_id, input_hash, output_hash, status, deadline, error_code,
			executor, profile_id, generation, model, template_digest, policy_rev, call_id
		) VALUES (
			$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
			$7::uuid, $8::uuid, $9::timestamptz, $9::timestamptz, $10::uuid,
			$11::text, $12, $13::uuid, $14::uuid, $15::uuid, $16::text, $17::text, $18::text, $19::timestamptz, $20::text,
			$21::text, $22::text, $23, $24::text, $25::text, $26, $27::uuid
		)
		ON CONFLICT (tenant_id, scope_kind, scope_key, batch_id, step, attempt) DO UPDATE SET
			agent_id = EXCLUDED.agent_id, task_id = EXCLUDED.task_id, run_id = EXCLUDED.run_id,
			input_hash = EXCLUDED.input_hash, output_hash = EXCLUDED.output_hash,
			status = EXCLUDED.status, deadline = EXCLUDED.deadline, error_code = EXCLUDED.error_code,
			executor = EXCLUDED.executor, profile_id = EXCLUDED.profile_id, generation = EXCLUDED.generation,
			model = EXCLUDED.model, template_digest = EXCLUDED.template_digest, policy_rev = EXCLUDED.policy_rev,
			call_id = EXCLUDED.call_id,
			updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at, rev = collab.split_attempt.rev + 1`,
			attempt.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
			rec.UpdatedBy, rec.UpdatedBy, updatedAt.UTC(), rec.ID,
			attempt.Step, attempt.Attempt, attempt.AgentID, nullableScopeUUID(attempt.TaskID), nullableScopeUUID(attempt.RunID),
			attempt.InputHash, attempt.OutputHash, attempt.Status, deadline.UTC(), attempt.ErrorCode,
			executor, profileArg, generation, model, digest, policyRev, callArg)
		if aerr != nil {
			return splitMapPGError(aerr)
		}
	}
	// Nodes are upserted parent-first; the full record set is read for the
	// removal pass and for parent/depth bookkeeping.
	existingRows, qerr := t.tx.Query(ctx, `SELECT local_id, parent_local_id FROM collab.split_node
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid AND batch_id = $4::uuid`,
		rec.Scope.TenantID, string(rec.Scope.Kind), rec.Scope.ScopeKey(), rec.ID)
	if qerr != nil {
		return ErrInternal()
	}
	existingParent := map[string]string{}
	for existingRows.Next() {
		var localID string
		var parent pgtype.Text
		if serr := existingRows.Scan(&localID, &parent); serr != nil {
			existingRows.Close()
			return ErrInternal()
		}
		if parent.Valid {
			existingParent[localID] = parent.String
		} else {
			existingParent[localID] = ""
		}
	}
	if rerr := existingRows.Err(); rerr != nil {
		existingRows.Close()
		return ErrInternal()
	}
	existingRows.Close()

	byID := make(map[string]SplitNodeRecord, len(rec.Nodes))
	for _, node := range rec.Nodes {
		byID[node.LocalID] = node
	}
	ordered := orderSplitNodes(splitNodesFromRecords(rec.Nodes))
	for _, node := range ordered {
		record := byID[node.LocalID]
		args, aerr := splitNodeArgsFromRecord(rec, record, updatedAt)
		if aerr != nil {
			return aerr
		}
		_, uerr := t.tx.Exec(ctx, `INSERT INTO collab.split_node (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			batch_id, local_id, parent_local_id, kind, fields, reason, origin,
			attempt_id, edited, original_fields, diff, target_id
		) VALUES (
			$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
			$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
			$8::uuid, $9::text, $10::text, $11::text, $12::jsonb, $13::text, $14::text,
			$15::uuid, $16, $17::jsonb, $18::jsonb, $19::uuid
		)
		ON CONFLICT (tenant_id, scope_kind, scope_key, batch_id, local_id) DO UPDATE SET
			parent_local_id = EXCLUDED.parent_local_id, kind = EXCLUDED.kind,
			fields = EXCLUDED.fields, reason = EXCLUDED.reason, origin = EXCLUDED.origin,
			attempt_id = EXCLUDED.attempt_id, edited = EXCLUDED.edited,
			original_fields = EXCLUDED.original_fields, diff = EXCLUDED.diff,
			target_id = EXCLUDED.target_id, updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at, rev = collab.split_node.rev + 1`, args...)
		if uerr != nil {
			return splitMapPGError(uerr)
		}
	}
	// Remove nodes no longer present, children first so the delete guard sees
	// no remaining references.
	removed := make([]string, 0)
	for localID := range existingParent {
		if _, ok := byID[localID]; !ok {
			removed = append(removed, localID)
		}
	}
	depthOf := func(localID string) int {
		depth := 0
		seen := map[string]bool{}
		cur := localID
		for cur != "" && !seen[cur] {
			seen[cur] = true
			depth++
			cur = existingParent[cur]
		}
		return depth
	}
	sort.Slice(removed, func(i, j int) bool {
		di, dj := depthOf(removed[i]), depthOf(removed[j])
		if di != dj {
			return di > dj
		}
		return removed[i] > removed[j]
	})
	for _, localID := range removed {
		tag, derr := t.tx.Exec(ctx, `DELETE FROM collab.split_node
			WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid AND batch_id = $4::uuid AND local_id = $5::text`,
			rec.Scope.TenantID, string(rec.Scope.Kind), rec.Scope.ScopeKey(), rec.ID, localID)
		if derr != nil {
			return splitMapPGError(derr)
		}
		if tag.RowsAffected() != 1 {
			return ErrInternal()
		}
	}
	executor, generation, eerr = normalizeSplitBatchExecutor(rec.Executor, rec.Generation)
	if eerr != nil {
		return eerr
	}
	stepsJSON, err := json.Marshal(cloneSplitSteps(rec.Steps))
	if err != nil {
		return ErrInternal()
	}
	var resultArg any
	if rec.Result != nil {
		raw, merr := json.Marshal(rec.Result)
		if merr != nil {
			return ErrInternal()
		}
		resultArg = raw
	}
	tag, err := t.tx.Exec(ctx, `UPDATE collab.split_batch SET
		rev = $3, updated_by = $4::uuid, updated_at = $5::timestamptz,
		steps = $6::jsonb, status = $7::text, tree_hash = $8::text, include_children = $9,
		confirmed_by = $10::uuid, confirmed_at = $11::timestamptz, result = $12::jsonb,
		generation = $14
		WHERE tenant_id = $1::uuid AND id = $2::uuid AND rev = $13`,
		rec.Scope.TenantID, rec.ID, rec.Rev, rec.UpdatedBy, updatedAt.UTC(),
		stepsJSON, rec.Status, rec.TreeHash, rec.IncludeChildren,
		nullableScopeUUID(rec.ConfirmedBy), nullableTimeArg(rec.ConfirmedAt), resultArg, curRev, generation)
	if err != nil {
		return splitMapPGError(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrRevConflict("")
	}
	return nil
}

// ConditionalUpdateAttempt performs the single conditional terminal update of
// one external running attempt. Every identity, revision, generation, batch
// state and deadline predicate is part of the UPDATE so exactly one caller can
// win and zero matches leave the row untouched.
func (t *pgSplitTx) ConditionalUpdateAttempt(ctx context.Context, update ConditionalExternalAttemptUpdate) (bool, *Error) {
	if t == nil || t.tx == nil {
		return false, ErrInternal()
	}
	if !ValidUUID(update.TenantID) || !ValidUUID(update.BatchID) || !ValidUUID(update.AttemptID) ||
		!ValidUUID(update.CallID) || update.CallID == "" || update.ExpectedRev < 1 || update.Generation < 1 || update.At.IsZero() {
		return false, ErrInternal()
	}
	switch update.Status {
	case SplitAttemptStatusSucceeded, SplitAttemptStatusFailed:
	default:
		return false, ErrInternal()
	}
	tag, err := t.tx.Exec(ctx, `UPDATE collab.split_attempt a
		SET status = $7, output_hash = $8, error_code = $9,
			updated_by = $10::uuid, updated_at = $11::timestamptz, rev = a.rev + 1
		FROM collab.split_batch b
		WHERE b.tenant_id = $1::uuid AND b.id = $2::uuid AND b.status = 'generating'
		  AND b.generation = $12
		  AND a.tenant_id = $1::uuid AND a.batch_id = $2::uuid
		  AND a.step = $3 AND a.attempt = $4 AND a.id = $5::uuid AND a.call_id = $6::uuid
		  AND a.executor = 'external' AND a.generation = $12
		  AND a.rev = $13 AND a.status = 'running'
		  AND a.deadline > $11::timestamptz`,
		update.TenantID, update.BatchID, update.Step, update.Attempt, update.AttemptID, update.CallID,
		update.Status, update.OutputHash, update.ErrorCode, update.UpdatedBy, update.At.UTC(),
		update.Generation, update.ExpectedRev)
	if err != nil {
		return false, splitMapPGError(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (t *pgSplitTx) AddOrigin(ctx context.Context, rec SplitOriginRecord) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	actor := rec.CreatedBy
	if !ValidUUID(actor) {
		actor = rec.TargetID
	}
	now := time.Now().UTC()
	_, err := t.tx.Exec(ctx, `INSERT INTO collab.split_origin (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		parent_kind, parent_id, baseline_id, kind, fingerprint, target_id, batch_id, local_id
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::text, $9::uuid, $10::uuid, $11::text, $12::text, $13::uuid, $14::uuid, $15::text
	)`,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now,
		rec.ParentKind, rec.ParentID, rec.BaselineID, rec.Kind, rec.Fingerprint, rec.TargetID, rec.BatchID, rec.LocalID)
	if err != nil {
		return splitMapPGError(err)
	}
	return nil
}

func (t *pgSplitTx) FindOrigin(ctx context.Context, scope Scope, parentKind, parentID, baselineID, kind, fingerprint string) (SplitOriginRecord, bool, *Error) {
	if t == nil || t.tx == nil {
		return SplitOriginRecord{}, false, ErrInternal()
	}
	var rec SplitOriginRecord
	var scopeKind, scopeKey string
	err := t.tx.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
		scope_key::text, parent_kind, parent_id::text, baseline_id::text, kind, fingerprint, target_id::text, batch_id::text, local_id, created_by::text
		FROM collab.split_origin
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid
		  AND parent_kind = $4::text AND parent_id = $5::uuid AND baseline_id = $6::uuid
		  AND kind = $7::text AND fingerprint = $8::text`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), parentKind, parentID, baselineID, kind, fingerprint,
	).Scan(
		&rec.Scope.TenantID, &scopeKind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID,
		&scopeKey, &rec.ParentKind, &rec.ParentID, &rec.BaselineID, &rec.Kind, &rec.Fingerprint, &rec.TargetID, &rec.BatchID, &rec.LocalID, &rec.CreatedBy,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitOriginRecord{}, false, nil
		}
		return SplitOriginRecord{}, false, ErrInternal()
	}
	rec.Scope.Kind = ScopeKind(scopeKind)
	return rec, true, nil
}

func (t *pgSplitTx) RecordTarget(_ context.Context, _ SplitRecordedTarget) *Error {
	// Real domain rows are written by PostgreSQL-backed SplitTargetWriters in
	// the same transaction and roll back with it; the test journal is a no-op.
	return nil
}

func (t *pgSplitTx) RecordConfirmationEvent(ctx context.Context, ev SplitConfirmationEvent) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	eventID := ev.ID
	if !ValidUUID(eventID) {
		eventID = uuid.NewString()
	}
	at := ev.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	const source = "split"
	stream := "split:" + ev.BatchID
	lockKey := ev.Scope.TenantID + "|" + source + "|" + stream
	if _, err := t.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return ErrInternal()
	}
	var seq int64
	if err := t.tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event
		WHERE tenant_id = $1::uuid AND source = $2::text AND stream = $3::text`,
		ev.Scope.TenantID, source, stream).Scan(&seq); err != nil {
		return ErrInternal()
	}
	actorJSON, err := json.Marshal(map[string]any{"type": "user", "id": ev.ConfirmedBy})
	if err != nil {
		return ErrInternal()
	}
	confRefs := map[string]any{
		"batch_id":      ev.BatchID,
		"source_kind":   ev.SourceKind,
		"source_id":     ev.SourceID,
		"baseline_id":   ev.BaselineID,
		"tree_hash":     ev.TreeHash,
		"snapshot_hash": ev.SnapshotHash,
	}
	if splitExecutorOrDefault(ev.Executor) == SplitExecutorExternal {
		confRefs["executor"] = SplitExecutorExternal
		confRefs["generation"] = ev.Generation
	}
	refsJSON, err := json.Marshal(confRefs)
	if err != nil {
		return ErrInternal()
	}
	confPayload := map[string]any{
		"batch_id":     ev.BatchID,
		"confirmed_by": ev.ConfirmedBy,
		"result":       ev.Result,
		"run_ids":      ev.RunIDs,
	}
	if splitExecutorOrDefault(ev.Executor) == SplitExecutorExternal {
		confPayload["executor"] = SplitExecutorExternal
		confPayload["generation"] = ev.Generation
	}
	payloadJSON, err := json.Marshal(confPayload)
	if err != nil {
		return ErrInternal()
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $8::timestamptz, $15::jsonb, $16::text
	)`,
		eventID, ev.Scope.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		ev.ConfirmedBy, at.UTC(), stream, seq, "split.confirmed", actorJSON, source, refsJSON, payloadJSON, TraceIDFromContext(ctx))
	if err != nil {
		return splitMapPGError(err)
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.outbox (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		event_id, destination, attempt, next_at, lease, status
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::text, 0, $7::timestamptz, NULL, 'pending'
	)`,
		ev.Scope.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		ev.ConfirmedBy, at.UTC(), eventID, SplitOutboxDestination)
	if err != nil {
		return splitMapPGError(err)
	}
	return nil
}

var (
	_ SplitBatchStore = (*PGSplitBatchStore)(nil)
	_ SplitTx         = (*pgSplitTx)(nil)
)

// PGSplitSourceLocker row-locks the split source chain inside the active commit
// transaction in the documented lock order: requirement, baseline, template,
// epic, solution, story, issue. Rows are discovered before locking and then
// locked in that fixed order so concurrent commits on related sources do not
// deadlock.
type PGSplitSourceLocker struct {
	db PGExecutor
}

func NewPGSplitSourceLocker(db PGExecutor) *PGSplitSourceLocker {
	return &PGSplitSourceLocker{db: bindTxDB(db)}
}

func (l *PGSplitSourceLocker) query(ctx context.Context) PGExecutor {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx
	}
	return l.db
}

func splitSortedUniqueIDs(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !ValidUUID(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func lockSplitRow(ctx context.Context, q PGExecutor, tenantID, table, id string) *Error {
	if !ValidUUID(tenantID) || !ValidUUID(id) {
		return nil
	}
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM `+table+` WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, id).Scan(&one)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ErrInternal()
	}
	return nil
}

func (l *PGSplitSourceLocker) LockSplitSource(ctx context.Context, tenantID, kind, sourceID, baselineID string) *Error {
	if l == nil || l.db == nil {
		return ErrInternal()
	}
	q := l.query(ctx)
	if q == nil {
		return ErrInternal()
	}
	requirementIDs := make([]string, 0, 1)
	baselineIDs := splitSortedUniqueIDs([]string{baselineID})
	templateIDs := make([]string, 0, 1)
	epicIDs := make([]string, 0, 4)
	solutionIDs := make([]string, 0, 4)
	storyIDs := make([]string, 0, 4)
	issueIDs := make([]string, 0, 4)

	addRequirement := func(id string) *Error {
		if !ValidUUID(id) {
			return nil
		}
		requirementIDs = append(requirementIDs, id)
		var templateID string
		err := q.QueryRow(ctx, `SELECT template_id::text FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`,
			tenantID, id).Scan(&templateID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ErrInternal()
		}
		if ValidUUID(templateID) {
			templateIDs = append(templateIDs, templateID)
		}
		return nil
	}

	switch kind {
	case SplitSourceRequirement:
		if err := addRequirement(sourceID); err != nil {
			return err
		}
	case SplitSourceEpic:
		var reqID, baseID string
		err := q.QueryRow(ctx, `SELECT requirement_id::text, baseline_id::text FROM collab.epic WHERE tenant_id = $1::uuid AND id = $2::uuid`,
			tenantID, sourceID).Scan(&reqID, &baseID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ErrInternal()
		}
		if err := addRequirement(reqID); err != nil {
			return err
		}
		if ValidUUID(baseID) {
			baselineIDs = append(baselineIDs, baseID)
		}
		epicIDs = append(epicIDs, sourceID)
	case SplitSourceStory:
		var epicID, baseID string
		err := q.QueryRow(ctx, `SELECT epic_id::text, COALESCE(baseline_id::text, '') FROM collab.story WHERE tenant_id = $1::uuid AND id = $2::uuid`,
			tenantID, sourceID).Scan(&epicID, &baseID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ErrInternal()
		}
		if ValidUUID(baseID) {
			baselineIDs = append(baselineIDs, baseID)
		}
		if ValidUUID(epicID) {
			epicIDs = append(epicIDs, epicID)
			var reqID, epicBaseID string
			err := q.QueryRow(ctx, `SELECT requirement_id::text, baseline_id::text FROM collab.epic WHERE tenant_id = $1::uuid AND id = $2::uuid`,
				tenantID, epicID).Scan(&reqID, &epicBaseID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return ErrInternal()
			}
			if err := addRequirement(reqID); err != nil {
				return err
			}
			if ValidUUID(epicBaseID) {
				baselineIDs = append(baselineIDs, epicBaseID)
			}
		}
		storyIDs = append(storyIDs, sourceID)
	default:
		return ErrInvalidField("kind", "kind must be requirement, epic or story")
	}

	requirementIDs = splitSortedUniqueIDs(requirementIDs)
	baselineIDs = splitSortedUniqueIDs(baselineIDs)
	templateIDs = splitSortedUniqueIDs(templateIDs)
	epicIDs = splitSortedUniqueIDs(epicIDs)

	// Lock requirement rows first, in id order.
	for _, id := range requirementIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.requirement", id); err != nil {
			return err
		}
	}
	// Discover all epics under each locked requirement before locking them.
	for _, reqID := range requirementIDs {
		rows, err := q.Query(ctx, `SELECT id::text FROM collab.epic WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid ORDER BY id ASC`, tenantID, reqID)
		if err != nil {
			return ErrInternal()
		}
		for rows.Next() {
			var id string
			if serr := rows.Scan(&id); serr != nil {
				rows.Close()
				return ErrInternal()
			}
			epicIDs = append(epicIDs, id)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return ErrInternal()
		}
		rows.Close()
	}
	epicIDs = splitSortedUniqueIDs(epicIDs)
	// Lock baselines in id order.
	for _, id := range baselineIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.baseline", id); err != nil {
			return err
		}
	}
	// Lock templates in id order.
	for _, id := range templateIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.template", id); err != nil {
			return err
		}
	}
	// Lock epics, then discover solutions and stories under them.
	for _, id := range epicIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.epic", id); err != nil {
			return err
		}
		solRows, err := q.Query(ctx, `SELECT id::text FROM collab.solution WHERE tenant_id = $1::uuid AND epic_id = $2::uuid ORDER BY id ASC`, tenantID, id)
		if err != nil {
			return ErrInternal()
		}
		for solRows.Next() {
			var solID string
			if serr := solRows.Scan(&solID); serr != nil {
				solRows.Close()
				return ErrInternal()
			}
			solutionIDs = append(solutionIDs, solID)
		}
		if rerr := solRows.Err(); rerr != nil {
			solRows.Close()
			return ErrInternal()
		}
		solRows.Close()
		storyRows, err := q.Query(ctx, `SELECT id::text FROM collab.story WHERE tenant_id = $1::uuid AND epic_id = $2::uuid ORDER BY id ASC`, tenantID, id)
		if err != nil {
			return ErrInternal()
		}
		for storyRows.Next() {
			var storyID string
			if serr := storyRows.Scan(&storyID); serr != nil {
				storyRows.Close()
				return ErrInternal()
			}
			storyIDs = append(storyIDs, storyID)
		}
		if rerr := storyRows.Err(); rerr != nil {
			storyRows.Close()
			return ErrInternal()
		}
		storyRows.Close()
	}
	solutionIDs = splitSortedUniqueIDs(solutionIDs)
	storyIDs = splitSortedUniqueIDs(storyIDs)
	// Lock solutions, then stories.
	for _, id := range solutionIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.solution", id); err != nil {
			return err
		}
	}
	for _, id := range storyIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.story", id); err != nil {
			return err
		}
	}
	// Lock the primary link rows of the locked stories before issue rows.
	workLinkIDs := make([]string, 0, len(storyIDs))
	for _, storyID := range storyIDs {
		rows, err := q.Query(ctx, `SELECT id::text FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid ORDER BY id ASC`, tenantID, storyID)
		if err != nil {
			return ErrInternal()
		}
		for rows.Next() {
			var linkID string
			if serr := rows.Scan(&linkID); serr != nil {
				rows.Close()
				return ErrInternal()
			}
			workLinkIDs = append(workLinkIDs, linkID)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return ErrInternal()
		}
		rows.Close()
	}
	workLinkIDs = splitSortedUniqueIDs(workLinkIDs)
	for _, id := range workLinkIDs {
		if err := lockSplitRow(ctx, q, tenantID, "collab.work_link", id); err != nil {
			return err
		}
	}
	// Discover linked issues of the locked stories and lock them last.
	for _, storyID := range storyIDs {
		rows, err := q.Query(ctx, `SELECT DISTINCT issue_id::text FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id IS NOT NULL ORDER BY issue_id ASC`, tenantID, storyID)
		if err != nil {
			return ErrInternal()
		}
		for rows.Next() {
			var issueID string
			if serr := rows.Scan(&issueID); serr != nil {
				rows.Close()
				return ErrInternal()
			}
			issueIDs = append(issueIDs, issueID)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return ErrInternal()
		}
		rows.Close()
	}
	issueIDs = splitSortedUniqueIDs(issueIDs)
	for _, id := range issueIDs {
		if !ValidUUID(id) {
			continue
		}
		var one int
		err := q.QueryRow(ctx, `SELECT 1 FROM public.issue WHERE id = $1::uuid FOR UPDATE`, id).Scan(&one)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ErrInternal()
		}
	}
	return nil
}

var _ SplitSourceLocker = (*PGSplitSourceLocker)(nil)
