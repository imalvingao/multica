package trace

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

var (
	// ErrRelationConflict reports an existing open edge with the same kind and
	// endpoints (collab.relation_open_edge_idx).
	ErrRelationConflict = errors.New("open relation already exists for this edge")
	// ErrRelationNotFound reports a missing relation or an already closed one.
	ErrRelationNotFound = errors.New("relation not found")
	// ErrInvalidRelation reports invalid relation input.
	ErrInvalidRelation = errors.New("invalid relation")
)

// Relation is a typed, time-bounded edge stored in collab.relation. Relations
// are explicit extension data only: no automatic semantic extraction, DAG
// validation, or inference is performed from events.
type Relation struct {
	ID        string         `json:"id"`
	TenantID  string         `json:"tenant_id"`
	Scope     collabv1.Scope `json:"scope"`
	SrcKind   string         `json:"src_kind"`
	SrcID     string         `json:"src_id"`
	DstKind   string         `json:"dst_kind"`
	DstID     string         `json:"dst_id"`
	Kind      string         `json:"kind"`
	ValidFrom string         `json:"valid_from"`
	ValidTo   *string        `json:"valid_to,omitempty"`
	Rev       int64          `json:"rev"`
	CreatedBy string         `json:"created_by"`
}

// RelationInput creates a new explicit relation row.
type RelationInput struct {
	ID        string
	TenantID  string
	Scope     collabv1.Scope
	SrcKind   string
	SrcID     string
	DstKind   string
	DstID     string
	Kind      string
	ActorID   string
	ValidFrom time.Time
	ValidTo   *time.Time
}

// RelationFilter narrows relation queries. Scope is an optional containment
// filter. When At is non-zero only relations whose validity window covers At
// are returned.
type RelationFilter struct {
	TenantID  string
	Scope     *collabv1.Scope
	SrcKind   string
	SrcID     string
	DstKind   string
	DstID     string
	Kind      string
	At        time.Time
	ValidOnly bool
}

// RelationStore is the write/query port for collab.relation.
type RelationStore interface {
	Add(ctx context.Context, input RelationInput) (Relation, error)
	Close(ctx context.Context, tenantID, id, actorID string, validTo time.Time) (Relation, error)
	List(ctx context.Context, filter RelationFilter) ([]Relation, error)
}

func validateRelationInput(in RelationInput) (RelationInput, error) {
	if !canonicalUUID(in.TenantID) {
		return in, fmt.Errorf("%w: tenant_id must be a canonical UUID", ErrInvalidRelation)
	}
	scope := in.Scope
	if scope.Kind == "" {
		scope.Kind = collabv1.ScopeKindTenant
		scope.TenantID = in.TenantID
	}
	if scope.TenantID == "" {
		scope.TenantID = in.TenantID
	}
	if err := scope.Validate(); err != nil {
		return in, fmt.Errorf("%w: scope: %s", ErrInvalidRelation, err.Message)
	}
	if scope.TenantID != in.TenantID {
		return in, fmt.Errorf("%w: scope tenant must equal tenant_id", ErrInvalidRelation)
	}
	in.Scope = scope
	in.SrcKind = strings.TrimSpace(in.SrcKind)
	in.DstKind = strings.TrimSpace(in.DstKind)
	in.Kind = strings.TrimSpace(in.Kind)
	if in.SrcKind == "" || in.DstKind == "" || in.Kind == "" {
		return in, fmt.Errorf("%w: src_kind, dst_kind and kind are required", ErrInvalidRelation)
	}
	if !canonicalUUID(in.SrcID) || !canonicalUUID(in.DstID) {
		return in, fmt.Errorf("%w: src_id and dst_id must be canonical UUIDs", ErrInvalidRelation)
	}
	if in.SrcKind == in.DstKind && in.SrcID == in.DstID {
		return in, fmt.Errorf("%w: self relation is not allowed", ErrInvalidRelation)
	}
	if in.ActorID == "" {
		return in, fmt.Errorf("%w: actor_id is required", ErrInvalidRelation)
	}
	if !canonicalUUID(in.ActorID) {
		return in, fmt.Errorf("%w: actor_id must be a canonical UUID", ErrInvalidRelation)
	}
	if in.ValidFrom.IsZero() {
		in.ValidFrom = time.Now().UTC()
	} else {
		in.ValidFrom = in.ValidFrom.UTC()
	}
	if in.ValidTo != nil {
		v := in.ValidTo.UTC()
		if !v.After(in.ValidFrom) {
			return in, fmt.Errorf("%w: valid_to must be after valid_from", ErrInvalidRelation)
		}
		in.ValidTo = &v
	}
	if strings.TrimSpace(in.ID) == "" {
		in.ID = uuid.NewString()
	} else if !canonicalUUID(in.ID) {
		return in, fmt.Errorf("%w: id must be a canonical UUID", ErrInvalidRelation)
	}
	return in, nil
}

func relationFromInput(in RelationInput, rev int64, createdBy string) Relation {
	rel := Relation{
		ID:        in.ID,
		TenantID:  in.TenantID,
		Scope:     in.Scope,
		SrcKind:   in.SrcKind,
		SrcID:     in.SrcID,
		DstKind:   in.DstKind,
		DstID:     in.DstID,
		Kind:      in.Kind,
		ValidFrom: formatTime(in.ValidFrom),
		Rev:       rev,
		CreatedBy: createdBy,
	}
	if in.ValidTo != nil {
		v := formatTime(*in.ValidTo)
		rel.ValidTo = &v
	}
	return rel
}

func relationValidAt(rel Relation, at time.Time) bool {
	from, err := parseTime(rel.ValidFrom)
	if err != nil {
		return false
	}
	if at.Before(from) {
		return false
	}
	if rel.ValidTo != nil {
		to, err := parseTime(*rel.ValidTo)
		if err != nil {
			return false
		}
		if !at.Before(to) {
			return false
		}
	}
	return true
}

func relationMatchesFilter(rel Relation, filter RelationFilter) bool {
	if filter.TenantID != "" && rel.TenantID != filter.TenantID {
		return false
	}
	if !scopeContainsEvent(filter.Scope, rel.Scope) {
		return false
	}
	if filter.SrcKind != "" && rel.SrcKind != filter.SrcKind {
		return false
	}
	if filter.SrcID != "" && rel.SrcID != filter.SrcID {
		return false
	}
	if filter.DstKind != "" && rel.DstKind != filter.DstKind {
		return false
	}
	if filter.DstID != "" && rel.DstID != filter.DstID {
		return false
	}
	if filter.Kind != "" && rel.Kind != filter.Kind {
		return false
	}
	if !filter.At.IsZero() && !relationValidAt(rel, filter.At.UTC()) {
		return false
	}
	if filter.ValidOnly && rel.ValidTo != nil {
		return false
	}
	return true
}

// MemoryRelationStore is an in-memory RelationStore.
type MemoryRelationStore struct {
	mu        sync.Mutex
	relations []Relation
}

// NewMemoryRelationStore returns an empty relation store.
func NewMemoryRelationStore() *MemoryRelationStore { return &MemoryRelationStore{} }

// Add writes one explicit relation. A second open edge with the same endpoints
// and kind is rejected; closing the open edge first makes a new one writable.
func (s *MemoryRelationStore) Add(_ context.Context, input RelationInput) (Relation, error) {
	in, err := validateRelationInput(input)
	if err != nil {
		return Relation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.relations {
		if existing.TenantID == in.TenantID && existing.SrcKind == in.SrcKind && existing.SrcID == in.SrcID &&
			existing.DstKind == in.DstKind && existing.DstID == in.DstID && existing.Kind == in.Kind && existing.ValidTo == nil {
			return Relation{}, ErrRelationConflict
		}
		if existing.ID == in.ID && existing.TenantID == in.TenantID {
			return Relation{}, ErrRelationConflict
		}
	}
	rel := relationFromInput(in, 1, in.ActorID)
	s.relations = append(s.relations, rel)
	return rel, nil
}

// Close sets valid_to on an open relation.
func (s *MemoryRelationStore) Close(_ context.Context, tenantID, id, actorID string, validTo time.Time) (Relation, error) {
	if !canonicalUUID(tenantID) || !canonicalUUID(id) || !canonicalUUID(actorID) {
		return Relation{}, fmt.Errorf("%w: tenant_id, id and actor_id must be canonical UUIDs", ErrInvalidRelation)
	}
	if validTo.IsZero() {
		validTo = time.Now().UTC()
	} else {
		validTo = validTo.UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.relations {
		rel := &s.relations[i]
		if rel.TenantID != tenantID || rel.ID != id || rel.ValidTo != nil {
			continue
		}
		from, err := parseTime(rel.ValidFrom)
		if err != nil || !validTo.After(from) {
			return Relation{}, fmt.Errorf("%w: valid_to must be after valid_from", ErrInvalidRelation)
		}
		value := formatTime(validTo)
		rel.ValidTo = &value
		rel.Rev++
		return *rel, nil
	}
	return Relation{}, ErrRelationNotFound
}

// List returns matching relations ordered by valid_from, id.
func (s *MemoryRelationStore) List(_ context.Context, filter RelationFilter) ([]Relation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Relation, 0, len(s.relations))
	for _, rel := range s.relations {
		if relationMatchesFilter(rel, filter) {
			out = append(out, rel)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ValidFrom != out[j].ValidFrom {
			return out[i].ValidFrom < out[j].ValidFrom
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// PGRelationStore persists explicit relations in collab.relation.
type PGRelationStore struct {
	DB  DBQuerier
	Now func() time.Time
}

// NewPGRelationStore returns a PostgreSQL relation store.
func NewPGRelationStore(db DBQuerier) *PGRelationStore {
	return &PGRelationStore{DB: db}
}

func (s *PGRelationStore) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Add inserts one relation row.
func (s *PGRelationStore) Add(ctx context.Context, input RelationInput) (Relation, error) {
	if s == nil || s.DB == nil {
		return Relation{}, fmt.Errorf("relation store database is required")
	}
	in, err := validateRelationInput(input)
	if err != nil {
		return Relation{}, err
	}
	now := s.now()
	var workspaceID, projectID, validTo any
	if in.Scope.WorkspaceID != "" {
		workspaceID = in.Scope.WorkspaceID
	}
	if in.Scope.ProjectID != "" {
		projectID = in.Scope.ProjectID
	}
	if in.ValidTo != nil {
		validTo = *in.ValidTo
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO collab.relation (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			src_kind, src_id, dst_kind, dst_id, kind, valid_from, valid_to
		) VALUES (
			$1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid,
			1, $7::uuid, $7::uuid, $8, $8,
			$9, $10::uuid, $11, $12::uuid, $13, $14, $15
		)
	`, in.ID, in.TenantID, string(in.Scope.Kind), workspaceID, projectID, in.Scope.ScopeKey(),
		in.ActorID, now, in.SrcKind, in.SrcID, in.DstKind, in.DstID, in.Kind, in.ValidFrom, validTo)
	if err != nil {
		if isUniqueViolation(err) {
			return Relation{}, ErrRelationConflict
		}
		return Relation{}, fmt.Errorf("insert relation: %w", err)
	}
	return relationFromInput(in, 1, in.ActorID), nil
}

// Close sets valid_to on an open relation.
func (s *PGRelationStore) Close(ctx context.Context, tenantID, id, actorID string, validTo time.Time) (Relation, error) {
	if s == nil || s.DB == nil {
		return Relation{}, fmt.Errorf("relation store database is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(id) || !canonicalUUID(actorID) {
		return Relation{}, fmt.Errorf("%w: tenant_id, id and actor_id must be canonical UUIDs", ErrInvalidRelation)
	}
	if validTo.IsZero() {
		validTo = s.now()
	} else {
		validTo = validTo.UTC()
	}
	row := s.DB.QueryRow(ctx, `
		UPDATE collab.relation
		   SET valid_to = $3, rev = rev + 1, updated_by = $4::uuid, updated_at = $5
		 WHERE tenant_id = $1::uuid AND id = $2::uuid AND valid_to IS NULL
		RETURNING id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		          COALESCE(project_id::text, ''), src_kind, src_id::text, dst_kind, dst_id::text,
		          kind, valid_from, valid_to, rev, created_by::text
	`, tenantID, id, validTo, actorID, s.now())
	rel, err := scanRelation(row)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return Relation{}, err
		}
		if strings.Contains(err.Error(), "no rows") {
			return Relation{}, ErrRelationNotFound
		}
		return Relation{}, fmt.Errorf("close relation: %w", err)
	}
	from, parseErr := parseTime(rel.ValidFrom)
	if parseErr != nil || rel.ValidTo == nil {
		return Relation{}, fmt.Errorf("%w: invalid stored relation window", ErrInvalidRelation)
	}
	to, parseErr := parseTime(*rel.ValidTo)
	if parseErr != nil || !to.After(from) {
		return Relation{}, fmt.Errorf("%w: valid_to must be after valid_from", ErrInvalidRelation)
	}
	return rel, nil
}

// List queries collab.relation with filters and scope containment.
func (s *PGRelationStore) List(ctx context.Context, filter RelationFilter) ([]Relation, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("relation store database is required")
	}
	if filter.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	var sb strings.Builder
	args := make([]any, 0, 12)
	add := func(cond string, value any) {
		args = append(args, value)
		fmt.Fprintf(&sb, " AND "+cond, len(args))
	}
	sb.WriteString(`SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''),
		COALESCE(project_id::text, ''), src_kind, src_id::text, dst_kind, dst_id::text,
		kind, valid_from, valid_to, rev, created_by::text
		FROM collab.relation WHERE true`)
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
			return nil, fmt.Errorf("invalid filter scope")
		}
	}
	if filter.SrcKind != "" {
		add("src_kind = $%d", filter.SrcKind)
	}
	if filter.SrcID != "" {
		add("src_id = $%d::uuid", filter.SrcID)
	}
	if filter.DstKind != "" {
		add("dst_kind = $%d", filter.DstKind)
	}
	if filter.DstID != "" {
		add("dst_id = $%d::uuid", filter.DstID)
	}
	if filter.Kind != "" {
		add("kind = $%d", filter.Kind)
	}
	if !filter.At.IsZero() {
		at := filter.At.UTC()
		atArg := len(args) + 1
		args = append(args, at)
		sb.WriteString(fmt.Sprintf(" AND valid_from <= $%d AND (valid_to IS NULL OR valid_to > $%d)", atArg, atArg))
	}
	if filter.ValidOnly {
		sb.WriteString(" AND valid_to IS NULL")
	}
	sb.WriteString(" ORDER BY valid_from ASC, id ASC")
	rows, err := s.DB.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("list relations: %w", err)
	}
	defer rows.Close()
	out := make([]Relation, 0)
	for rows.Next() {
		rel, err := scanRelation(rows)
		if err != nil {
			return nil, fmt.Errorf("scan relation: %w", err)
		}
		out = append(out, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate relations: %w", err)
	}
	return out, nil
}

func scanRelation(row rowScanner) (Relation, error) {
	var (
		rel                    Relation
		scopeKind              string
		workspaceID, projectID string
		srcID, dstID           string
		validFrom              time.Time
		validTo                *time.Time
	)
	if err := row.Scan(&rel.ID, &rel.TenantID, &scopeKind, &workspaceID, &projectID,
		&rel.SrcKind, &srcID, &rel.DstKind, &dstID, &rel.Kind, &validFrom, &validTo,
		&rel.Rev, &rel.CreatedBy); err != nil {
		return Relation{}, err
	}
	rel.Scope = collabv1.Scope{
		Kind:        collabv1.ScopeKind(scopeKind),
		TenantID:    rel.TenantID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	}
	rel.SrcID = srcID
	rel.DstID = dstID
	rel.ValidFrom = formatTime(validFrom)
	if validTo != nil {
		v := formatTime(*validTo)
		rel.ValidTo = &v
	}
	return rel, nil
}
