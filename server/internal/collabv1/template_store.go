package collabv1

import (
	"bytes"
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
)

// TemplateRecord is the persisted configuration record of one template
// version in one scope.
type TemplateRecord struct {
	ID                string
	Scope             Scope
	Type              string
	Name              string
	Version           int64
	State             string
	Fields            []FieldDef
	States            []StateDef
	Edges             []EdgeDef
	Gates             []GateDef
	Acceptances       []AcceptanceDef
	StoryStateLinkage map[string]string
	Rev               int64
	CreatedBy         string
	UpdatedBy         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// TemplateConfig returns the configuration sections of a record.
func (r TemplateRecord) TemplateConfig() TemplateConfig {
	return TemplateConfig{
		Fields:            r.Fields,
		States:            r.States,
		Edges:             r.Edges,
		Gates:             r.Gates,
		Acceptances:       r.Acceptances,
		StoryStateLinkage: cloneStringMap(r.StoryStateLinkage),
	}
}

// ApplyTemplateConfig writes normalized configuration sections onto a record.
func (r *TemplateRecord) ApplyTemplateConfig(cfg TemplateConfig) {
	cfg.Normalize()
	r.Fields = cfg.Fields
	r.States = cfg.States
	r.Edges = cfg.Edges
	r.Gates = cfg.Gates
	r.Acceptances = cfg.Acceptances
	r.StoryStateLinkage = cloneStringMap(cfg.StoryStateLinkage)
}

// TemplateView is the API representation of a template version.
type TemplateView struct {
	ID                string            `json:"id"`
	Scope             Scope             `json:"scope"`
	Type              string            `json:"type"`
	Name              string            `json:"name"`
	Version           int64             `json:"version"`
	State             string            `json:"state"`
	Fields            []FieldDef        `json:"fields"`
	States            []StateDef        `json:"states"`
	Edges             []EdgeDef         `json:"edges"`
	Gates             []GateDef         `json:"gates"`
	Acceptances       []AcceptanceDef   `json:"acceptances"`
	StoryStateLinkage map[string]string `json:"story_state_linkage"`
	Rev               int64             `json:"rev"`
	CreatedBy         string            `json:"created_by"`
	UpdatedBy         string            `json:"updated_by"`
	CreatedAt         string            `json:"created_at"`
	UpdatedAt         string            `json:"updated_at"`
}

// View renders a record as its normalized API representation.
func (r TemplateRecord) View() TemplateView {
	rec := cloneTemplateRecord(r)
	cfg := rec.TemplateConfig()
	cfg.Normalize()
	return TemplateView{
		ID:                rec.ID,
		Scope:             rec.Scope,
		Type:              rec.Type,
		Name:              rec.Name,
		Version:           rec.Version,
		State:             rec.State,
		Fields:            cfg.Fields,
		States:            cfg.States,
		Edges:             cfg.Edges,
		Gates:             cfg.Gates,
		Acceptances:       cfg.Acceptances,
		StoryStateLinkage: cfg.StoryStateLinkage,
		Rev:               rec.Rev,
		CreatedBy:         rec.CreatedBy,
		UpdatedBy:         rec.UpdatedBy,
		CreatedAt:         formatTime(rec.CreatedAt),
		UpdatedAt:         formatTime(rec.UpdatedAt),
	}
}

func cloneTemplateRecord(rec TemplateRecord) TemplateRecord {
	cfg := rec.TemplateConfig()
	data, err := json.Marshal(cfg)
	if err == nil {
		var decoded TemplateConfig
		if json.Unmarshal(data, &decoded) == nil {
			rec.Fields = decoded.Fields
			rec.States = decoded.States
			rec.Edges = decoded.Edges
			rec.Gates = decoded.Gates
			rec.Acceptances = decoded.Acceptances
			rec.StoryStateLinkage = decoded.StoryStateLinkage
		}
	}
	return rec
}

func invalidTemplateStateError(state, action string) *Error {
	return ErrInvalidEdge(fmt.Sprintf("template in state %q cannot be %s; only draft versions can be %s", state, action, action))
}

func invalidActiveArchiveStateError(state string) *Error {
	return ErrInvalidEdge(fmt.Sprintf("template in state %q cannot be archived; only active versions can be archived", state))
}

// TemplateStore persists template versions and enforces optimistic
// concurrency on rev, lifecycle state transitions, and per-scope type version
// allocation.
type TemplateStore interface {
	// Create inserts a new version for (scope, type), assigning its server
	// managed version number and draft state.
	Create(ctx context.Context, rec TemplateRecord, actor string, now time.Time) (TemplateRecord, *Error)
	// GetByID loads a template globally by id without visibility filtering.
	GetByID(ctx context.Context, id string) (TemplateRecord, *Error)
	// List returns templates of one tenant matching any of the scopes (all
	// tenant templates when scopes is empty), optionally by type and state.
	List(ctx context.Context, tenantID string, scopes []Scope, typ string, states []string) ([]TemplateRecord, *Error)
	// UpdateConfig replaces the name and configuration of a draft version.
	UpdateConfig(ctx context.Context, tenantID, id string, expectedRev int64, name string, cfg TemplateConfig, actor string, now time.Time) (TemplateRecord, *Error)
	// UpdateState moves a version from fromState to toState with rev check.
	UpdateState(ctx context.Context, tenantID, id string, expectedRev int64, fromState, toState, actor string, now time.Time) (TemplateRecord, *Error)
	// SeedDefaultWorkflowTemplate atomically creates and activates the default
	// S1-S5 requirement template when the exact scope has no active requirement
	// template, returning the existing active template unchanged otherwise.
	SeedDefaultWorkflowTemplate(ctx context.Context, scope Scope, actor string, now time.Time) (TemplateRecord, bool, *Error)
}

// MemoryTemplateStore is a concurrency-safe in-memory TemplateStore for unit
// tests and the contract harness.
type MemoryTemplateStore struct {
	mu      sync.RWMutex
	records map[string]TemplateRecord
}

func NewMemoryTemplateStore() *MemoryTemplateStore {
	return &MemoryTemplateStore{records: map[string]TemplateRecord{}}
}

func (s *MemoryTemplateStore) Create(_ context.Context, rec TemplateRecord, actor string, now time.Time) (TemplateRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var maxVersion int64
	for _, existing := range s.records {
		if existing.Scope.TenantID == rec.Scope.TenantID && sameScope(existing.Scope, rec.Scope) && existing.Type == rec.Type && existing.Version > maxVersion {
			maxVersion = existing.Version
		}
	}
	out := cloneTemplateRecord(rec)
	out.ID = uuid.NewString()
	out.Version = maxVersion + 1
	if out.State == "" {
		out.State = TemplateVersionDraft
	}
	out.Rev = 1
	out.CreatedBy = actor
	out.UpdatedBy = actor
	out.CreatedAt = now.UTC()
	out.UpdatedAt = now.UTC()
	cfg := out.TemplateConfig()
	cfg.Normalize()
	out.ApplyTemplateConfig(cfg)
	s.records[out.ID] = cloneTemplateRecord(out)
	return cloneTemplateRecord(out), nil
}

func (s *MemoryTemplateStore) GetByID(_ context.Context, id string) (TemplateRecord, *Error) {
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	s.mu.RLock()
	rec, ok := s.records[id]
	s.mu.RUnlock()
	if !ok {
		return TemplateRecord{}, ErrNotFound()
	}
	return cloneTemplateRecord(rec), nil
}

func (s *MemoryTemplateStore) List(_ context.Context, tenantID string, scopes []Scope, typ string, states []string) ([]TemplateRecord, *Error) {
	stateSet := map[string]bool{}
	for _, st := range states {
		stateSet[st] = true
	}
	s.mu.RLock()
	out := make([]TemplateRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID {
			continue
		}
		if typ != "" && rec.Type != typ {
			continue
		}
		if len(stateSet) > 0 && !stateSet[rec.State] {
			continue
		}
		if len(scopes) > 0 {
			matched := false
			for _, sc := range scopes {
				if sameScope(sc, rec.Scope) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, cloneTemplateRecord(rec))
	}
	s.mu.RUnlock()
	sortTemplateRecords(out)
	return out, nil
}

func sortTemplateRecords(records []TemplateRecord) {
	sort.Slice(records, func(i, j int) bool {
		if records[i].Type != records[j].Type {
			return records[i].Type < records[j].Type
		}
		if records[i].Version != records[j].Version {
			return records[i].Version > records[j].Version
		}
		return records[i].ID < records[j].ID
	})
}

func (s *MemoryTemplateStore) UpdateConfig(_ context.Context, tenantID, id string, expectedRev int64, name string, cfg TemplateConfig, actor string, now time.Time) (TemplateRecord, *Error) {
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok || rec.Scope.TenantID != tenantID {
		return TemplateRecord{}, ErrNotFound()
	}
	if rec.State != TemplateVersionDraft {
		return TemplateRecord{}, invalidTemplateStateError(rec.State, "modified")
	}
	if rec.Rev != expectedRev {
		return TemplateRecord{}, ErrRevConflict("")
	}
	rec.Name = name
	rec.ApplyTemplateConfig(cfg)
	rec.Rev++
	rec.UpdatedBy = actor
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rec.UpdatedAt = now.UTC()
	s.records[id] = cloneTemplateRecord(rec)
	return cloneTemplateRecord(rec), nil
}

func (s *MemoryTemplateStore) UpdateState(_ context.Context, tenantID, id string, expectedRev int64, fromState, toState, actor string, now time.Time) (TemplateRecord, *Error) {
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok || rec.Scope.TenantID != tenantID {
		return TemplateRecord{}, ErrNotFound()
	}
	if rec.State != fromState {
		return TemplateRecord{}, ErrInvalidEdge(fmt.Sprintf("template is in state %q, not %q", rec.State, fromState))
	}
	if rec.Rev != expectedRev {
		return TemplateRecord{}, ErrRevConflict("")
	}
	rec.State = toState
	rec.Rev++
	rec.UpdatedBy = actor
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rec.UpdatedAt = now.UTC()
	s.records[id] = cloneTemplateRecord(rec)
	return cloneTemplateRecord(rec), nil
}

func (s *MemoryTemplateStore) SeedDefaultWorkflowTemplate(_ context.Context, scope Scope, actor string, now time.Time) (TemplateRecord, bool, *Error) {
	if s == nil {
		return TemplateRecord{}, false, ErrInternal()
	}
	if err := scope.Validate(); err != nil {
		return TemplateRecord{}, false, err
	}
	actor = strings.ToLower(strings.TrimSpace(actor))
	if !ValidUUID(actor) {
		return TemplateRecord{}, false, ErrInvalidField("actor", "actor must be a canonical UUID")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	cfg := DefaultWorkflowTemplateConfig()
	if verr := cfg.Validate(); verr != nil {
		return TemplateRecord{}, false, verr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var existing *TemplateRecord
	var maxVersion int64
	for _, rec := range s.records {
		if rec.Scope.TenantID != scope.TenantID || !sameScope(rec.Scope, scope) || rec.Type != DefaultWorkflowTemplateType {
			continue
		}
		if rec.Version > maxVersion {
			maxVersion = rec.Version
		}
		if rec.State != TemplateVersionActive {
			continue
		}
		if existing == nil || rec.Version > existing.Version ||
			(rec.Version == existing.Version && rec.ID < existing.ID) {
			cp := rec
			existing = &cp
		}
	}
	if existing != nil {
		return cloneTemplateRecord(*existing), false, nil
	}
	draft := TemplateRecord{
		ID:        uuid.NewString(),
		Scope:     scope,
		Type:      DefaultWorkflowTemplateType,
		Name:      DefaultWorkflowTemplateName,
		Version:   maxVersion + 1,
		State:     TemplateVersionDraft,
		Rev:       1,
		CreatedBy: actor,
		UpdatedBy: actor,
		CreatedAt: now,
		UpdatedAt: now,
	}
	draft.ApplyTemplateConfig(cfg)
	s.records[draft.ID] = cloneTemplateRecord(draft)
	active := cloneTemplateRecord(draft)
	active.State = TemplateVersionActive
	active.Rev = 2
	active.UpdatedBy = actor
	active.UpdatedAt = now
	s.records[active.ID] = cloneTemplateRecord(active)
	return cloneTemplateRecord(active), true, nil
}

// ---- PostgreSQL store ----

// PGExecutor is satisfied by *pgxpool.Pool and the handler database executor.
type PGExecutor interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PGTemplateStore persists templates in the isolated collab.template table.
type PGTemplateStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGTemplateStore(db PGExecutor) *PGTemplateStore {
	return NewPGTemplateStoreWithTx(db, nil)
}

func NewPGTemplateStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGTemplateStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGTemplateStore{db: db, tx: bindTxStarter(tx)}
}

const templateColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json, story_state_linkage_json`

func scanTemplateRow(row interface{ Scan(dest ...any) error }) (TemplateRecord, *Error) {
	var rec TemplateRecord
	var scopeKey string
	var fieldsJSON, statesJSON, edgesJSON, gatesJSON, acceptancesJSON, linkageJSON []byte
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.Type, &rec.Name, &rec.Version, &rec.State,
		&fieldsJSON, &statesJSON, &edgesJSON, &gatesJSON, &acceptancesJSON, &linkageJSON,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TemplateRecord{}, ErrNotFound()
		}
		return TemplateRecord{}, ErrInternal()
	}
	if err := decodeTemplateConfigJSON(&rec, fieldsJSON, statesJSON, edgesJSON, gatesJSON, acceptancesJSON, linkageJSON); err != nil {
		return TemplateRecord{}, ErrInternal()
	}
	return rec, nil
}

func decodeTemplateConfigJSON(rec *TemplateRecord, fieldsJSON, statesJSON, edgesJSON, gatesJSON, acceptancesJSON, linkageJSON []byte) error {
	if err := json.Unmarshal(fieldsJSON, &rec.Fields); err != nil {
		return err
	}
	if err := json.Unmarshal(statesJSON, &rec.States); err != nil {
		return err
	}
	if err := json.Unmarshal(edgesJSON, &rec.Edges); err != nil {
		return err
	}
	if err := json.Unmarshal(gatesJSON, &rec.Gates); err != nil {
		return err
	}
	if err := json.Unmarshal(acceptancesJSON, &rec.Acceptances); err != nil {
		return err
	}
	if len(bytes.TrimSpace(linkageJSON)) > 0 && string(bytes.TrimSpace(linkageJSON)) != "null" {
		if err := json.Unmarshal(linkageJSON, &rec.StoryStateLinkage); err != nil {
			return err
		}
	}
	if rec.StoryStateLinkage == nil {
		rec.StoryStateLinkage = map[string]string{}
	}
	cfg := rec.TemplateConfig()
	cfg.Normalize()
	rec.ApplyTemplateConfig(cfg)
	return nil
}

func encodeTemplateConfigJSON(cfg TemplateConfig) (fields, states, edges, gates, acceptances, linkage []byte, err error) {
	cfg.Normalize()
	if fields, err = json.Marshal(cfg.Fields); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	if states, err = json.Marshal(cfg.States); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	if edges, err = json.Marshal(cfg.Edges); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	if gates, err = json.Marshal(cfg.Gates); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	if acceptances, err = json.Marshal(cfg.Acceptances); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	if linkage, err = json.Marshal(cfg.StoryStateLinkage); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	return fields, states, edges, gates, acceptances, linkage, nil
}

func nullableScopeUUID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func insertTemplateRecordPG(ctx context.Context, q PGExecutor, rec TemplateRecord, actor string, now time.Time) (TemplateRecord, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cfg := rec.TemplateConfig()
	cfg.Normalize()
	fields, states, edges, gates, acceptances, linkage, err := encodeTemplateConfigJSON(cfg)
	if err != nil {
		return TemplateRecord{}, err
	}
	state := rec.State
	if state == "" {
		state = TemplateVersionDraft
	}
	query := `INSERT INTO collab.template (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, type, name, version, state,
		fields_json, states_json, edges_json, gates_json, acceptances_json, story_state_linkage_json
	)
	SELECT $1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz, $8::text, $9::text,
		COALESCE(MAX(version), 0) + 1, $10::text,
		$11::jsonb, $12::jsonb, $13::jsonb, $14::jsonb, $15::jsonb, $16::jsonb
	FROM collab.template
	WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $5::uuid AND type = $8::text
	RETURNING ` + templateColumns
	row := q.QueryRow(ctx, query,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.Type, rec.Name, state,
		fields, states, edges, gates, acceptances, linkage,
	)
	var out TemplateRecord
	var scopeKey string
	var fieldsJSON, statesJSON, edgesJSON, gatesJSON, acceptancesJSON, linkageJSON []byte
	scanErr := row.Scan(
		&out.ID, &out.Scope.TenantID, &out.Scope.Kind, &out.Scope.WorkspaceID, &out.Scope.ProjectID, &scopeKey,
		&out.Rev, &out.CreatedBy, &out.UpdatedBy, &out.CreatedAt, &out.UpdatedAt,
		&out.Type, &out.Name, &out.Version, &out.State,
		&fieldsJSON, &statesJSON, &edgesJSON, &gatesJSON, &acceptancesJSON, &linkageJSON,
	)
	if scanErr != nil {
		return TemplateRecord{}, scanErr
	}
	if decodeErr := decodeTemplateConfigJSON(&out, fieldsJSON, statesJSON, edgesJSON, gatesJSON, acceptancesJSON, linkageJSON); decodeErr != nil {
		return TemplateRecord{}, decodeErr
	}
	return out, nil
}

func (s *PGTemplateStore) Create(ctx context.Context, rec TemplateRecord, actor string, now time.Time) (TemplateRecord, *Error) {
	if s == nil || s.db == nil {
		return TemplateRecord{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	for attempt := 0; attempt < 8; attempt++ {
		out, rawErr := insertTemplateRecordPG(ctx, s.db, rec, actor, now)
		if rawErr == nil {
			return out, nil
		}
		if !isUniqueViolation(rawErr) {
			return TemplateRecord{}, ErrInternal()
		}
		if attempt == 7 {
			return TemplateRecord{}, ErrRevConflict("concurrent template version allocation did not settle; retry")
		}
		select {
		case <-ctx.Done():
			return TemplateRecord{}, ErrInternal()
		case <-time.After(time.Duration(attempt+1) * 5 * time.Millisecond):
		}
	}
	return TemplateRecord{}, ErrRevConflict("concurrent template version allocation did not settle; retry")
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *PGTemplateStore) GetByID(ctx context.Context, id string) (TemplateRecord, *Error) {
	if s == nil || s.db == nil {
		return TemplateRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	return scanTemplateRow(s.db.QueryRow(ctx, `SELECT `+templateColumns+` FROM collab.template WHERE id = $1::uuid`, id))
}

func (s *PGTemplateStore) List(ctx context.Context, tenantID string, scopes []Scope, typ string, states []string) ([]TemplateRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + templateColumns + ` FROM collab.template WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := 2
	if typ != "" {
		sb.WriteString(fmt.Sprintf(` AND type = $%d::text`, next))
		args = append(args, typ)
		next++
	}
	if len(states) > 0 {
		sb.WriteString(fmt.Sprintf(` AND state = ANY($%d::text[])`, next))
		args = append(args, states)
		next++
	}
	if len(scopes) > 0 {
		parts := make([]string, 0, len(scopes))
		for _, sc := range scopes {
			parts = append(parts, fmt.Sprintf(`(scope_kind = $%d::text AND scope_key = $%d::uuid)`, next, next+1))
			args = append(args, string(sc.Kind), sc.ScopeKey())
			next += 2
		}
		sb.WriteString(` AND (` + strings.Join(parts, " OR ") + `)`)
	}
	sb.WriteString(` ORDER BY type ASC, version DESC, id::text ASC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]TemplateRecord, 0)
	for rows.Next() {
		rec, recErr := scanTemplateRow(rows)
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

func (s *PGTemplateStore) UpdateConfig(ctx context.Context, tenantID, id string, expectedRev int64, name string, cfg TemplateConfig, actor string, now time.Time) (TemplateRecord, *Error) {
	if s == nil || s.db == nil {
		return TemplateRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	fields, states, edges, gates, acceptances, linkage, err := encodeTemplateConfigJSON(cfg)
	if err != nil {
		return TemplateRecord{}, ErrInternal()
	}
	query := `UPDATE collab.template SET
		name = $1::text, fields_json = $2::jsonb, states_json = $3::jsonb,
		edges_json = $4::jsonb, gates_json = $5::jsonb, acceptances_json = $6::jsonb,
		story_state_linkage_json = $7::jsonb,
		rev = rev + 1, updated_by = $8::uuid, updated_at = $9::timestamptz
	WHERE tenant_id = $10::uuid AND id = $11::uuid AND rev = $12 AND state = 'draft'
	RETURNING ` + templateColumns
	row := s.db.QueryRow(ctx, query, name, fields, states, edges, gates, acceptances, linkage, actor, now.UTC(), tenantID, id, expectedRev)
	rec, recErr := scanTemplateRow(row)
	if recErr == nil {
		return rec, nil
	}
	if recErr.Code != CodeNotFound {
		return TemplateRecord{}, recErr
	}
	current, getErr := s.GetByID(ctx, id)
	if getErr != nil {
		return TemplateRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return TemplateRecord{}, ErrNotFound()
	}
	if current.State != TemplateVersionDraft {
		return TemplateRecord{}, invalidTemplateStateError(current.State, "modified")
	}
	return TemplateRecord{}, ErrRevConflict("")
}

func updateTemplateStatePG(ctx context.Context, q PGExecutor, tenantID, id string, expectedRev int64, fromState, toState, actor string, now time.Time) (TemplateRecord, *Error) {
	if !ValidUUID(id) {
		return TemplateRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `UPDATE collab.template SET state = $1::text, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
	WHERE tenant_id = $4::uuid AND id = $5::uuid AND rev = $6 AND state = $7::text
	RETURNING ` + templateColumns
	row := q.QueryRow(ctx, query, toState, actor, now.UTC(), tenantID, id, expectedRev, fromState)
	rec, recErr := scanTemplateRow(row)
	if recErr == nil {
		return rec, nil
	}
	if recErr.Code != CodeNotFound {
		return TemplateRecord{}, recErr
	}
	current, getErr := scanTemplateRow(q.QueryRow(ctx, `SELECT `+templateColumns+` FROM collab.template WHERE id = $1::uuid`, id))
	if getErr != nil {
		return TemplateRecord{}, getErr
	}
	if current.Scope.TenantID != tenantID {
		return TemplateRecord{}, ErrNotFound()
	}
	if current.State != fromState {
		return TemplateRecord{}, ErrInvalidEdge(fmt.Sprintf("template is in state %q, not %q", current.State, fromState))
	}
	return TemplateRecord{}, ErrRevConflict("")
}

func (s *PGTemplateStore) UpdateState(ctx context.Context, tenantID, id string, expectedRev int64, fromState, toState, actor string, now time.Time) (TemplateRecord, *Error) {
	if s == nil || s.db == nil {
		return TemplateRecord{}, ErrInternal()
	}
	return updateTemplateStatePG(ctx, s.db, tenantID, id, expectedRev, fromState, toState, actor, now)
}

func (s *PGTemplateStore) SeedDefaultWorkflowTemplate(ctx context.Context, scope Scope, actor string, now time.Time) (TemplateRecord, bool, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return TemplateRecord{}, false, ErrInternal()
	}
	if err := scope.Validate(); err != nil {
		return TemplateRecord{}, false, err
	}
	actor = strings.ToLower(strings.TrimSpace(actor))
	if !ValidUUID(actor) {
		return TemplateRecord{}, false, ErrInvalidField("actor", "actor must be a canonical UUID")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	cfg := DefaultWorkflowTemplateConfig()
	if verr := cfg.Validate(); verr != nil {
		return TemplateRecord{}, false, verr
	}
	lockKey := "collab.template.default:" + scope.TenantID + ":" + string(scope.Kind) + ":" + scope.ScopeKey()
	for attempt := 0; attempt < 8; attempt++ {
		active, created, retry, seedErr := s.seedDefaultWorkflowTemplateAttempt(ctx, scope, actor, now, cfg, lockKey)
		if seedErr != nil {
			return TemplateRecord{}, false, seedErr
		}
		if !retry {
			return active, created, nil
		}
		select {
		case <-ctx.Done():
			return TemplateRecord{}, false, ErrInternal()
		case <-time.After(time.Duration(attempt+1) * 5 * time.Millisecond):
		}
	}
	return TemplateRecord{}, false, ErrRevConflict("concurrent default template seeding did not settle; retry")
}

func (s *PGTemplateStore) seedDefaultWorkflowTemplateAttempt(ctx context.Context, scope Scope, actor string, now time.Time, cfg TemplateConfig, lockKey string) (TemplateRecord, bool, bool, *Error) {
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return TemplateRecord{}, false, false, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, lockKey); err != nil {
		return TemplateRecord{}, false, false, ErrInternal()
	}
	rows, err := tx.Query(ctx, `SELECT `+templateColumns+` FROM collab.template
		WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid
			AND type = $4::text AND state = $5::text
		ORDER BY version DESC, id::text ASC`,
		scope.TenantID, string(scope.Kind), scope.ScopeKey(), DefaultWorkflowTemplateType, TemplateVersionActive)
	if err != nil {
		return TemplateRecord{}, false, false, ErrInternal()
	}
	var existing *TemplateRecord
	for rows.Next() {
		rec, scanErr := scanTemplateRow(rows)
		if scanErr != nil {
			rows.Close()
			return TemplateRecord{}, false, false, ErrInternal()
		}
		if existing == nil {
			cp := rec
			existing = &cp
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return TemplateRecord{}, false, false, ErrInternal()
	}
	rows.Close()
	if existing != nil {
		if err := tx.Commit(ctx); err != nil {
			return TemplateRecord{}, false, false, ErrInternal()
		}
		return cloneTemplateRecord(*existing), false, false, nil
	}
	draft := TemplateRecord{
		Scope: scope,
		Type:  DefaultWorkflowTemplateType,
		Name:  DefaultWorkflowTemplateName,
		State: TemplateVersionDraft,
	}
	draft.ApplyTemplateConfig(cfg)
	created, rawErr := insertTemplateRecordPG(ctx, tx, draft, actor, now)
	if rawErr != nil {
		if isUniqueViolation(rawErr) {
			return TemplateRecord{}, false, true, nil
		}
		return TemplateRecord{}, false, false, ErrInternal()
	}
	active, stateErr := updateTemplateStatePG(ctx, tx, scope.TenantID, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, actor, now)
	if stateErr != nil {
		return TemplateRecord{}, false, false, stateErr
	}
	if err := tx.Commit(ctx); err != nil {
		return TemplateRecord{}, false, false, ErrInternal()
	}
	return active, true, false, nil
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
