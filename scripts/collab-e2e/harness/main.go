// Collab v1 integration harness. Not part of the product server: it mounts
// the real collabv1 routes and PostgreSQL stores against an isolated test
// database, runs the collab migrations, seeds a deterministic synthetic
// fixture, and exposes test-only helpers for the frontend real-backend
// integration suites.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/collab/notice"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
)

const (
	tenantID         = "11111111-1111-4111-8111-111111111111"
	workspaceID      = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	projectID        = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	adminID          = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	leadID           = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbc"
	memberID         = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbd"
	guestID          = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbe"
	agentID          = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbf"
	requirementID    = "33333333-3333-4333-8333-333333333333"
	baselineID       = "22222222-2222-4222-8222-222222222222"
	templateID       = "44444444-4444-4444-8444-444444444444"
	requirementTitle = "史诗与方案版本管理需求"
)

// Synthetic bearer tokens map to fixed fixture users. Unknown tokens fall back
// to the admin fixture so the existing T-08b suite's arbitrary "e2e-token"
// keeps working; X-Test-User selects an identity explicitly.
var tokenUsers = map[string]string{
	"e2e-token":    adminID,
	"owner-token":  adminID,
	"lead-token":   leadID,
	"member-token": memberID,
	"guest-token":  guestID,
}

var fixtureUsers = []string{adminID, leadID, memberID, guestID}

func main() {
	ctx := context.Background()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		log.Fatal("DATABASE_URL is required")
	}
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("connect db: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("ping db: %v", err)
	}
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		log.Fatalf("run migrations: %v", err)
	}
	if err := seed(ctx, pool); err != nil {
		log.Fatalf("seed: %v", err)
	}

	dir := collabv1.NewMemoryDirectory()
	dir.AddTenant(collabv1.TenantRecord{ID: tenantID})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: adminID, Role: "admin"})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: leadID, Role: "member"})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: memberID, Role: "member"})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: guestID, Role: "guest"})
	for _, u := range fixtureUsers {
		dir.AddUserEpoch(u, 1)
	}
	dir.AddWorkspace(collabv1.WorkspaceRecord{ID: workspaceID, TenantID: tenantID})
	dir.AddWorkspaceMember(workspaceID, adminID, "owner")
	dir.AddWorkspaceMember(workspaceID, leadID, "member")
	dir.AddWorkspaceMember(workspaceID, memberID, "member")
	dir.AddWorkspaceMember(workspaceID, guestID, "guest")
	dir.AddProject(collabv1.ProjectRecord{ID: projectID, WorkspaceID: workspaceID, TenantID: tenantID, Visibility: "members", LeadUserID: leadID})
	for _, u := range fixtureUsers {
		dir.AddProjectMember(projectID, u)
	}

	audit := &memoryAuditSink{MemoryAuditLog: trace.NewMemoryAuditLog()}
	policyStore := collabv1.NewPGPolicyStore(pool)
	templateStore := collabv1.NewPGTemplateStoreWithTx(pool, pool)
	reqStore := collabv1.NewPGRequirementStoreWithTx(pool, pool)
	noteStore := collabv1.NewPGNoteStore(pool)
	reviewStore := collabv1.NewPGReviewStore(pool)
	attachmentStore := collabv1.NewPGAttachmentStore(pool)
	baselineStore := collabv1.NewPGBaselineStoreWithTx(pool, pool)
	changeStore := collabv1.NewPGChangeStoreWithTx(pool, pool)
	epicStore := collabv1.NewPGEpicStoreWithTx(pool, pool)
	solutionStore := collabv1.NewPGSolutionStoreWithTx(pool, pool)
	storyStore := collabv1.NewPGStoryStoreWithTx(pool, pool)
	planningStore := collabv1.NewPGPlanningStore(pool)
	handoverStore := collabv1.NewPGHandoverStoreWithTx(pool, pool)
	gateStore := collabv1.NewPGGateStoreWithTx(pool, pool)
	acceptanceStore := collabv1.NewPGAcceptanceStoreWithTx(pool, pool)
	syncStore := collabv1.NewPGSyncStore(pool)

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			userID := resolveUser(req)
			p := middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}
			next.ServeHTTP(w, req.WithContext(middleware.WithPrincipal(req.Context(), p)))
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mountWorkspaceFixtures(r)

	rt := collabv1.Mount(r, collabv1.Deps{Directory: dir,
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    collabv1.NewPGIdempotencyStore(pool),
		Audit:          audit,
		People:         collabv1.NewPGPeopleStore(pool),
		Planning:       planningStore,
		Sync:           syncStore,
		Requirements:   collabv1.NewPGRequirementReader(pool),
		ReleaseContent: &fixtureReleaseContent{pool: pool},
		TenantModeOn:   func() bool { return true },
	})
	eventStore := trace.NewPGEventStore(pool, pool)
	traceSvc := trace.NewService(
		eventStore,
		trace.NewPGRelationStore(pool),
		audit,
		audit,
		rt.Authorizer(),
	)
	traceSvc.Now = time.Now
	traceSvc.Tx = pool
	noticeSvc := notice.NewService(notice.NewPGStore(pool), eventStore, rt.Authorizer(), audit)
	noticeSvc.Now = time.Now
	traceSvc.Subscriber = noticeSvc
	requirementEventAppender := &loggingEventAppender{inner: trace.NewRequirementEventAdapter(traceSvc)}
	traceSvc.OptionLabels = &fixtureOptionLabels{
		pool:  pool,
		authz: rt.Authorizer(),
	}

	collabv1.RegisterTemplateRoutes(rt, templateStore)
	handoverService := collabv1.RegisterHandoverRoutes(rt, collabv1.HandoverDeps{
		Handovers:    handoverStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Notes:        noteStore,
		Audit:        audit,
		Events:       requirementEventAppender,
	})
	requirementService := collabv1.RegisterRequirementRoutes(rt, collabv1.RequirementDeps{
		Requirements: reqStore,
		Templates:    templateStore,
		Notes:        noteStore,
		Attachments:  attachmentStore,
		Reviews:      reviewStore,
		Handover:     handoverService,
		Baselines:    baselineStore,
		Events:       requirementEventAppender,
		Tx:           pool,
	})
	gateService := collabv1.RegisterGateRoutes(rt, collabv1.GateDeps{
		Gates:        gateStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Audit:        audit,
	})
	requirementService.Gates = gateService
	handoverService.Gates = gateService
	collabv1.RegisterAcceptanceRoutes(rt, collabv1.AcceptanceDeps{
		Acceptances:  acceptanceStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Gates:        gateStore,
		Baselines:    baselineStore,
		Audit:        audit,
	})
	collabv1.RegisterBaselineRoutes(rt, collabv1.BaselineDeps{
		Requirements: reqStore,
		Baselines:    baselineStore,
		Reviews:      reviewStore,
		Templates:    templateStore,
	})
	collabv1.RegisterChangeRoutes(rt, collabv1.ChangeDeps{
		Requirements: reqStore,
		Baselines:    baselineStore,
		Changes:      changeStore,
	})
	collabv1.RegisterEpicRoutes(rt, collabv1.EpicDeps{
		Epics:        epicStore,
		Baselines:    baselineStore,
		Requirements: reqStore,
		Solutions:    solutionStore,
		Stories:      storyStore,
	})
	collabv1.RegisterSolutionRoutes(rt, collabv1.SolutionDeps{
		Solutions:   solutionStore,
		Epics:       epicStore,
		Attachments: attachmentStore,
		Stories:     storyStore,
	})
	collabv1.RegisterStoryRoutes(rt, collabv1.StoryDeps{
		Stories:      storyStore,
		Epics:        epicStore,
		Solutions:    solutionStore,
		Baselines:    baselineStore,
		Requirements: reqStore,
		Templates:    templateStore,
		Planning:     planningStore,
		Upstream:     collabv1.NewPGStoryUpstreamPort(pool),
	})
	rt.RegisterPeopleRoutes()
	rt.RegisterPolicyRoutes()
	rt.RegisterPlanningRoutes()
	rt.RegisterSyncRoutes()
	trace.RegisterHandlers(rt, traceSvc)
	notice.RegisterHandlers(rt, noticeSvc)

	// Test-only helpers for the frontend integration suites.
	r.Get("/__test/config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"tenant_id":      tenantID,
			"workspace_id":   workspaceID,
			"project_id":     projectID,
			"user_id":        adminID,
			"requirement_id": requirementID,
			"baseline_id":    baselineID,
			"template_id":    templateID,
			"users": map[string]string{
				"admin":  adminID,
				"lead":   leadID,
				"member": memberID,
				"guest":  guestID,
			},
			"tokens": map[string]string{
				"admin":  "owner-token",
				"lead":   "lead-token",
				"member": "member-token",
				"guest":  "guest-token",
			},
		})
	})
	r.Post("/__test/stories", func(w http.ResponseWriter, req *http.Request) {
		var in struct {
			Epic         string   `json:"epic"`
			Title        string   `json:"title"`
			SolutionRefs []string `json:"solution_refs"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Title == "" {
			in.Title = "E2E story"
		}
		scope := collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: tenantID, WorkspaceID: workspaceID}
		rec, cErr := storyStore.Create(req.Context(), collabv1.StoryRecord{
			Scope: scope, EpicID: in.Epic, Type: collabv1.StoryTypeUser, Title: in.Title,
			State: "draft", OwnerType: "user", OwnerID: adminID, SolutionRefs: in.SolutionRefs,
		}, adminID, time.Now().UTC())
		if cErr != nil {
			writeJSONStatus(w, http.StatusUnprocessableEntity, map[string]any{"code": cErr.Code, "message": cErr.Message})
			return
		}
		writeJSON(w, map[string]any{"id": rec.ID, "rev": rec.Rev})
	})
	r.Get("/__test/snapshot", snapshotHandler(pool))

	log.Printf("collab-e2e harness listening on %s", addr)
	if err := http.ListenAndServe(addr, r); err != nil {
		log.Fatal(err)
	}
}

// memoryAuditSink extends the in-memory audit log with RecordTx so the real
// notice subscriber can record delivery failures inside the request
// transaction without the shared audit_event table.
type memoryAuditSink struct {
	*trace.MemoryAuditLog
}

func (s *memoryAuditSink) RecordTx(ctx context.Context, _ audit.Execer, rec collabv1.AuditRecord) error {
	s.Record(ctx, rec)
	return nil
}

type loggingEventAppender struct {
	inner collabv1.RequirementEventAppender
}

func (l *loggingEventAppender) AppendRequirementEventTx(ctx context.Context, tx pgx.Tx, ev collabv1.RequirementEvent) (collabv1.RequirementEventReceipt, error) {
	receipt, err := l.inner.AppendRequirementEventTx(ctx, tx, ev)
	if err != nil {
		log.Printf("collab-e2e event append failed: %v", err)
	}
	return receipt, err
}

func (l *loggingEventAppender) DeliverRequirementEvent(ctx context.Context, receipt collabv1.RequirementEventReceipt) {
	l.inner.DeliverRequirementEvent(ctx, receipt)
}

func resolveUser(req *http.Request) string {
	if explicit := strings.TrimSpace(req.Header.Get("X-Test-User")); explicit != "" {
		return explicit
	}
	raw := strings.TrimSpace(req.Header.Get("Authorization"))
	raw = strings.TrimPrefix(raw, "Bearer ")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return adminID
	}
	if mapped, ok := tokenUsers[raw]; ok {
		return mapped
	}
	if len(raw) == 36 && strings.Count(raw, "-") == 4 {
		return raw
	}
	return adminID
}

func seed(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.template (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, 'requirement', 'E2E requirement template', 1, 'active',
		        '[]'::jsonb,
		        '[{"code":"draft","name":"Draft","initial":true,"terminal":false,"baseline_confirmed":false,"editable_fields":["title","goal"],"visible_fields":["title","goal"]},{"code":"done","name":"Done","initial":false,"terminal":true,"baseline_confirmed":false,"editable_fields":[],"visible_fields":["title"]}]'::jsonb,
		        '[{"from":"draft","to":"done","label":"Finish","required_fields":[],"defaults":{},"editable_fields":["title"],"comment_required":false,"handover_required":false}]'::jsonb,
		        '[]'::jsonb, '[]'::jsonb)
		ON CONFLICT (id) DO NOTHING`,
		templateID, tenantID, workspaceID, adminID, now); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, 'requirement', $6::uuid, 1, 1, $7::text, 'draft')
		ON CONFLICT (id) DO NOTHING`,
		requirementID, tenantID, workspaceID, adminID, now, templateID, requirementTitle); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 2, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, $6::uuid, 1, 'confirmed', $7::text, jsonb_build_object('title', $7::text), 'baseline_confirmed', '{"type":"text","ref":"baseline_confirmed"}'::jsonb, '[]'::jsonb, $4::uuid, $5::timestamptz)
		ON CONFLICT (id) DO NOTHING`,
		baselineID, tenantID, workspaceID, adminID, now, requirementID, requirementTitle); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		UPDATE collab.requirement
		SET current_baseline = $1::uuid
		WHERE id = $2::uuid AND current_baseline IS NULL`,
		baselineID, requirementID); err != nil {
		return err
	}
	return nil
}

func snapshotHandler(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		epics := []map[string]any{}
		rows, err := pool.Query(ctx, `SELECT id::text, title, state, rev, archived_at IS NOT NULL FROM collab.epic ORDER BY created_at`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for rows.Next() {
			var id, title, state string
			var rev int64
			var archived bool
			if err := rows.Scan(&id, &title, &state, &rev, &archived); err != nil {
				rows.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			epics = append(epics, map[string]any{"id": id, "title": title, "state": state, "rev": rev, "archived": archived})
		}
		rows.Close()
		solutions := []map[string]any{}
		srows, err := pool.Query(ctx, `SELECT id::text, epic_id::text, no, active, rev, archived_at IS NOT NULL, activated_at IS NOT NULL FROM collab.solution ORDER BY created_at`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for srows.Next() {
			var id, epic, no string
			var rev int64
			var active, archived, activated bool
			if err := srows.Scan(&id, &epic, &no, &active, &rev, &archived, &activated); err != nil {
				srows.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			solutions = append(solutions, map[string]any{
				"id": id, "epic_id": epic, "no": no, "active": active, "rev": rev,
				"archived": archived, "activated": activated,
			})
		}
		srows.Close()
		stories := []map[string]any{}
		trows, err := pool.Query(ctx, `SELECT id::text, solution_refs_json::text FROM collab.story ORDER BY created_at`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for trows.Next() {
			var id, refs string
			if err := trows.Scan(&id, &refs); err != nil {
				trows.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			stories = append(stories, map[string]any{"id": id, "solution_refs": json.RawMessage(refs)})
		}
		trows.Close()
		var attCount int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.attachment`).Scan(&attCount); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"epics": epics, "solutions": solutions, "stories": stories, "attachments": attCount})
	}
}

func writeJSON(w http.ResponseWriter, v any) { writeJSONStatus(w, http.StatusOK, v) }

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
