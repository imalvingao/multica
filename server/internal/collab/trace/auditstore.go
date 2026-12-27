package trace

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// AuditEntry is one audit record returned by GET /audit and GET /audit/export.
type AuditEntry struct {
	ID          string         `json:"id"`
	OccurredAt  string         `json:"occurred_at"`
	TenantID    string         `json:"tenant_id,omitempty"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
	ProjectID   string         `json:"project_id,omitempty"`
	Category    string         `json:"category"`
	Action      string         `json:"action"`
	ActorType   string         `json:"actor_type"`
	ActorID     string         `json:"actor_id,omitempty"`
	TargetType  string         `json:"target_type"`
	TargetID    string         `json:"target_id,omitempty"`
	Result      string         `json:"result"`
	ReasonCode  string         `json:"reason_code,omitempty"`
	Metadata    map[string]any `json:"metadata"`
	RequestID   string         `json:"request_id,omitempty"`
	IP          string         `json:"ip,omitempty"`
}

// AuditFilter narrows audit queries. Scope is an optional containment filter
// (tenant -> all rows in tenant, workspace -> rows with that workspace,
// project -> rows with that workspace and project).
type AuditFilter struct {
	TenantID     string
	Scope        *collabv1.Scope
	Category     string
	Action       string
	ActionPrefix string
	ActorType    string
	ActorID      string
	TargetType   string
	TargetID     string
	Result       string
	ReasonCode   string
	From         time.Time
	To           time.Time
}

// AuditQuery reads the immutable audit log. Implementations return entries
// ordered most-recent first; the boolean reports whether another match exists.
type AuditQuery interface {
	ListAudit(ctx context.Context, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool, error)
}

// MemoryAuditLog is an in-memory audit sink and query implementation for
// tests and contract harnesses. It implements collabv1.AuditSink so the same
// instance can capture authorizer denials and serve GET /audit.
type MemoryAuditLog struct {
	mu      sync.Mutex
	entries []AuditEntry
	Now     func() time.Time
}

// NewMemoryAuditLog returns an empty audit log.
func NewMemoryAuditLog() *MemoryAuditLog { return &MemoryAuditLog{} }

func (s *MemoryAuditLog) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Record captures one desensitized audit record.
func (s *MemoryAuditLog) Record(_ context.Context, rec collabv1.AuditRecord) {
	occurredAt := rec.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = s.now()
	}
	metadata := map[string]any{}
	for k, v := range rec.Metadata {
		metadata[k] = v
	}
	s.mu.Lock()
	s.entries = append(s.entries, AuditEntry{
		ID:          uuid.NewString(),
		OccurredAt:  formatTime(occurredAt),
		TenantID:    rec.TenantID,
		WorkspaceID: rec.WorkspaceID,
		ProjectID:   rec.ProjectID,
		Category:    rec.Category,
		Action:      rec.Action,
		ActorType:   rec.ActorType,
		ActorID:     rec.ActorID,
		TargetType:  rec.TargetType,
		TargetID:    rec.TargetID,
		Result:      rec.Result,
		ReasonCode:  rec.ReasonCode,
		Metadata:    metadata,
		RequestID:   rec.RequestID,
		IP:          rec.IP,
	})
	s.mu.Unlock()
}

// Entries returns a copy of all recorded audit entries for assertions.
func (s *MemoryAuditLog) Entries() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEntry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Reset clears all entries.
func (s *MemoryAuditLog) Reset() {
	s.mu.Lock()
	s.entries = nil
	s.mu.Unlock()
}

// ListAudit filters and pages audit entries most-recent first.
func (s *MemoryAuditLog) ListAudit(_ context.Context, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool, error) {
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	s.mu.Lock()
	candidates := make([]AuditEntry, len(s.entries))
	copy(candidates, s.entries)
	s.mu.Unlock()

	matched := make([]AuditEntry, 0, len(candidates))
	for _, entry := range candidates {
		if !matchAuditFilter(entry, filter) {
			continue
		}
		at, err := parseTime(entry.OccurredAt)
		if err != nil {
			continue
		}
		if !compareDescCursor(at, entry.ID, afterKey, afterID) {
			continue
		}
		matched = append(matched, entry)
	}
	sort.Slice(matched, func(i, j int) bool {
		ti, _ := parseTime(matched[i].OccurredAt)
		tj, _ := parseTime(matched[j].OccurredAt)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return matched[i].ID > matched[j].ID
	})
	hasMore := len(matched) > limit
	if hasMore {
		matched = matched[:limit]
	}
	return matched, hasMore, nil
}

func matchAuditFilter(entry AuditEntry, filter AuditFilter) bool {
	tenantID := filter.TenantID
	if filter.Scope != nil {
		if tenantID == "" {
			tenantID = filter.Scope.TenantID
		}
		if entry.TenantID != filter.Scope.TenantID {
			return false
		}
		switch filter.Scope.Kind {
		case collabv1.ScopeKindTenant:
		case collabv1.ScopeKindWorkspace:
			if entry.WorkspaceID != filter.Scope.WorkspaceID {
				return false
			}
		case collabv1.ScopeKindProject:
			if entry.WorkspaceID != filter.Scope.WorkspaceID || entry.ProjectID != filter.Scope.ProjectID {
				return false
			}
		default:
			return false
		}
	}
	if tenantID != "" && entry.TenantID != tenantID {
		return false
	}
	if filter.Category != "" && entry.Category != filter.Category {
		return false
	}
	if filter.Action != "" && entry.Action != filter.Action {
		return false
	}
	if filter.ActionPrefix != "" && !strings.HasPrefix(entry.Action, filter.ActionPrefix) {
		return false
	}
	if filter.ActorType != "" && entry.ActorType != filter.ActorType {
		return false
	}
	if filter.ActorID != "" && entry.ActorID != filter.ActorID {
		return false
	}
	if filter.TargetType != "" && entry.TargetType != filter.TargetType {
		return false
	}
	if filter.TargetID != "" && entry.TargetID != filter.TargetID {
		return false
	}
	if filter.Result != "" && entry.Result != filter.Result {
		return false
	}
	if filter.ReasonCode != "" && entry.ReasonCode != filter.ReasonCode {
		return false
	}
	at, err := parseTime(entry.OccurredAt)
	if err != nil {
		return false
	}
	if !filter.From.IsZero() && at.Before(filter.From.UTC()) {
		return false
	}
	if !filter.To.IsZero() && at.After(filter.To.UTC()) {
		return false
	}
	return true
}

// PGAuditQuery reads audit_event directly so the endpoint can page and filter
// by scope without modifying the upstream audit package.
type PGAuditQuery struct {
	DB DBQuerier
}

// NewPGAuditQuery returns a PostgreSQL audit query.
func NewPGAuditQuery(db DBQuerier) *PGAuditQuery { return &PGAuditQuery{DB: db} }

// ListAudit queries audit_event ordered most-recent first.
func (s *PGAuditQuery) ListAudit(ctx context.Context, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool, error) {
	if s == nil || s.DB == nil {
		return nil, false, fmt.Errorf("audit query database is required")
	}
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	if filter.TenantID == "" && filter.Scope != nil {
		filter.TenantID = filter.Scope.TenantID
	}
	if filter.TenantID == "" {
		return nil, false, fmt.Errorf("tenant_id is required")
	}
	var sb strings.Builder
	args := make([]any, 0, 16)
	add := func(cond string, value any) {
		args = append(args, value)
		fmt.Fprintf(&sb, " AND "+cond, len(args))
	}
	sb.WriteString(`SELECT id::text, occurred_at, COALESCE(tenant_id::text, ''), COALESCE(workspace_id::text, ''),
		COALESCE(project_id::text, ''), category, action, actor_type, COALESCE(actor_id::text, ''),
		target_type, COALESCE(target_id::text, ''), result, COALESCE(reason_code, ''),
		COALESCE(metadata, '{}'::jsonb)::text, COALESCE(request_id, ''), COALESCE(ip, '')
		FROM audit_event WHERE true`)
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
	if filter.Category != "" {
		add("category = $%d", filter.Category)
	}
	if filter.Action != "" {
		add("action = $%d", filter.Action)
	}
	if filter.ActionPrefix != "" {
		add("action LIKE $%d", filter.ActionPrefix+"%")
	}
	if filter.ActorType != "" {
		add("actor_type = $%d", filter.ActorType)
	}
	if filter.ActorID != "" {
		add("actor_id = $%d::uuid", filter.ActorID)
	}
	if filter.TargetType != "" {
		add("target_type = $%d", filter.TargetType)
	}
	if filter.TargetID != "" {
		add("target_id = $%d::uuid", filter.TargetID)
	}
	if filter.Result != "" {
		add("result = $%d", filter.Result)
	}
	if filter.ReasonCode != "" {
		add("reason_code = $%d", filter.ReasonCode)
	}
	if !filter.From.IsZero() {
		add("occurred_at >= $%d", filter.From.UTC())
	}
	if !filter.To.IsZero() {
		add("occurred_at <= $%d", filter.To.UTC())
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
		sb.WriteString(fmt.Sprintf(" AND (occurred_at, id) < ($%d, $%d::uuid)", timeArg, idArg))
	}
	limitArg := len(args) + 1
	args = append(args, limit+1)
	sb.WriteString(fmt.Sprintf(" ORDER BY occurred_at DESC, id DESC LIMIT $%d", limitArg))
	rows, err := s.DB.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, false, fmt.Errorf("list audit: %w", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0, limit)
	for rows.Next() {
		var (
			entry      AuditEntry
			occurredAt time.Time
			metaRaw    string
		)
		if err := rows.Scan(&entry.ID, &occurredAt, &entry.TenantID, &entry.WorkspaceID, &entry.ProjectID,
			&entry.Category, &entry.Action, &entry.ActorType, &entry.ActorID,
			&entry.TargetType, &entry.TargetID, &entry.Result, &entry.ReasonCode,
			&metaRaw, &entry.RequestID, &entry.IP); err != nil {
			return nil, false, fmt.Errorf("scan audit: %w", err)
		}
		entry.OccurredAt = formatTime(occurredAt)
		entry.Metadata = map[string]any{}
		if metaRaw != "" {
			if err := json.Unmarshal([]byte(metaRaw), &entry.Metadata); err != nil {
				return nil, false, fmt.Errorf("decode audit metadata: %w", err)
			}
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate audit: %w", err)
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}
