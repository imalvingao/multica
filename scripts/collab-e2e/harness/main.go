// Collab v1 integration harness. Not part of the product server: it mounts
// the real collabv1 routes and PG stores against an isolated test database,
// runs the collab migrations, seeds one confirmed baseline fixture, and
// exposes test-only helpers for the frontend real-backend integration test.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
)

const (
	tenantID    = "11111111-1111-4111-8111-111111111111"
	workspaceID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	userID      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	requirement = "33333333-3333-4333-8333-333333333333"
	baselineID  = "22222222-2222-4222-8222-222222222222"
)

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
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenantID, UserID: userID, Role: "admin"})
	dir.AddUserEpoch(userID, 1)
	dir.AddWorkspace(collabv1.WorkspaceRecord{ID: workspaceID, TenantID: tenantID})
	dir.AddWorkspaceMember(workspaceID, userID, "owner")

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			p := middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}
			next.ServeHTTP(w, req.WithContext(middleware.WithPrincipal(req.Context(), p)))
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/__test/config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"tenant_id": tenantID, "workspace_id": workspaceID, "user_id": userID,
			"requirement_id": requirement, "baseline_id": baselineID,
		})
	})

	rt := collabv1.Mount(r, collabv1.Deps{
		Directory:    dir,
		Policies:     collabv1.NewMemoryPolicyStore(),
		Idempotency:  collabv1.NewMemoryIdempotencyStore(),
		TenantModeOn: func() bool { return true },
	})
	reqStore := collabv1.NewPGRequirementStoreWithTx(pool, pool)
	templateStore := collabv1.NewPGTemplateStore(pool)
	reviewStore := collabv1.NewPGReviewStore(pool)
	baselineStore := collabv1.NewPGBaselineStoreWithTx(pool, pool)
	attachmentStore := collabv1.NewPGAttachmentStore(pool)
	epicStore := collabv1.NewPGEpicStoreWithTx(pool, pool)
	solutionStore := collabv1.NewPGSolutionStoreWithTx(pool, pool)
	storyStore := collabv1.NewPGStoryStore(pool)
	collabv1.RegisterTemplateRoutes(rt, templateStore)
	collabv1.RegisterRequirementRoutes(rt, collabv1.RequirementDeps{
		Requirements: reqStore, Templates: templateStore, Notes: collabv1.NewPGNoteStore(pool),
		Attachments: attachmentStore, Reviews: reviewStore, Baselines: baselineStore,
	})
	collabv1.RegisterBaselineRoutes(rt, collabv1.BaselineDeps{
		Requirements: reqStore, Baselines: baselineStore, Reviews: reviewStore, Templates: templateStore,
	})
	collabv1.RegisterEpicRoutes(rt, collabv1.EpicDeps{
		Epics: epicStore, Baselines: baselineStore, Requirements: reqStore, Solutions: solutionStore, Stories: storyStore,
	})
	collabv1.RegisterSolutionRoutes(rt, collabv1.SolutionDeps{
		Solutions: solutionStore, Epics: epicStore, Attachments: attachmentStore, Stories: storyStore,
	})
	collabv1.RegisterStoryQueryRoutes(rt, collabv1.StoryQueryDeps{Stories: storyStore, Solutions: solutionStore})

	// Test-only helpers for the frontend integration test: seed a story that
	// references a solution through the real PG story store, and read back DB
	// state for assertions.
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
			State: "draft", OwnerType: "user", OwnerID: userID, SolutionRefs: in.SolutionRefs,
		}, userID, time.Now().UTC())
		if cErr != nil {
			writeJSONStatus(w, http.StatusUnprocessableEntity, map[string]any{"code": cErr.Code, "message": cErr.Message})
			return
		}
		writeJSON(w, map[string]any{"id": rec.ID, "rev": rec.Rev})
	})
	r.Get("/__test/snapshot", func(w http.ResponseWriter, req *http.Request) {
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
	})

	log.Printf("t08b harness listening on %s", addr)
	if err := http.ListenAndServe(addr, r); err != nil {
		log.Fatal(err)
	}
}

func seed(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, 'requirement', '44444444-4444-4444-8444-444444444444', 1, 1, '史诗与方案版本管理需求', 'draft')
		ON CONFLICT (id) DO NOTHING`,
		requirement, tenantID, workspaceID, userID, now); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 2, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, $6::uuid, 1, 'confirmed', '史诗与方案版本管理需求', jsonb_build_object('title', '史诗与方案版本管理需求'), 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $4::uuid, $5::timestamptz)
		ON CONFLICT (id) DO NOTHING`,
		baselineID, tenantID, workspaceID, userID, now, requirement); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `UPDATE collab.requirement SET current_baseline = $1::uuid WHERE id = $2::uuid AND current_baseline IS NULL`, baselineID, requirement)
	return err
}

func writeJSON(w http.ResponseWriter, v any) { writeJSONStatus(w, http.StatusOK, v) }

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
