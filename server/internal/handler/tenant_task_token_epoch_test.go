package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// epochAuthFixture wires the real Auth middleware to a tenant-scoped user,
// agent and live task so task-token epoch checks run against the test DB.
type epochAuthFixture struct {
	t       *testing.T
	f       *tenantGapFixture
	userID  string
	wsID    string
	agentID string
	taskID  string
	handler http.Handler
}

func newEpochAuthFixture(t *testing.T) *epochAuthFixture {
	t.Helper()
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	userID, _ := f.user("epoch-user")
	f.tenantMembership(userID, "member", "active")
	ws := f.workspace("Epoch workspace")
	f.member(ws, userID, "member")
	rt := dbfx.Runtime(t, "epoch runtime", testutil.Cols{"workspace_id": ws, "owner_id": userID})
	agentID := f.agent(ws, "epoch-agent", "workspace", ws, userID, userID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)
	taskID := insertTenantScopedTask(t, agentID, rt, f.tenantID, userID, "running")

	e := &epochAuthFixture{t: t, f: f, userID: userID, wsID: ws, agentID: agentID, taskID: taskID}
	e.handler = middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-User-ID", r.Header.Get("X-User-ID"))
		w.Header().Set("X-Seen-Authz-Epoch", r.Header.Get("X-Authz-Epoch"))
		w.WriteHeader(http.StatusOK)
	}))
	return e
}

func (e *epochAuthFixture) token(epoch int64) string {
	e.t.Helper()
	raw := "mat_epoch_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err := testHandler.Queries.CreateTaskToken(context.Background(), db.CreateTaskTokenParams{
		TokenHash:   auth.HashToken(raw),
		TaskID:      parseUUID(e.taskID),
		AgentID:     parseUUID(e.agentID),
		WorkspaceID: parseUUID(e.wsID),
		UserID:      parseUUID(e.userID),
		ExpiresAt:   pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
		AuthzEpoch:  pgtype.Int8{Int64: epoch, Valid: true},
	})
	if err != nil {
		e.t.Fatalf("create task token (epoch %d): %v", epoch, err)
	}
	return raw
}

func (e *epochAuthFixture) request(rawToken string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)
	rr := httptest.NewRecorder()
	e.handler.ServeHTTP(rr, req)
	return rr
}

func (e *epochAuthFixture) expect(rawToken string, wantStatus int, label string) *httptest.ResponseRecorder {
	e.t.Helper()
	rr := e.request(rawToken)
	if rr.Code != wantStatus {
		e.t.Fatalf("%s: status = %d, want %d (body %s)", label, rr.Code, wantStatus, rr.Body.String())
	}
	if wantStatus == http.StatusUnauthorized && !strings.Contains(rr.Body.String(), `"code":"token_revoked"`) {
		e.t.Fatalf("%s: body = %s, want token_revoked", label, rr.Body.String())
	}
	return rr
}

func (e *epochAuthFixture) setEpoch(epoch int64) {
	e.t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO user_authz_epoch (user_id, epoch, updated_at) VALUES ($1::uuid, $2, now())
		ON CONFLICT (user_id) DO UPDATE SET epoch = EXCLUDED.epoch, updated_at = now()
	`, e.userID, epoch); err != nil {
		e.t.Fatalf("set authz epoch: %v", err)
	}
}

func (e *epochAuthFixture) bumpEpoch() {
	e.t.Helper()
	tx, err := testPool.Begin(context.Background())
	if err != nil {
		e.t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := bumpUserAuthzEpoch(context.Background(), tx, e.userID); err != nil {
		e.t.Fatalf("bumpUserAuthzEpoch: %v", err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		e.t.Fatalf("commit bump: %v", err)
	}
}

func TestTenantTaskTokenEpochMissingRowUsesDefault(t *testing.T) {
	e := newEpochAuthFixture(t)
	ctx := context.Background()

	if got, err := testHandler.userAuthzEpoch(ctx, e.userID); err != nil || got != authz.DefaultUserAuthzEpoch {
		t.Fatalf("userAuthzEpoch(no row) = (%d, %v), want (%d, nil)", got, err, authz.DefaultUserAuthzEpoch)
	}

	// Regression: a rowless user's token minted with the default epoch must
	// authenticate instead of being rejected as token_revoked.
	rr := e.expect(e.token(authz.DefaultUserAuthzEpoch), http.StatusOK, "no row, default epoch")
	if got := rr.Header().Get("X-Seen-Authz-Epoch"); got != fmt.Sprintf("%d", authz.DefaultUserAuthzEpoch) {
		t.Fatalf("X-Authz-Epoch = %q, want %d", got, authz.DefaultUserAuthzEpoch)
	}

	// Missing row still defaults strictly to 1, so other epochs are rejected.
	e.expect(e.token(0), http.StatusUnauthorized, "no row, epoch 0")
	e.expect(e.token(2), http.StatusUnauthorized, "no row, epoch 2")
}

func TestTenantTaskTokenEpochExistingRowAndBump(t *testing.T) {
	e := newEpochAuthFixture(t)

	// Row exists with the default value: matching passes, mismatch rejects.
	e.setEpoch(authz.DefaultUserAuthzEpoch)
	e.expect(e.token(authz.DefaultUserAuthzEpoch), http.StatusOK, "row 1, token 1")
	e.expect(e.token(2), http.StatusUnauthorized, "row 1, token 2")

	// First permission change insert-bumps the row to 2: old token revoked,
	// freshly minted epoch-2 token works.
	e.bumpEpoch()
	e.expect(e.token(authz.DefaultUserAuthzEpoch), http.StatusUnauthorized, "bumped to 2, old token 1")
	e.expect(e.token(2), http.StatusOK, "bumped to 2, token 2")
}

func TestTenantTaskTokenEpochZeroRowPreserved(t *testing.T) {
	e := newEpochAuthFixture(t)
	ctx := context.Background()

	// Production interim backfill: an existing epoch=0 row must keep
	// validating by its stored value.
	e.setEpoch(0)
	if got, err := testHandler.userAuthzEpoch(ctx, e.userID); err != nil || got != 0 {
		t.Fatalf("userAuthzEpoch(row 0) = (%d, %v), want (0, nil)", got, err)
	}
	e.expect(e.token(0), http.StatusOK, "row 0, token 0")
	e.expect(e.token(authz.DefaultUserAuthzEpoch), http.StatusUnauthorized, "row 0, token 1")

	// The next bump moves 0 -> 1 and invalidates the epoch-0 token.
	e.bumpEpoch()
	e.expect(e.token(0), http.StatusUnauthorized, "row 0 bumped to 1, token 0")
	e.expect(e.token(1), http.StatusOK, "row 0 bumped to 1, token 1")
}
