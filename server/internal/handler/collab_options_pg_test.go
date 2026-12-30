package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestOptionLabelResolverDirectoryVisibility(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	tenantID := dbfx.Insert(t, "tenant", testutil.Cols{
		"name": "Option directory tenant", "status": "active", "source": "platform",
	})
	wsID := dbfx.Workspace(t, "Option directory workspace", "option-dir-"+uuid.NewString()[:8], testutil.Cols{"tenant_id": tenantID})

	caller := dbfx.User(t, "Caller Carl", "caller-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, wsID, caller, "owner")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": caller, "role": "member", "status": "active",
	})
	active := dbfx.User(t, "Active Alice", "active-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, wsID, active, "member")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": active, "role": "member", "status": "active",
	})
	// Left the workspace but is still an active tenant member. Workspace/project
	// directory labels must not fall back to tenant membership.
	departed := dbfx.User(t, "Secret Departed", "departed-secret-"+uuid.NewString()+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": departed, "role": "member", "status": "active",
	})
	// A current member without a display name must not fall back to email.
	nameless := dbfx.User(t, "", "nameless-secret-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, wsID, nameless, "member")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": nameless, "role": "member", "status": "active",
	})
	// Active tenant member who is not a member of the requested workspace.
	outsider := dbfx.User(t, "Outsider Olive", "outsider-"+uuid.NewString()+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": outsider, "role": "member", "status": "active",
	})

	resolver := &optionLabelResolver{db: testPool}
	scope := collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: tenantID, WorkspaceID: wsID}
	callerIdentity := collabv1.Identity{
		TenantID: tenantID, UserID: caller, EffectiveUserID: caller, ActorType: "user", Source: "jwt",
	}
	labels, err := resolver.ResolveOptionLabels(ctx, callerIdentity, scope, "actor:user", []string{active, departed, nameless})
	if err != nil {
		t.Fatalf("ResolveOptionLabels() error = %v", err)
	}
	if len(labels) != 1 || labels[active].Label != "Active Alice" {
		t.Fatalf("workspace directory labels = %+v, want only active member name", labels)
	}
	if _, ok := labels[departed]; ok {
		t.Fatalf("departed workspace member label leaked: %+v", labels)
	}
	if _, ok := labels[nameless]; ok {
		t.Fatalf("nameless member fell back to email or empty label: %+v", labels)
	}
	for _, label := range labels {
		if strings.Contains(strings.ToLower(label.Label), "secret") || strings.Contains(label.Label, "@") {
			t.Fatalf("directory label leaked hidden name/email: %+v", label)
		}
	}

	// Active tenant membership alone does not grant workspace directory labels.
	outsiderIdentity := collabv1.Identity{
		TenantID: tenantID, UserID: outsider, EffectiveUserID: outsider, ActorType: "user", Source: "jwt",
	}
	none, err := resolver.ResolveOptionLabels(ctx, outsiderIdentity, scope, "actor:user", []string{active, outsider})
	if err != nil {
		t.Fatalf("ResolveOptionLabels() error = %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("non-workspace-member got directory labels: %+v", none)
	}

	// End-to-end options lookup: the departed member's event remains visible,
	// but their hidden name/email are neither returned nor matched by q.
	events := trace.NewMemoryEventStore()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	events.Now = func() time.Time { return now }
	if _, appendErr := events.Append(ctx, trace.EventInput{
		TenantID: tenantID,
		Scope: collabv1.Scope{
			Kind: collabv1.ScopeKindWorkspace, TenantID: tenantID, WorkspaceID: wsID,
		},
		Source:     trace.SourceDemand,
		EntityType: "requirement",
		EntityID:   uuid.NewString(),
		Type:       "demand.requirement.updated",
		Actor:      trace.UserActor(departed),
		OccurredAt: now,
		Refs:       map[string]any{},
		Payload:    map[string]any{},
	}); appendErr != nil {
		t.Fatalf("append option event: %v", appendErr)
	}
	dir := collabv1.NewMemoryDirectory()
	dir.AddTenant(collabv1.TenantRecord{ID: tenantID})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: caller, Role: "member"})
	dir.AddWorkspace(collabv1.WorkspaceRecord{ID: wsID, TenantID: tenantID})
	dir.AddWorkspaceMember(wsID, caller, "owner")
	audit := trace.NewMemoryAuditLog()
	audit.Now = func() time.Time { return now }
	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory: dir, Policies: collabv1.NewMemoryPolicyStore(), Audit: audit,
		Now: func() time.Time { return now },
	})
	svc := trace.NewService(events, trace.NewMemoryRelationStore(), audit, audit, nil)
	svc.Authorizer = rt.Authorizer()
	svc.Now = func() time.Time { return now }
	svc.OptionLabels = resolver
	trace.RegisterHandlers(rt, svc)
	doOptions := func(query string) ([]trace.OptionItem, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet,
			"/api/collab/v1/events/options?field=actor&actor_type=user&scope_kind=workspace&workspace_id="+wsID+query, nil)
		req = req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{
			CredentialType: middleware.CredentialSessionBearer, UserID: caller,
		}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("options status = %d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Items []trace.OptionItem `json:"items"`
		}
		if decodeErr := json.Unmarshal(rec.Body.Bytes(), &env); decodeErr != nil {
			t.Fatalf("decode options: %v body=%s", decodeErr, rec.Body.String())
		}
		return env.Items, rec.Body.String()
	}
	items, body := doOptions("")
	if len(items) != 1 || items[0].ID != departed || items[0].Kind != "user" {
		t.Fatalf("actor options = %+v, want departed fallback", items)
	}
	if strings.Contains(body, "Secret Departed") || strings.Contains(body, "departed-secret") || strings.Contains(body, "@") {
		t.Fatalf("options leaked hidden directory name/email: %s", body)
	}
	for _, hiddenQuery := range []string{"Secret Departed", "departed-secret", "departed-secret@"} {
		qItems, qBody := doOptions("&q=" + url.QueryEscape(hiddenQuery))
		if len(qItems) != 0 {
			t.Fatalf("q=%q matched hidden directory actor: %s", hiddenQuery, qBody)
		}
	}
}

func TestOptionLabelResolverBatchesLargeCandidateSet(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	tenant := uuid.NewString()
	ws := uuid.NewString()
	proj := uuid.NewString()
	admin := uuid.NewString()
	const total = 520

	// Seed collab requirement rows directly so the test exercises the batch
	// list path rather than per-row creation.
	_, err := testPool.Exec(ctx, `
		INSERT INTO collab.requirement (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			type, template_id, template_version, template_rev, title,
			priority, values_json, roles_json, state
		)
		SELECT $1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, 1,
			$4::uuid, $4::uuid, now(), now(),
			'requirement', gen_random_uuid(), 1, 1, 'Option requirement ' || g,
			NULL, '{}'::jsonb, '[]'::jsonb, 'draft'
		FROM generate_series(1, $5) AS g`,
		tenant, ws, proj, admin, total)
	if err != nil {
		t.Fatalf("seed collab requirements: %v", err)
	}
	dbfx.Cleanup(t, "DELETE FROM collab.requirement WHERE tenant_id = $1::uuid", tenant)

	rows, err := testPool.Query(ctx, `SELECT id::text FROM collab.requirement WHERE tenant_id = $1::uuid ORDER BY id`, tenant)
	if err != nil {
		t.Fatalf("list seeded requirements: %v", err)
	}
	ids := make([]string, 0, total)
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			t.Fatalf("scan seeded requirement: %v", scanErr)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("seeded requirement rows: %v", err)
	}
	if len(ids) != total {
		t.Fatalf("seeded %d requirements, want %d", len(ids), total)
	}

	dir := collabv1.NewMemoryDirectory()
	dir.AddTenant(collabv1.TenantRecord{ID: tenant})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenant, UserID: admin, Role: "admin"})
	dir.AddWorkspace(collabv1.WorkspaceRecord{ID: ws, TenantID: tenant})
	dir.AddWorkspaceMember(ws, admin, "owner")
	dir.AddProject(collabv1.ProjectRecord{ID: proj, WorkspaceID: ws, TenantID: tenant, Visibility: "members", LeadUserID: admin})
	dir.AddProjectMember(proj, admin)
	auth := &collabv1.Authorizer{
		Directory: dir, Policies: collabv1.NewMemoryPolicyStore(),
		TenantModeOn: true, Now: time.Now,
	}

	recorder := &searchSQLRecorder{}
	config := testPool.Config()
	config.ConnConfig.Tracer = recorder
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := collabv1.NewPGRequirementStoreWithTx(pool, nil)
	resolver := &optionLabelResolver{db: pool, authorizer: auth, requirements: store}
	scope := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: proj}
	identity := collabv1.Identity{TenantID: tenant, UserID: admin, EffectiveUserID: admin, ActorType: "user", Source: "jwt"}

	labels, err := resolver.ResolveOptionLabels(ctx, identity, scope, "entity:requirement", ids)
	if err != nil {
		t.Fatalf("ResolveOptionLabels() error = %v", err)
	}
	if len(labels) != total {
		t.Fatalf("resolved %d labels, want %d", len(labels), total)
	}
	for _, id := range ids {
		if labels[id].Label == "" {
			t.Fatalf("missing label for candidate %s", id)
		}
	}
	if len(recorder.sql) != 1 {
		t.Fatalf("resolver issued %d SQL statements, want one batched list query", len(recorder.sql))
	}
	if !strings.Contains(recorder.sql[0], "id = ANY(") {
		t.Fatalf("resolver batch query missing ANY id filter: %s", recorder.sql[0])
	}

	// Exact single-id lookup still uses one batched query, not a per-id detail
	// lookup path.
	recorder.reset()
	one, err := resolver.ResolveOptionLabels(ctx, identity, scope, "entity:requirement", []string{ids[0]})
	if err != nil || len(one) != 1 || one[ids[0]].Label == "" {
		t.Fatalf("single label = %+v err=%v", one, err)
	}
	if len(recorder.sql) != 1 || !strings.Contains(recorder.sql[0], "id = ANY(") {
		t.Fatalf("single-id resolver queries = %v", recorder.sql)
	}
}
