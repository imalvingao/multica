package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/tenantctx"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	tenantATestToken    = "mat_test_tenantctx_token"
	tenantTestUserID    = "11111111-0000-4000-8000-000000000011"
	tenantTestWorkspace = "22222222-0000-4000-8000-000000000022"
	tenantTestTenantA   = "33333333-0000-4000-8000-000000000033"
	tenantTestTenantB   = "44444444-0000-4000-8000-000000000044"
)

// fakeTenantDB answers the task-token, epoch, member and workspace-tenant
// queries issued by the Auth + RequireWorkspaceMember chain.
type fakeTenantDB struct {
	t *testing.T

	tokenNotFound    bool
	tokenRevoked     bool
	tokenWorkspaceID string
	tokenTenantID    string
	tokenEpoch       int64
	tokenUserID      string

	epoch      int64
	epochErr   error
	epochCalls int

	memberFound bool
	memberRole  string

	tctxFound        bool
	tctxTenantID     string
	tenantStatus     string
	membershipStatus string
	restrictedGuest  bool
	tctxCalls        int
}

func (f *fakeTenantDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	f.t.Errorf("unexpected Exec on tenant context path")
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (f *fakeTenantDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	f.t.Errorf("unexpected Query on tenant context path")
	return nil, errors.New("unexpected Query")
}

func (f *fakeTenantDB) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	switch {
	case strings.Contains(sql, "name: GetTaskTokenByHash"):
		if f.tokenNotFound || len(args) != 1 || args[0] != auth.HashToken(tenantATestToken) {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{scan: func(dest ...any) {
			if f.tokenUserID == "" {
				f.tokenUserID = tenantTestUserID
			}
			setUUID(dest[0], "55555555-0000-4000-8000-000000000055")
			setUUID(dest[2], "66666666-0000-4000-8000-000000000066")
			setUUID(dest[3], "77777777-0000-4000-8000-000000000077")
			setUUID(dest[4], f.tokenWorkspaceID)
			setUUID(dest[5], f.tokenUserID)
			if f.tokenTenantID != "" {
				setUUID(dest[8], f.tokenTenantID)
			}
			*dest[9].(*int64) = f.tokenEpoch
			if f.tokenRevoked {
				*dest[12].(*pgtype.Timestamptz) = pgtype.Timestamptz{Time: time.Now(), Valid: true}
			}
			setUUID(dest[13], f.tokenUserID)
			setUUID(dest[14], f.tokenUserID)
			setUUID(dest[15], f.tokenUserID)
		}}
	case strings.Contains(sql, "name: GetUserAuthzEpoch"):
		f.epochCalls++
		if f.epochErr != nil {
			return fakeRow{err: f.epochErr}
		}
		return fakeRow{scan: func(dest ...any) {
			*dest[0].(*int64) = f.epoch
		}}
	case strings.Contains(sql, "name: GetMemberByUserAndWorkspace"):
		if !f.memberFound {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{scan: func(dest ...any) {
			role := f.memberRole
			if role == "" {
				role = "member"
			}
			setUUID(dest[0], "88888888-0000-4000-8000-000000000088")
			setUUID(dest[1], tenantTestWorkspace)
			setUUID(dest[2], tenantTestUserID)
			*dest[3].(*string) = role
			*dest[6].(*int64) = 1
		}}
	case strings.Contains(sql, "name: GetWorkspaceTenantContext"):
		f.tctxCalls++
		if !f.tctxFound {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{scan: func(dest ...any) {
			setUUID(dest[0], f.tctxTenantID)
			*dest[1].(*string) = f.tenantStatus
			*dest[2].(*string) = "member"
			*dest[3].(*string) = f.membershipStatus
			*dest[4].(*bool) = f.restrictedGuest
		}}
	}
	f.t.Errorf("unexpected QueryRow on tenant context path: %s", sql)
	return fakeRow{err: errors.New("unexpected QueryRow")}
}

func setUUID(v any, s string) {
	if s == "" {
		return
	}
	*v.(*pgtype.UUID) = util.MustParseUUID(s)
}

func newTenantTestDB(t *testing.T) *fakeTenantDB {
	return &fakeTenantDB{
		t:                t,
		tokenWorkspaceID: tenantTestWorkspace,
		tokenTenantID:    tenantTestTenantA,
		tokenEpoch:       1,
		epoch:            1,
		memberFound:      true,
		memberRole:       "member",
		tctxFound:        true,
		tctxTenantID:     tenantTestTenantA,
		tenantStatus:     "active",
		membershipStatus: "active",
	}
}

func tenantChain(fake *fakeTenantDB, next http.Handler) http.Handler {
	q := db.New(fake)
	return Auth(q, nil, nil)(RequireWorkspaceMember(q)(next))
}

func taskTokenRequest(headers map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("Authorization", "Bearer "+tenantATestToken)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func jwtRequest(t *testing.T, headers map[string]string) *http.Request {
	t.Helper()
	claims := jwt.MapClaims{
		"sub":   tenantTestUserID,
		"email": "tenant-test@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	}
	token := generateToken(claims, auth.JWTSecret())
	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func assertScopeError(t *testing.T, rr *httptest.ResponseRecorder, wantStatus int, wantCode, wantMessage string) {
	t.Helper()
	if rr.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body %s)", rr.Code, wantStatus, rr.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rr.Body.String(), err)
	}
	if got := body["error"]; got != wantMessage {
		t.Fatalf("error = %q, want %q (body %s)", got, wantMessage, rr.Body.String())
	}
	if got := body["code"]; got != wantCode {
		t.Fatalf("code = %q, want %q (body %s)", got, wantCode, rr.Body.String())
	}
}

func TestWorkspaceTenantContextAdapterAcceptance(t *testing.T) {
	cases := []struct {
		name           string
		mode           string
		humanJWT       bool
		setup          func(*fakeTenantDB)
		headers        map[string]string
		wantStatus     int
		wantCode       string
		wantMessage    string
		wantEpochCalls int
		wantTctxCalls  int
	}{
		{
			name: "legacy ignores forged tenant header and tenant suspension",
			mode: "legacy",
			setup: func(f *fakeTenantDB) {
				f.tenantStatus = "suspended"
				f.membershipStatus = "removed"
			},
			headers:        map[string]string{"X-Tenant-ID": tenantTestTenantB},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "legacy ignores task token tenant mismatch",
			mode: "legacy",
			setup: func(f *fakeTenantDB) {
				f.tokenTenantID = tenantTestTenantB
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "legacy skips epoch revocation",
			mode: "legacy",
			setup: func(f *fakeTenantDB) {
				f.tokenEpoch = 1
				f.epoch = 2
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "dual rejects forged tenant header",
			mode: "dual",
			headers: map[string]string{
				"X-Tenant-ID": tenantTestTenantB,
			},
			wantStatus:     http.StatusForbidden,
			wantCode:       "forbidden",
			wantMessage:    "tenant does not match workspace",
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "tenant rejects forged tenant header",
			mode: "tenant",
			headers: map[string]string{
				"X-Tenant-ID": tenantTestTenantB,
			},
			wantStatus:     http.StatusForbidden,
			wantCode:       "forbidden",
			wantMessage:    "tenant does not match workspace",
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "dual accepts matching tenant header",
			mode: "dual",
			headers: map[string]string{
				"X-Tenant-ID": tenantTestTenantA,
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "dual rejects task token bound to different tenant",
			mode: "dual",
			setup: func(f *fakeTenantDB) {
				f.tokenTenantID = tenantTestTenantB
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "task token is bound to a different tenant",
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "tenant rejects task token bound to different tenant",
			mode: "tenant",
			setup: func(f *fakeTenantDB) {
				f.tokenTenantID = tenantTestTenantB
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "task token is bound to a different tenant",
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "tenant strips client forged task tenant header",
			mode: "tenant",
			headers: map[string]string{
				"X-Task-Tenant-ID": tenantTestTenantB,
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 1,
			wantTctxCalls:  1,
		},
		{
			name: "dual rejects expired task token",
			mode: "dual",
			setup: func(f *fakeTenantDB) {
				f.tokenNotFound = true
			},
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "invalid token",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "tenant rejects expired task token",
			mode: "tenant",
			setup: func(f *fakeTenantDB) {
				f.tokenNotFound = true
			},
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "invalid token",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "legacy rejects expired task token",
			mode: "legacy",
			setup: func(f *fakeTenantDB) {
				f.tokenNotFound = true
			},
			wantStatus:     http.StatusUnauthorized,
			wantMessage:    "invalid token",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "tenant rejects revoked task token",
			mode: "tenant",
			setup: func(f *fakeTenantDB) {
				f.tokenRevoked = true
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "token revoked",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "legacy rejects revoked task token",
			mode: "legacy",
			setup: func(f *fakeTenantDB) {
				f.tokenRevoked = true
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "token revoked",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "dual rejects task token after epoch bump",
			mode: "dual",
			setup: func(f *fakeTenantDB) {
				f.tokenEpoch = 1
				f.epoch = 2
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "token revoked",
			wantEpochCalls: 1,
			wantTctxCalls:  0,
		},
		{
			name: "tenant rejects task token after epoch bump",
			mode: "tenant",
			setup: func(f *fakeTenantDB) {
				f.tokenEpoch = 1
				f.epoch = 2
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "token revoked",
			wantEpochCalls: 1,
			wantTctxCalls:  0,
		},
		{
			name: "tenant epoch lookup error fails closed",
			mode: "tenant",
			setup: func(f *fakeTenantDB) {
				f.epochErr = errors.New("epoch store down")
			},
			wantStatus:     http.StatusUnauthorized,
			wantCode:       "token_revoked",
			wantMessage:    "token revoked",
			wantEpochCalls: 1,
			wantTctxCalls:  0,
		},
		{
			name:     "human tenant membership removed denied in tenant",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.membershipStatus = "removed"
			},
			wantStatus:     http.StatusNotFound,
			wantCode:       "not_found",
			wantMessage:    "workspace not found",
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "human tenant membership removed allowed in legacy",
			mode:     "legacy",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.membershipStatus = "removed"
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name:     "forged actor source on human request cannot skip membership check",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.membershipStatus = "left"
			},
			headers: map[string]string{
				"X-Actor-Source":   "task_token",
				"X-Task-Tenant-ID": tenantTestTenantA,
			},
			wantStatus:     http.StatusNotFound,
			wantCode:       "not_found",
			wantMessage:    "workspace not found",
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "tenant suspended blocks access",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.tenantStatus = "suspended"
			},
			wantStatus:     http.StatusForbidden,
			wantCode:       "tenant_suspended",
			wantMessage:    "tenant is suspended",
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "legacy ignores tenant suspension",
			mode:     "legacy",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.tenantStatus = "suspended"
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name:     "tenant pending review hidden as not found",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.tenantStatus = "pending_review"
			},
			wantStatus:     http.StatusNotFound,
			wantCode:       "not_found",
			wantMessage:    "workspace not found",
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "restricted guest with non guest role denied",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.restrictedGuest = true
				f.membershipStatus = "restricted"
				f.memberRole = "member"
			},
			wantStatus:     http.StatusNotFound,
			wantCode:       "not_found",
			wantMessage:    "workspace not found",
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "restricted guest with guest role allowed",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.restrictedGuest = true
				f.membershipStatus = "restricted"
				f.memberRole = "guest"
			},
			wantStatus:     http.StatusOK,
			wantEpochCalls: 0,
			wantTctxCalls:  1,
		},
		{
			name:     "removed workspace member denied in every mode",
			mode:     "tenant",
			humanJWT: true,
			setup: func(f *fakeTenantDB) {
				f.memberFound = false
			},
			wantStatus:     http.StatusNotFound,
			wantMessage:    "workspace not found",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "task token workspace selector mismatch denied in every mode",
			mode: "legacy",
			headers: map[string]string{
				"X-Workspace-ID": "99999999-0000-4000-8000-000000000099",
			},
			wantStatus:     http.StatusForbidden,
			wantMessage:    "task token is bound to a different workspace",
			wantEpochCalls: 0,
			wantTctxCalls:  0,
		},
		{
			name: "task token workspace selector mismatch denied in tenant",
			mode: "tenant",
			headers: map[string]string{
				"X-Workspace-ID": "99999999-0000-4000-8000-000000000099",
			},
			wantStatus:     http.StatusForbidden,
			wantMessage:    "task token is bound to a different workspace",
			wantEpochCalls: 1,
			wantTctxCalls:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MULTICA_TENANT_MODE", tc.mode)
			tenantctx.DefaultGate().Reset()
			t.Cleanup(tenantctx.DefaultGate().Reset)

			fake := newTenantTestDB(t)
			if tc.setup != nil {
				tc.setup(fake)
			}
			headers := map[string]string{"X-Workspace-ID": tenantTestWorkspace}
			for k, v := range tc.headers {
				headers[k] = v
			}
			var req *http.Request
			if tc.humanJWT {
				req = jwtRequest(t, headers)
			} else {
				req = taskTokenRequest(headers)
			}

			called := false
			handler := tenantChain(fake, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rr.Code, tc.wantStatus, rr.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				if !called {
					t.Fatal("next handler was not called")
				}
			} else {
				if called {
					t.Fatal("next handler must not run for a rejected request")
				}
				assertScopeError(t, rr, tc.wantStatus, tc.wantCode, tc.wantMessage)
			}
			if fake.epochCalls != tc.wantEpochCalls {
				t.Errorf("epoch queries = %d, want %d", fake.epochCalls, tc.wantEpochCalls)
			}
			if fake.tctxCalls != tc.wantTctxCalls {
				t.Errorf("tenant context queries = %d, want %d", fake.tctxCalls, tc.wantTctxCalls)
			}
			if tenantctx.DefaultGate().Stopped() {
				event, _ := tenantctx.DefaultGate().StopEvent()
				t.Fatalf("gate stopped unexpectedly: %+v", event)
			}
		})
	}
}

func TestLegacyWorkspaceTenantDecisionMatchesAdapter(t *testing.T) {
	adapter := tenantctx.NewAdapter()
	count := 0
	for _, sc := range tenantctx.RevocationSet() {
		if sc.Stage != "workspace" || !sc.Workspace.MemberFound {
			continue
		}
		for _, mode := range []tenantctx.Mode{tenantctx.ModeDual, tenantctx.ModeTenant} {
			want := sc.Expect(mode)
			legacy := legacyWorkspaceTenantDecision(sc.Workspace)
			got := adapter.AuthorizeWorkspace(context.Background(), mode, sc.Workspace)
			if legacy != want || got != want {
				t.Errorf("%s/%s: legacy=%+v port=%+v want=%+v", sc.ID, mode, legacy, got, want)
			}
			count++
		}
	}
	if count == 0 {
		t.Fatal("no workspace scenarios compared")
	}
}

// fallbackTestPort widens one case (mismatched tenant hint allowed) and rejects
// another (matching hint denied) so the gate must latch and then fall back to
// the legacy decision.
type fallbackTestPort struct{ base *tenantctx.Adapter }

func (p fallbackTestPort) AuthorizeToken(ctx context.Context, mode tenantctx.Mode, f tenantctx.TokenFacts) tenantctx.Decision {
	return p.base.AuthorizeToken(ctx, mode, f)
}

func (p fallbackTestPort) AuthorizeWorkspace(ctx context.Context, mode tenantctx.Mode, f tenantctx.WorkspaceFacts) tenantctx.Decision {
	if mode.TenantChecksEnabled() && f.MemberFound && f.TenantContextFound {
		if f.TenantHint != "" && f.TenantHint != f.WorkspaceTenantID {
			return tenantctx.Allow
		}
		if f.TenantHint != "" && f.TenantHint == f.WorkspaceTenantID {
			return tenantctx.Deny(http.StatusForbidden, "port_denied", "port stricter decision")
		}
	}
	return p.base.AuthorizeWorkspace(ctx, mode, f)
}

func TestWorkspaceTenantContextGateLatchesAndFallsBackToLegacy(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	tenantctx.DefaultGate().Reset()
	t.Cleanup(tenantctx.DefaultGate().Reset)

	previous := tenantScopePort
	tenantScopePort = fallbackTestPort{base: tenantctx.NewAdapter()}
	t.Cleanup(func() { tenantScopePort = previous })

	fake := newTenantTestDB(t)
	called := false
	handler := tenantChain(fake, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	// A widened decision (legacy denies a forged tenant hint, the port allows
	// it) must stop the switch and keep the legacy rejection.
	req := taskTokenRequest(map[string]string{
		"X-Workspace-ID": tenantTestWorkspace,
		"X-Tenant-ID":    tenantTestTenantB,
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	assertScopeError(t, rr, http.StatusForbidden, "forbidden", "tenant does not match workspace")
	if called {
		t.Fatal("next handler must not run after fail-safe fallback")
	}
	if !tenantctx.DefaultGate().Stopped() {
		t.Fatal("gate must latch on allowed-set expansion")
	}
	event, _ := tenantctx.DefaultGate().StopEvent()
	if event.Verdict != tenantctx.VerdictExpansion || event.Stage != "workspace_tenant" {
		t.Fatalf("unexpected stop event: %+v", event)
	}

	// Now the port would reject a valid request (a narrowing decision), but the
	// latched gate returns the legacy decision, which allows it. The current
	// mode's epoch and tenant-context checks still run; fallback must not switch
	// the request to legacy mode.
	epochBefore, tctxBefore := fake.epochCalls, fake.tctxCalls
	req = taskTokenRequest(map[string]string{
		"X-Workspace-ID": tenantTestWorkspace,
		"X-Tenant-ID":    tenantTestTenantA,
	})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !called {
		t.Fatalf("latched fallback: status=%d called=%v body=%s", rr.Code, called, rr.Body.String())
	}
	if fake.epochCalls <= epochBefore || fake.tctxCalls <= tctxBefore {
		t.Fatalf("latched tenant request skipped checks: epoch %d->%d, tctx %d->%d",
			epochBefore, fake.epochCalls, tctxBefore, fake.tctxCalls)
	}
}

func TestWorkspaceTenantContextOldAllowNewDenyLatches(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	tenantctx.DefaultGate().Reset()
	t.Cleanup(tenantctx.DefaultGate().Reset)

	previous := tenantScopePort
	tenantScopePort = fallbackTestPort{base: tenantctx.NewAdapter()}
	t.Cleanup(func() { tenantScopePort = previous })

	fake := newTenantTestDB(t)
	called := false
	handler := tenantChain(fake, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	// Legacy allows the valid request, the port denies it. No stricter-denial
	// exception is approved, so the gate must latch and enforce the legacy allow.
	req := taskTokenRequest(map[string]string{
		"X-Workspace-ID": tenantTestWorkspace,
		"X-Tenant-ID":    tenantTestTenantA,
	})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !called {
		t.Fatalf("first request: status=%d called=%v body=%s", rr.Code, called, rr.Body.String())
	}
	if !tenantctx.DefaultGate().Stopped() {
		t.Fatal("gate must latch when legacy allows and the port denies")
	}
	event, _ := tenantctx.DefaultGate().StopEvent()
	if event.Verdict != tenantctx.VerdictUnexplained || event.Stage != "workspace_tenant" {
		t.Fatalf("unexpected stop event: %+v", event)
	}

	// A later request still runs the tenant checks and returns the legacy allow.
	epochBefore, tctxBefore := fake.epochCalls, fake.tctxCalls
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("post-stop request: status=%d body=%s", rr.Code, rr.Body.String())
	}
	if fake.epochCalls <= epochBefore || fake.tctxCalls <= tctxBefore {
		t.Fatalf("post-stop tenant request skipped checks: epoch %d->%d, tctx %d->%d",
			epochBefore, fake.epochCalls, tctxBefore, fake.tctxCalls)
	}
}
