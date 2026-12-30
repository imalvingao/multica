package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workspaceAuditRow struct {
	tenantID, workspaceID, projectID string
	category, action                 string
	actorType, actorID               string
	targetType, targetID             string
	result, reasonCode               string
	requestID, ip                    string
	metadata                         string
}

func queryWorkspaceAuditRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, requestID string) workspaceAuditRow {
	t.Helper()
	var row workspaceAuditRow
	err := pool.QueryRow(ctx, `
		SELECT COALESCE(tenant_id::text, ''), COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
		       category, action,
		       actor_type, COALESCE(actor_id::text, ''),
		       target_type, COALESCE(target_id::text, ''),
		       result, COALESCE(reason_code, ''),
		       COALESCE(request_id, ''), COALESCE(ip, ''), metadata::text
		FROM audit_event WHERE request_id = $1
	`, requestID).Scan(
		&row.tenantID, &row.workspaceID, &row.projectID,
		&row.category, &row.action,
		&row.actorType, &row.actorID,
		&row.targetType, &row.targetID,
		&row.result, &row.reasonCode,
		&row.requestID, &row.ip, &row.metadata,
	)
	if err != nil {
		t.Fatalf("load audit_event request_id=%s: %v", requestID, err)
	}
	return row
}

func uniqueAuditRequestID(prefix string) string {
	return fmt.Sprintf("workspace-audit-%s-%d", prefix, time.Now().UnixNano())
}

func TestRequireWorkspaceMemberAuditedRecordsDesensitizedDenial(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	pool := openPool(t)
	defer pool.Close()
	queries := db.New(pool)

	actorID := "11111111-1111-4111-8111-111111111111"
	missingWorkspaceID := "22222222-2222-4222-8222-222222222222"
	requestID := uniqueAuditRequestID("member-denial")

	router := chi.NewRouter()
	router.With(RequireWorkspaceMemberAudited(queries, pool)).Get("/api/issues/search", func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("denied request must not reach the handler")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/issues/search", nil)
	req.Header.Set("X-User-ID", actorID)
	req.Header.Set("X-Workspace-ID", missingWorkspaceID)
	req.Header.Set("X-Request-ID", requestID)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound || w.Body.String() != "{\"error\":\"workspace not found\"}\n" {
		t.Fatalf("response = %d %q, want generic 404", w.Code, w.Body.String())
	}
	gotRequestID := w.Header().Get("X-Request-ID")
	if gotRequestID == "" || gotRequestID == requestID {
		t.Fatalf("response X-Request-ID = %q, want server-generated ID that ignores client header %q", gotRequestID, requestID)
	}
	requestID = gotRequestID

	row := queryWorkspaceAuditRow(t, context.Background(), pool, requestID)
	if row.tenantID != "" || row.workspaceID != "" || row.projectID != "" || row.targetID != "" {
		t.Fatalf("audit leaked target scope: tenant=%q workspace=%q project=%q target=%q", row.tenantID, row.workspaceID, row.projectID, row.targetID)
	}
	if row.category != audit.CategoryAuth || row.action != WorkspaceAccessDeniedAction || row.targetType != "workspace_access" {
		t.Fatalf("audit category/action/target = %s/%s/%s", row.category, row.action, row.targetType)
	}
	if row.actorType != audit.ActorUser || row.actorID != actorID || row.result != audit.ResultDenied {
		t.Fatalf("audit actor/result = %s/%s/%s, want user/%s/denied", row.actorType, row.actorID, row.result, actorID)
	}
	if row.reasonCode != "workspace_not_found" || row.ip == "" {
		t.Fatalf("audit reason/ip = %q/%q, want workspace_not_found and non-empty ip", row.reasonCode, row.ip)
	}

	var meta map[string]any
	if err := json.Unmarshal([]byte(row.metadata), &meta); err != nil {
		t.Fatalf("decode metadata %q: %v", row.metadata, err)
	}
	if meta["method"] != http.MethodGet || meta["path"] != "/api/issues/search" {
		t.Fatalf("metadata = %v, want method GET and route template /api/issues/search", meta)
	}
	for _, leaked := range []string{missingWorkspaceID, actorID} {
		if strings.Contains(row.metadata, leaked) {
			t.Fatalf("metadata leaked %q: %s", leaked, row.metadata)
		}
	}
}

func TestRequireWorkspaceRoleFromURLAuditedRecordsRoleDenial(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	pool := openPool(t)
	defer pool.Close()
	queries := db.New(pool)
	ctx := context.Background()

	slug := fmt.Sprintf("mw-audit-role-%d", time.Now().UnixNano())
	email := slug + "@example.com"
	_, _ = pool.Exec(ctx, testutil.DeleteWorkspaceBySlug, slug)
	_, _ = pool.Exec(ctx, testutil.DeleteUserByEmail, email)

	var workspaceID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ($1, $2, '', 'MWA') RETURNING id
	`, "Middleware Audit Role", slug).Scan(&workspaceID); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	defer pool.Exec(ctx, testutil.DeleteWorkspaceBySlug, slug)

	var userID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('Middleware Audit Member', $1) RETURNING id
	`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	defer pool.Exec(ctx, testutil.DeleteUserByID, userID)

	if _, err := pool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
	`, workspaceID, userID); err != nil {
		t.Fatalf("insert member: %v", err)
	}

	clientRequestID := uniqueAuditRequestID("role-denial")
	router := chi.NewRouter()
	router.With(RequireWorkspaceRoleFromURLAudited(queries, pool, "id", "owner", "admin")).Get("/api/workspaces/{id}/members", func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("role-denied request must not reach the handler")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/"+workspaceID+"/members", nil)
	req.Header.Set("X-User-ID", userID)
	req.Header.Set("X-Request-ID", clientRequestID)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "insufficient permissions") {
		t.Fatalf("response = %d %q, want 403 insufficient permissions", w.Code, w.Body.String())
	}
	requestID := w.Header().Get("X-Request-ID")
	if requestID == "" || requestID == clientRequestID {
		t.Fatalf("response X-Request-ID = %q, want server-generated ID distinct from client %q", requestID, clientRequestID)
	}

	row := queryWorkspaceAuditRow(t, ctx, pool, requestID)
	if row.tenantID != "" || row.workspaceID != "" || row.projectID != "" || row.targetID != "" {
		t.Fatalf("audit leaked target scope: tenant=%q workspace=%q project=%q target=%q", row.tenantID, row.workspaceID, row.projectID, row.targetID)
	}
	if row.category != audit.CategoryAuth || row.action != WorkspaceAccessDeniedAction || row.result != audit.ResultDenied || row.reasonCode != "insufficient_role" {
		t.Fatalf("audit = %s/%s/%s/%s, want auth/%s/denied/insufficient_role", row.category, row.action, row.result, row.reasonCode, WorkspaceAccessDeniedAction)
	}
	if row.actorID != userID {
		t.Fatalf("audit actor = %s, want %s", row.actorID, userID)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.metadata), &meta); err != nil {
		t.Fatalf("decode metadata %q: %v", row.metadata, err)
	}
	if meta["path"] != "/api/workspaces/{id}/members" || meta["method"] != http.MethodGet || strings.Contains(row.metadata, workspaceID) {
		t.Fatalf("audit metadata = %s, want route template without workspace id", row.metadata)
	}
}

type failingAuditExecer struct{}

func (failingAuditExecer) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("audit sink unavailable")
}

func TestRequireWorkspaceMemberAuditedKeepsDenialWhenAuditFails(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	pool := openPool(t)
	defer pool.Close()
	queries := db.New(pool)

	actorID := util.MustParseUUID("33333333-3333-4333-8333-333333333333")
	handler := RequireWorkspaceMemberAudited(queries, failingAuditExecer{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("denied request must not reach the handler")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/docs/search", nil)
	req.Header.Set("X-User-ID", util.UUIDToString(actorID))
	req.Header.Set("X-Workspace-ID", "44444444-4444-4444-8444-444444444444")
	req.Header.Set("X-Request-ID", uniqueAuditRequestID("audit-failure"))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound || w.Body.String() != "{\"error\":\"workspace not found\"}\n" {
		t.Fatalf("response = %d %q, want generic 404 even when audit fails", w.Code, w.Body.String())
	}
}
