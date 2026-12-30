package collabv1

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
	"github.com/jackc/pgx/v5/pgtype"
)

type ChangeRecord struct {
	ID            string
	Scope         Scope
	RequirementID string
	FromID        string
	ToID          string
	Kind          string
	Reason        string
	Delta         map[string]any
	Impact        map[string]any
	State         string
	DecidedBy     string
	DecidedAt     *time.Time
	DecisionProof Proof
	ArchivedAt    *time.Time
	ArchivedBy    string
	Rev           int64
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (c ChangeRecord) Archived() bool { return c.ArchivedAt != nil }
func (c ChangeRecord) clone() ChangeRecord {
	r := c
	r.Delta = cloneValues(c.Delta)
	r.Impact = cloneValues(c.Impact)
	if c.DecidedAt != nil {
		t := *c.DecidedAt
		r.DecidedAt = &t
	}
	if c.ArchivedAt != nil {
		t := *c.ArchivedAt
		r.ArchivedAt = &t
	}
	return r
}

type ChangeView struct {
	ID            string         `json:"id"`
	Scope         Scope          `json:"scope"`
	RequirementID string         `json:"requirement_id"`
	FromID        string         `json:"from_id"`
	ToID          *string        `json:"to_id"`
	Kind          string         `json:"kind"`
	Reason        string         `json:"reason"`
	Delta         map[string]any `json:"delta"`
	Impact        map[string]any `json:"impact"`
	State         string         `json:"state"`
	DecidedBy     *string        `json:"decided_by"`
	DecidedAt     *string        `json:"decided_at"`
	DecisionProof *Proof         `json:"decision_proof,omitempty"`
	Archived      bool           `json:"archived"`
	Rev           int64          `json:"rev"`
	CreatedBy     string         `json:"created_by"`
	UpdatedBy     string         `json:"updated_by"`
	CreatedAt     string         `json:"created_at"`
	UpdatedAt     string         `json:"updated_at"`
}

func (c ChangeRecord) View() ChangeView {
	v := ChangeView{ID: c.ID, Scope: c.Scope, RequirementID: c.RequirementID, FromID: c.FromID, Kind: c.Kind,
		Reason: c.Reason, Delta: cloneValues(c.Delta), Impact: cloneValues(c.Impact), State: c.State,
		Archived: c.Archived(), Rev: c.Rev, CreatedBy: c.CreatedBy, UpdatedBy: c.UpdatedBy,
		CreatedAt: formatTime(c.CreatedAt), UpdatedAt: formatTime(c.UpdatedAt)}
	if c.ToID != "" {
		v.ToID = &c.ToID
	}
	if c.DecidedBy != "" {
		v.DecidedBy = &c.DecidedBy
	}
	if c.DecidedAt != nil {
		d := formatTime(*c.DecidedAt)
		v.DecidedAt = &d
	}
	if c.DecisionProof.Type != "" {
		p := c.DecisionProof
		v.DecisionProof = &p
	}
	return v
}

func changeResourceMeta(c ChangeRecord) *ResourceMeta {
	return &ResourceMeta{ID: c.ID, Kind: "change", Subtype: "change", Scope: c.Scope, State: c.State, Rev: c.Rev}
}

type ChangeFilter struct {
	RequirementID   string
	State           string
	Q               string
	IDs             []string
	IncludeArchived bool
}

type ChangeStore interface {
	Create(ctx context.Context, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error)
	GetByID(ctx context.Context, id string) (ChangeRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter ChangeFilter) ([]ChangeRecord, *Error)
	Update(ctx context.Context, tenantID, id string, expectedRev int64, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (ChangeRecord, *Error)
	Reject(ctx context.Context, tenantID, id string, expectedRev int64, proof Proof, actor string, now time.Time) (ChangeRecord, *Error)
}

// ---- validation ----

var changeKinds = map[string]bool{"standard": true, "temporary_insertion": true, "production_hotfix": true}
var changeStates = map[string]bool{"draft": true, "assessing": true, "pending_confirm": true, "confirmed": true, "rejected": true, "merged": true}
var impactAllowedKeys = map[string]string{
	"affected_acceptance_criteria": "affected_acceptance_criteria", "acceptance_criteria": "affected_acceptance_criteria",
	"affected_epics": "affected_epics", "epics": "affected_epics",
	"affected_stories": "affected_stories", "stories": "affected_stories",
	"affected_iterations": "affected_iterations", "iterations": "affected_iterations",
	"affected_versions": "affected_versions", "versions": "affected_versions",
	"affected_duration": "affected_duration", "duration": "affected_duration",
}

func validateImpact(raw map[string]any) (map[string]any, *Error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	out := map[string]any{}
	for k, v := range raw {
		path := "impact." + k
		lower := strings.ToLower(strings.TrimSpace(k))
		for _, bad := range forbiddenDomainTokens {
			if strings.Contains(lower, bad) {
				return nil, ErrInvalidField(path, "field is outside the requirement domain")
			}
		}
		canon, ok := impactAllowedKeys[lower]
		if !ok {
			return nil, ErrInvalidField(path, "unknown impact assessment field")
		}
		if v == nil {
			return nil, ErrInvalidField(path, "field must not be null")
		}
		if canon == "affected_duration" {
			duration, derr := baselineStringValue(path, v)
			if derr != nil {
				return nil, derr
			}
			out[canon] = duration
			continue
		}
		items, ierr := baselineStringList(path, v, true)
		if ierr != nil {
			return nil, ierr
		}
		out[canon] = items
	}
	return out, nil
}

func cloneChangeRecord(c ChangeRecord) ChangeRecord { return c.clone() }

// ---- memory change store ----

type MemoryChangeStore struct {
	mu      sync.Mutex
	records map[string]ChangeRecord
}

func NewMemoryChangeStore() *MemoryChangeStore {
	return &MemoryChangeStore{records: map[string]ChangeRecord{}}
}

func (s *MemoryChangeStore) Create(_ context.Context, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.State = "draft"
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	s.records[rec.ID] = rec.clone()
	return rec.clone(), nil
}
func (s *MemoryChangeStore) GetByID(_ context.Context, id string) (ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	if !ok {
		return ChangeRecord{}, ErrNotFound()
	}
	return r.clone(), nil
}
func (s *MemoryChangeStore) List(_ context.Context, tenantID string, scope Scope, filter ChangeFilter) ([]ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ChangeRecord{}
	for _, r := range s.records {
		if r.Scope.TenantID != tenantID || r.Scope.Kind != scope.Kind || r.Scope.ScopeKey() != scope.ScopeKey() {
			continue
		}
		if filter.RequirementID != "" && r.RequirementID != filter.RequirementID {
			continue
		}
		if filter.State != "" && r.State != filter.State {
			continue
		}
		if !filter.IncludeArchived && r.Archived() {
			continue
		}
		if !MatchQueryText(filter.Q, r.ID, r.Reason) {
			continue
		}
		if !matchesFilterIDs(filter.IDs, r.ID) {
			continue
		}
		out = append(out, r.clone())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
func (s *MemoryChangeStore) Update(_ context.Context, tenantID, id string, expectedRev int64, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.records[id]
	if !ok || cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Archived() {
		return ChangeRecord{}, ErrInvalidEdge("archived change requests cannot be modified")
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	cur.Reason = rec.Reason
	cur.Delta = cloneValues(rec.Delta)
	cur.Impact = cloneValues(rec.Impact)
	cur.State = rec.State
	cur.Rev++
	cur.UpdatedBy = actor
	cur.UpdatedAt = now.UTC()
	s.records[id] = cur.clone()
	return cur.clone(), nil
}
func (s *MemoryChangeStore) Archive(_ context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.records[id]
	if !ok || cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	if cur.Archived() {
		return ChangeRecord{}, ErrInvalidEdge("change request is already archived")
	}
	if cur.State == "confirmed" || cur.State == "rejected" || cur.State == "merged" {
		return ChangeRecord{}, ErrInvalidEdge("only unconfirmed change requests can be archived")
	}
	t := now.UTC()
	cur.ArchivedAt = &t
	cur.ArchivedBy = actor
	cur.Rev++
	cur.UpdatedBy = actor
	cur.UpdatedAt = t
	s.records[id] = cur.clone()
	return cur.clone(), nil
}
func (s *MemoryChangeStore) Reject(_ context.Context, tenantID, id string, expectedRev int64, proof Proof, actor string, now time.Time) (ChangeRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.records[id]
	if !ok || cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	if cur.State != "pending_confirm" {
		return ChangeRecord{}, ErrInvalidEdge("only pending_confirm change requests can be decided")
	}
	t := now.UTC()
	cur.State = "rejected"
	cur.DecidedBy = actor
	cur.DecidedAt = &t
	cur.DecisionProof = proof
	cur.Rev++
	cur.UpdatedBy = actor
	cur.UpdatedAt = t
	s.records[id] = cur.clone()
	return cur.clone(), nil
}

func (s *MemoryChangeStore) applyApproved(id, baselineID string, proof Proof, actor string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.records[id]
	if !ok {
		return
	}
	t := now.UTC()
	cur.State = "confirmed"
	cur.ToID = baselineID
	cur.DecidedBy = actor
	cur.DecidedAt = &t
	cur.DecisionProof = proof
	cur.Rev++
	cur.UpdatedBy = actor
	cur.UpdatedAt = t
	s.records[id] = cur.clone()
}

// ---- PostgreSQL change store ----

type PGChangeStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGChangeStore(db PGExecutor) *PGChangeStore { return NewPGChangeStoreWithTx(db, nil) }
func NewPGChangeStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGChangeStore {
	db = bindTxDB(db)
	if tx == nil {
		if b, ok := db.(PGTxBeginner); ok {
			tx = b
		}
	}
	return &PGChangeStore{db: db, tx: bindTxStarter(tx)}
}

const changeColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	requirement_id::text, from_id::text, COALESCE(to_id::text, ''), kind, reason, delta, impact, state,
	COALESCE(decided_by::text, ''), decided_at, decision_proof, archived_at, COALESCE(archived_by::text, ''),
	rev, created_by::text, updated_by::text, created_at, updated_at`

func scanChange(row interface{ Scan(dest ...any) error }) (ChangeRecord, error) {
	var c ChangeRecord
	var scopeKey string
	var deltaJSON, impactJSON, proofJSON []byte
	var decidedAt, archivedAt pgtype.Timestamptz
	err := row.Scan(&c.ID, &c.Scope.TenantID, &c.Scope.Kind, &c.Scope.WorkspaceID, &c.Scope.ProjectID, &scopeKey,
		&c.RequirementID, &c.FromID, &c.ToID, &c.Kind, &c.Reason, &deltaJSON, &impactJSON, &c.State,
		&c.DecidedBy, &decidedAt, &proofJSON, &archivedAt, &c.ArchivedBy,
		&c.Rev, &c.CreatedBy, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return ChangeRecord{}, err
	}
	_ = json.Unmarshal(deltaJSON, &c.Delta)
	if c.Delta == nil {
		c.Delta = map[string]any{}
	}
	_ = json.Unmarshal(impactJSON, &c.Impact)
	if c.Impact == nil {
		c.Impact = map[string]any{}
	}
	_ = json.Unmarshal(proofJSON, &c.DecisionProof)
	if decidedAt.Valid {
		t := decidedAt.Time
		c.DecidedAt = &t
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		c.ArchivedAt = &t
	}
	return c, nil
}

func scanChangeRow(row interface{ Scan(dest ...any) error }) (ChangeRecord, *Error) {
	c, err := scanChange(row)
	if err == nil {
		return c, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ChangeRecord{}, ErrNotFound()
	}
	return ChangeRecord{}, ErrInternal()
}

func (s *PGChangeStore) Create(ctx context.Context, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return ChangeRecord{}, ErrInternal()
	}
	delta, _ := json.Marshal(cloneValues(rec.Delta))
	impact, _ := json.Marshal(cloneValues(rec.Impact))
	row := s.db.QueryRow(ctx, `INSERT INTO collab.change_req (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, from_id, kind, reason, delta, impact, state
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::uuid, $10::text, $11::text, $12::jsonb, $13::jsonb, 'draft')
	RETURNING `+changeColumns,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		nullableScopeUUID(actor), now.UTC(), rec.RequirementID, rec.FromID, rec.Kind, rec.Reason, delta, impact)
	return scanChangeRow(row)
}

func (s *PGChangeStore) GetByID(ctx context.Context, id string) (ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return ChangeRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return ChangeRecord{}, ErrNotFound()
	}
	return scanChangeRow(s.db.QueryRow(ctx, `SELECT `+changeColumns+` FROM collab.change_req WHERE id = $1::uuid`, id))
}

func (s *PGChangeStore) List(ctx context.Context, tenantID string, scope Scope, filter ChangeFilter) ([]ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	sb := strings.Builder{}
	sb.WriteString(`SELECT ` + changeColumns + ` FROM collab.change_req WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid`)
	args := []any{tenantID, string(scope.Kind), scope.ScopeKey()}
	n := 4
	if filter.RequirementID != "" {
		sb.WriteString(fmt.Sprintf(` AND requirement_id = $%d::uuid`, n))
		args = append(args, filter.RequirementID)
		n++
	}
	if filter.State != "" {
		sb.WriteString(fmt.Sprintf(` AND state = $%d::text`, n))
		args = append(args, filter.State)
		n++
	}
	if !filter.IncludeArchived {
		sb.WriteString(` AND archived_at IS NULL`)
	}
	appendQCondition(&sb, "id", []string{"reason"}, filter.Q, &args, &n)
	appendIDCondition(&sb, filter.IDs, &args, &n)
	sb.WriteString(` ORDER BY created_at ASC, id ASC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []ChangeRecord{}
	for rows.Next() {
		c, err := scanChange(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *PGChangeStore) classifyMiss(ctx context.Context, tenantID, id string, expectedRev int64) *Error {
	cur, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if cur.Scope.TenantID != tenantID {
		return ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ErrRevConflict("")
	}
	return ErrNotFound()
}

func (s *PGChangeStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec ChangeRecord, actor string, now time.Time) (ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return ChangeRecord{}, ErrInternal()
	}
	cur, err := s.GetByID(ctx, id)
	if err != nil {
		return ChangeRecord{}, err
	}
	if cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	if cur.Archived() {
		return ChangeRecord{}, ErrInvalidEdge("archived change requests cannot be modified")
	}
	if cur.State == "confirmed" || cur.State == "rejected" || cur.State == "merged" {
		return ChangeRecord{}, ErrInvalidEdge("decided change requests cannot be modified")
	}
	delta, _ := json.Marshal(cloneValues(rec.Delta))
	impact, _ := json.Marshal(cloneValues(rec.Impact))
	row := s.db.QueryRow(ctx, `UPDATE collab.change_req SET reason = $1::text, delta = $2::jsonb, impact = $3::jsonb, state = $4::text,
		rev = rev + 1, updated_by = $5::uuid, updated_at = $6::timestamptz
		WHERE tenant_id = $7::uuid AND id = $8::uuid AND rev = $9 AND archived_at IS NULL
		  AND state IN ('draft','assessing','pending_confirm') RETURNING `+changeColumns,
		rec.Reason, delta, impact, rec.State, nullableScopeUUID(actor), now.UTC(), tenantID, id, expectedRev)
	out, scanErr := scanChangeRow(row)
	if scanErr == nil {
		return out, nil
	}
	if scanErr.Code == CodeRevConflict {
		return ChangeRecord{}, ErrRevConflict("")
	}
	return ChangeRecord{}, s.classifyMiss(ctx, tenantID, id, expectedRev)
}

func (s *PGChangeStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return ChangeRecord{}, ErrInternal()
	}
	cur, err := s.GetByID(ctx, id)
	if err != nil {
		return ChangeRecord{}, err
	}
	if cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	if cur.Archived() {
		return ChangeRecord{}, ErrInvalidEdge("change request is already archived")
	}
	if cur.State == "confirmed" || cur.State == "rejected" || cur.State == "merged" {
		return ChangeRecord{}, ErrInvalidEdge("only unconfirmed change requests can be archived")
	}
	row := s.db.QueryRow(ctx, `UPDATE collab.change_req SET archived_at = $1::timestamptz, archived_by = $2::uuid,
		rev = rev + 1, updated_by = $2::uuid, updated_at = $1::timestamptz
		WHERE tenant_id = $3::uuid AND id = $4::uuid AND rev = $5 AND archived_at IS NULL RETURNING `+changeColumns,
		now.UTC(), nullableScopeUUID(actor), tenantID, id, expectedRev)
	out, scanErr := scanChangeRow(row)
	if scanErr == nil {
		return out, nil
	}
	if scanErr.Code == CodeRevConflict {
		return ChangeRecord{}, ErrRevConflict("")
	}
	return ChangeRecord{}, s.classifyMiss(ctx, tenantID, id, expectedRev)
}

func (s *PGChangeStore) Reject(ctx context.Context, tenantID, id string, expectedRev int64, proof Proof, actor string, now time.Time) (ChangeRecord, *Error) {
	if s == nil || s.db == nil {
		return ChangeRecord{}, ErrInternal()
	}
	proofJSON, _ := json.Marshal(proof)
	row := s.db.QueryRow(ctx, `UPDATE collab.change_req SET state = 'rejected', decided_by = $1::uuid, decided_at = $2::timestamptz,
		decision_proof = $3::jsonb, rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz
		WHERE tenant_id = $4::uuid AND id = $5::uuid AND rev = $6 AND archived_at IS NULL AND state = 'pending_confirm'
		RETURNING `+changeColumns,
		nullableScopeUUID(actor), now.UTC(), proofJSON, tenantID, id, expectedRev)
	out, scanErr := scanChangeRow(row)
	if scanErr == nil {
		return out, nil
	}
	cur, err := s.GetByID(ctx, id)
	if err != nil {
		return ChangeRecord{}, err
	}
	if cur.Scope.TenantID != tenantID {
		return ChangeRecord{}, ErrNotFound()
	}
	if cur.Rev != expectedRev {
		return ChangeRecord{}, ErrRevConflict("")
	}
	return ChangeRecord{}, ErrInvalidEdge("only pending_confirm change requests can be decided")
}

func normalizeChangeResult(result string) (string, *Error) {
	switch strings.ToLower(strings.TrimSpace(result)) {
	case "approve", "approved", "confirm", "confirmed", "pass", "passed":
		return "confirmed", nil
	case "reject", "rejected":
		return "rejected", nil
	default:
		return "", ErrInvalidField("result", "result must be approve or reject")
	}
}

func nextChangeState(from, to string) *Error {
	if from == to {
		return nil
	}
	if (from == "draft" && to == "assessing") || (from == "assessing" && to == "pending_confirm") {
		return nil
	}
	return ErrInvalidEdge(fmt.Sprintf("change state transition from %q to %q is not allowed", from, to))
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
