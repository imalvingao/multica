// Package audit writes and reads immutable security audit events.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Execer is satisfied by *pgxpool.Pool, pgx.Tx and the handler's DB executor.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// Queryer is satisfied by *pgxpool.Pool and pgx.Tx.
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Categories used across the product.
const (
	CategoryAuth           = "auth"
	CategoryTenant         = "tenant"
	CategoryMember         = "member"
	CategoryWorkspace      = "workspace"
	CategoryProject        = "project"
	CategoryAgent          = "agent"
	CategoryVerification   = "verification"
	CategoryOffboarding    = "offboarding"
	CategoryPlatform       = "platform"
	CategoryPlatformAccess = "platform_access"
	CategoryModelAPI       = "model_api"
)

// Actor types.
const (
	ActorUser          = "user"
	ActorAgent         = "agent"
	ActorSystem        = "system"
	ActorPlatformAdmin = "platform_admin"
)

// Results.
const (
	ResultSuccess = "success"
	ResultDenied  = "denied"
	ResultFailure = "failure"
)

// Event is one audit row. Empty UUID strings are stored as NULL.
type Event struct {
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
	Metadata    map[string]any
	RequestID   string
	IP          string
}

// Record inserts one event. It must run in the same transaction as the mutation
// for security-relevant operations so a failed audit rolls the mutation back.
func Record(ctx context.Context, db Execer, ev Event) error {
	if ev.Category == "" || ev.Action == "" || ev.ActorType == "" || ev.TargetType == "" {
		return fmt.Errorf("audit: category, action, actor_type and target_type are required")
	}
	if ev.Result == "" {
		ev.Result = ResultSuccess
	}
	meta := ev.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("audit: marshal metadata: %w", err)
	}
	occurredAt := ev.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	_, err = db.Exec(ctx, `
		INSERT INTO audit_event (
			occurred_at, tenant_id, workspace_id, project_id, category, action,
			actor_type, actor_id, target_type, target_id, result, reason_code,
			metadata, request_id, ip
		) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8::uuid, $9, $10::uuid, $11, $12, $13::jsonb, $14, $15)
	`, occurredAt, nullUUID(ev.TenantID), nullUUID(ev.WorkspaceID), nullUUID(ev.ProjectID),
		ev.Category, ev.Action, ev.ActorType, nullUUID(ev.ActorID), ev.TargetType, nullUUID(ev.TargetID),
		ev.Result, nullString(ev.ReasonCode), string(metaJSON), nullString(ev.RequestID), nullString(ev.IP))
	if err != nil {
		return fmt.Errorf("audit: insert %s/%s: %w", ev.Category, ev.Action, err)
	}
	return nil
}

// Row is an audit event read back for the query APIs.
type Row struct {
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

// Filter narrows audit queries.
type Filter struct {
	TenantID              string
	Category              string
	Action                string
	ActionLike            string
	From                  time.Time
	To                    time.Time
	ExcludePlatformAccess bool
	ExcludeCategories     []string
}

// List returns matching audit events ordered most-recent first.
func List(ctx context.Context, q Queryer, f Filter) ([]Row, error) {
	var sb strings.Builder
	args := []any{}
	add := func(cond string, arg any) {
		args = append(args, arg)
		fmt.Fprintf(&sb, " AND "+cond, len(args))
	}
	sb.WriteString("SELECT id::text, occurred_at, COALESCE(tenant_id::text,''), COALESCE(workspace_id::text,''), COALESCE(project_id::text,''), category, action, actor_type, COALESCE(actor_id::text,''), target_type, COALESCE(target_id::text,''), result, COALESCE(reason_code,''), metadata, COALESCE(request_id,''), COALESCE(ip,'') FROM audit_event WHERE true")
	if f.TenantID != "" {
		add("tenant_id = $%d::uuid", f.TenantID)
	}
	if f.Category != "" {
		add("category = $%d", f.Category)
	}
	if f.Action != "" {
		add("action = $%d", f.Action)
	}
	if f.ActionLike != "" {
		add("action LIKE $%d", f.ActionLike)
	}
	if !f.From.IsZero() {
		add("occurred_at >= $%d", f.From)
	}
	if !f.To.IsZero() {
		add("occurred_at <= $%d", f.To)
	}
	if f.ExcludePlatformAccess {
		add("category <> $%d", CategoryPlatformAccess)
	}
	for _, cat := range f.ExcludeCategories {
		add("category <> $%d", cat)
	}
	sb.WriteString(" ORDER BY occurred_at DESC, id DESC LIMIT 500")
	rows, err := q.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		var r Row
		var occurredAt time.Time
		var metaRaw []byte
		if err := rows.Scan(&r.ID, &occurredAt, &r.TenantID, &r.WorkspaceID, &r.ProjectID, &r.Category, &r.Action, &r.ActorType, &r.ActorID, &r.TargetType, &r.TargetID, &r.Result, &r.ReasonCode, &metaRaw, &r.RequestID, &r.IP); err != nil {
			return nil, err
		}
		r.OccurredAt = occurredAt.UTC().Format(time.RFC3339Nano)
		r.Metadata = map[string]any{}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &r.Metadata)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
