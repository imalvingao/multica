package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	epochTestToken  = "mat_test_epoch_token"
	epochTestUserID = "11111111-0000-4000-8000-000000000001"
)

// fakeEpochDB answers the task-token lookup and the user_authz_epoch lookup
// issued by the tenant-mode Auth path.
type fakeEpochDB struct {
	t          *testing.T
	tokenEpoch int64
	epoch      int64
	epochErr   error
}

func (f *fakeEpochDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	f.t.Errorf("unexpected Exec on task-token auth path")
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (f *fakeEpochDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	f.t.Errorf("unexpected Query on task-token auth path")
	return nil, errors.New("unexpected Query")
}

func (f *fakeEpochDB) QueryRow(_ context.Context, sql string, args ...interface{}) pgx.Row {
	switch {
	case strings.Contains(sql, "name: GetTaskTokenByHash"):
		if len(args) != 1 || args[0] != auth.HashToken(epochTestToken) {
			return fakeRow{err: pgx.ErrNoRows}
		}
		return fakeRow{scan: func(dest ...any) {
			*dest[0].(*pgtype.UUID) = util.MustParseUUID("44444444-0000-4000-8000-000000000004")
			*dest[2].(*pgtype.UUID) = util.MustParseUUID("33333333-0000-4000-8000-000000000003")
			*dest[3].(*pgtype.UUID) = util.MustParseUUID("22222222-0000-4000-8000-000000000002")
			*dest[4].(*pgtype.UUID) = util.MustParseUUID("0a0a0a0a-0000-4000-8000-00000000000a")
			*dest[5].(*pgtype.UUID) = util.MustParseUUID(epochTestUserID)
			*dest[9].(*int64) = f.tokenEpoch
		}}
	case strings.Contains(sql, "name: GetUserAuthzEpoch"):
		if f.epochErr != nil {
			return fakeRow{err: f.epochErr}
		}
		return fakeRow{scan: func(dest ...any) {
			*dest[0].(*int64) = f.epoch
		}}
	}
	f.t.Errorf("unexpected QueryRow on task-token auth path: %s", sql)
	return fakeRow{err: errors.New("unexpected QueryRow")}
}

func TestAuth_TaskTokenEpochTenantMode(t *testing.T) {
	cases := []struct {
		name       string
		tokenEpoch int64
		epoch      int64
		epochErr   error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "no row, default epoch token accepted",
			tokenEpoch: authz.DefaultUserAuthzEpoch,
			epochErr:   pgx.ErrNoRows,
			wantStatus: http.StatusOK,
		},
		{
			name:       "no row, non-default epoch token rejected",
			tokenEpoch: 0,
			epochErr:   pgx.ErrNoRows,
			wantStatus: http.StatusUnauthorized,
			wantBody:   `{"error":"token revoked","code":"token_revoked"}`,
		},
		{
			name:       "row matches default epoch",
			tokenEpoch: 1,
			epoch:      1,
			wantStatus: http.StatusOK,
		},
		{
			name:       "row epoch bumped rejects old token",
			tokenEpoch: 1,
			epoch:      2,
			wantStatus: http.StatusUnauthorized,
			wantBody:   `{"error":"token revoked","code":"token_revoked"}`,
		},
		{
			name:       "row epoch zero accepts epoch zero token",
			tokenEpoch: 0,
			epoch:      0,
			wantStatus: http.StatusOK,
		},
		{
			name:       "row epoch zero rejects non-zero token",
			tokenEpoch: 1,
			epoch:      0,
			wantStatus: http.StatusUnauthorized,
			wantBody:   `{"error":"token revoked","code":"token_revoked"}`,
		},
		{
			name:       "row epoch two accepts epoch two token",
			tokenEpoch: 2,
			epoch:      2,
			wantStatus: http.StatusOK,
		},
		{
			name:       "epoch lookup error fails closed",
			tokenEpoch: 1,
			epochErr:   errors.New("connection reset"),
			wantStatus: http.StatusUnauthorized,
			wantBody:   `{"error":"token revoked","code":"token_revoked"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MULTICA_TENANT_MODE", "tenant")
			fake := &fakeEpochDB{t: t, tokenEpoch: tc.tokenEpoch, epoch: tc.epoch, epochErr: tc.epochErr}
			var called bool
			var gotEpoch string
			handler := Auth(db.New(fake), nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				gotEpoch = r.Header.Get("X-Authz-Epoch")
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
			req.Header.Set("Authorization", "Bearer "+epochTestToken)
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rr.Code, tc.wantStatus, rr.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				if called {
					t.Fatal("handler must not run for a rejected token")
				}
				if got := strings.TrimSpace(rr.Body.String()); got != tc.wantBody {
					t.Fatalf("body = %s, want %s", got, tc.wantBody)
				}
				return
			}
			if !called {
				t.Fatal("handler was not called")
			}
			if want := strconv.FormatInt(tc.tokenEpoch, 10); gotEpoch != want {
				t.Fatalf("X-Authz-Epoch = %q, want %q", gotEpoch, want)
			}
		})
	}
}

func TestAuth_TaskTokenEpochSkippedOutsideTenantMode(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	fake := &fakeEpochDB{t: t, tokenEpoch: 0, epochErr: errors.New("GetUserAuthzEpoch must not be queried in legacy mode")}
	handler := Auth(db.New(fake), nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	req.Header.Set("Authorization", "Bearer "+epochTestToken)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rr.Code, rr.Body.String())
	}
}
