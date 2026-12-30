package collabv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestSelectPlatformAdminTenant(t *testing.T) {
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	tenantC := testUUID(t, 3)
	memberships := []string{tenantA, tenantB}

	cases := []struct {
		name        string
		hint        string
		memberships []string
		want        string
	}{
		{"empty hint keeps audit view", "", memberships, ""},
		{"whitespace hint keeps audit view", "   ", memberships, ""},
		{"matching hint switches tenant", tenantB, memberships, tenantB},
		{"trimmed matching hint switches tenant", "  " + tenantA + "  ", memberships, tenantA},
		{"unmatched hint keeps audit view", tenantC, memberships, ""},
		{"no memberships keeps audit view", tenantA, nil, ""},
		{"membership with empty hint keeps audit view", "", []string{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectPlatformAdminTenant(tc.hint, tc.memberships); got != tc.want {
				t.Errorf("selectPlatformAdminTenant(%q, %v) = %q, want %q", tc.hint, tc.memberships, got, tc.want)
			}
		})
	}
}

func TestMemoryDirectoryPlatformAdminTenantResolution(t *testing.T) {
	d := NewMemoryDirectory()
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	tenantC := testUUID(t, 3)
	dual := testUUID(t, 20)
	pure := testUUID(t, 21)
	removed := testUUID(t, 22)
	restricted := testUUID(t, 23)

	d.AddTenant(TenantRecord{ID: tenantA})
	d.AddTenant(TenantRecord{ID: tenantB})
	d.AddTenant(TenantRecord{ID: tenantC})
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: dual, Role: "admin"})
	d.AddMembership(MembershipRecord{TenantID: tenantB, UserID: dual, Role: "member"})
	d.AddPlatformAdmin(dual)
	d.AddPlatformAdmin(pure)
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: removed, Role: "admin", Status: "removed"})
	d.AddMembership(MembershipRecord{TenantID: tenantB, UserID: removed, Role: "member", Status: "left"})
	d.AddPlatformAdmin(removed)
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: restricted, Role: "guest", Status: "restricted"})
	d.AddPlatformAdmin(restricted)

	resolve := func(p middleware.Principal, hint string) (Identity, *Error) {
		return d.ResolveIdentity(context.Background(), p, hint)
	}

	// A matching tenant context switches a dual-role platform administrator
	// into the tenant-scoped user identity so normal role authorization applies.
	id, err := resolve(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, tenantA)
	if err != nil {
		t.Fatalf("dual-role matching hint error = %+v", err)
	}
	if id.TenantID != tenantA || id.UserID != dual || id.EffectiveUserID != dual ||
		id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT ||
		id.CredentialType != string(middleware.CredentialSessionBearer) {
		t.Errorf("dual-role matching hint identity = %+v, want tenant-scoped user identity", id)
	}

	// Credential source and type survive the tenant switch, including PAT.
	id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: dual}, " "+tenantB+" ")
	if err != nil {
		t.Fatalf("dual-role PAT hint error = %+v", err)
	}
	if id.TenantID != tenantB || id.ActorType != authz.ActorUser || id.PlatformAdmin ||
		id.Source != authz.SourcePAT || id.CredentialType != string(middleware.CredentialPAT) {
		t.Errorf("dual-role PAT identity = %+v, want PAT tenant-scoped user identity", id)
	}

	id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialSessionCookie, UserID: dual}, tenantA)
	if err != nil {
		t.Fatalf("dual-role cookie hint error = %+v", err)
	}
	if id.TenantID != tenantA || id.ActorType != authz.ActorUser || id.PlatformAdmin ||
		id.Source != authz.SourceJWT || id.CredentialType != string(middleware.CredentialSessionCookie) {
		t.Errorf("dual-role cookie identity = %+v, want session cookie tenant identity", id)
	}

	// Without a matching hint the independent platform audit identity wins
	// over memberships and never selects a tenant implicitly.
	for _, hint := range []string{"", tenantC} {
		id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, hint)
		if err != nil {
			t.Fatalf("dual-role hint %q error = %+v", hint, err)
		}
		if id.TenantID != "" || id.ActorType != authz.ActorPlatformAdmin || id.Source != authz.SourcePlatform ||
			!id.PlatformAdmin || id.CredentialType != string(middleware.CredentialSessionBearer) {
			t.Errorf("dual-role hint %q identity = %+v, want independent platform audit identity", hint, id)
		}
	}

	// Pure platform administrators never inherit a tenant from a hint.
	id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: pure}, tenantA)
	if err != nil || id.TenantID != "" || !id.PlatformAdmin || id.ActorType != authz.ActorPlatformAdmin {
		t.Errorf("pure platform admin resolution = %+v, %+v; want platform audit identity with empty tenant", id, err)
	}

	// Removed and left memberships are not effective memberships and cannot
	// switch the identity into a tenant.
	for _, hint := range []string{tenantA, tenantB} {
		id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: removed}, hint)
		if err != nil || id.TenantID != "" || !id.PlatformAdmin || id.ActorType != authz.ActorPlatformAdmin {
			t.Errorf("removed-membership platform admin hint %q = %+v, %+v; want platform audit identity", hint, id, err)
		}
	}

	// Restricted memberships are active rows: resolution switches to the
	// tenant identity and leaves the restriction to normal authorization.
	id, err = resolve(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: restricted}, tenantA)
	if err != nil {
		t.Fatalf("restricted dual-role resolution error = %+v", err)
	}
	if id.TenantID != tenantA || id.ActorType != authz.ActorUser || id.PlatformAdmin {
		t.Errorf("restricted dual-role identity = %+v, want tenant-scoped user identity", id)
	}
	access, accessErr := d.LoadAccess(context.Background(), id, Scope{Kind: ScopeKindTenant, TenantID: tenantA})
	if accessErr != nil {
		t.Fatalf("restricted dual-role access error = %+v", accessErr)
	}
	if access.Tenant.MembershipStatus != authz.MembershipRestricted || access.Tenant.Role != authz.TenantRoleGuest {
		t.Errorf("restricted dual-role access = %+v, want restricted guest facts", access.Tenant)
	}
}

func TestPGDirectoryPlatformAdminTenantResolution(t *testing.T) {
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	tenantC := testUUID(t, 3)
	dual := testUUID(t, 20)
	const (
		platformAdminSQL = "FROM platform_admin"
		membershipSQL    = "FROM tenant_membership"
	)

	resolve := func(t *testing.T, q *scriptedPGQueryer, p middleware.Principal, hint string) (Identity, *Error) {
		t.Helper()
		d := NewPGDirectory(q)
		id, err := d.ResolveIdentity(context.Background(), p, hint)
		if len(q.steps) != 0 {
			t.Errorf("unconsumed scripted queries: %+v", q.steps)
		}
		return id, err
	}

	t.Run("dual role matching hint switches to tenant-scoped JWT identity", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
			{match: membershipSQL, values: []any{tenantA + "," + tenantB}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, tenantA)
		if err != nil {
			t.Fatalf("dual role JWT resolution error = %+v", err)
		}
		if id.TenantID != tenantA || id.UserID != dual || id.EffectiveUserID != dual ||
			id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT ||
			id.CredentialType != string(middleware.CredentialSessionBearer) {
			t.Errorf("dual role JWT identity = %+v", id)
		}
	})

	t.Run("dual role matching hint preserves PAT source", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
			{match: membershipSQL, values: []any{tenantA + "," + tenantB}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: dual}, " "+tenantB+" ")
		if err != nil {
			t.Fatalf("dual role PAT resolution error = %+v", err)
		}
		if id.TenantID != tenantB || id.ActorType != authz.ActorUser || id.PlatformAdmin ||
			id.Source != authz.SourcePAT || id.CredentialType != string(middleware.CredentialPAT) {
			t.Errorf("dual role PAT identity = %+v", id)
		}
	})

	t.Run("dual role without hint keeps platform audit identity without membership query", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, "")
		if err != nil {
			t.Fatalf("dual role no hint resolution error = %+v", err)
		}
		if id.TenantID != "" || id.ActorType != authz.ActorPlatformAdmin || id.Source != authz.SourcePlatform ||
			!id.PlatformAdmin || id.CredentialType != string(middleware.CredentialSessionBearer) {
			t.Errorf("dual role no hint identity = %+v", id)
		}
	})

	t.Run("dual role unmatched hint keeps platform audit identity", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
			{match: membershipSQL, values: []any{tenantA + "," + tenantB}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, tenantC)
		if err != nil {
			t.Fatalf("dual role unmatched hint resolution error = %+v", err)
		}
		if id.TenantID != "" || id.ActorType != authz.ActorPlatformAdmin || !id.PlatformAdmin {
			t.Errorf("dual role unmatched hint identity = %+v", id)
		}
	})

	t.Run("pure platform admin hint keeps platform audit identity", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
			{match: membershipSQL, values: []any{""}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, tenantA)
		if err != nil {
			t.Fatalf("pure platform admin resolution error = %+v", err)
		}
		if id.TenantID != "" || id.ActorType != authz.ActorPlatformAdmin || !id.PlatformAdmin {
			t.Errorf("pure platform admin identity = %+v", id)
		}
	})

	t.Run("non platform admin resolution unchanged", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{false}},
			{match: membershipSQL, values: []any{tenantA}},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}, "")
		if err != nil {
			t.Fatalf("non platform admin resolution error = %+v", err)
		}
		if id.TenantID != tenantA || id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT {
			t.Errorf("non platform admin identity = %+v", id)
		}
	})

	t.Run("platform admin lookup failure fails closed and audits security event", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, err: errors.New("database unavailable")},
		}}
		p := middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dual}
		id, err := resolve(t, q, p, tenantA)
		if err == nil || err.Status != http.StatusInternalServerError || err.Code != CodeInternal {
			t.Fatalf("platform admin lookup failure = %+v, want 500 INTERNAL", err)
		}
		if err.resolution == nil || !err.resolution.security || err.resolution.reason != "platform_admin_lookup_failed" {
			t.Errorf("platform admin lookup failure resolution = %+v", err.resolution)
		}
		if id.UserID != dual || id.EffectiveUserID != dual || id.TenantID != "" ||
			id.ActorType != authz.ActorUser || id.Source != authz.SourceJWT ||
			id.CredentialType != string(middleware.CredentialSessionBearer) {
			t.Errorf("platform admin lookup failure partial identity = %+v", id)
		}
	})

	t.Run("dual role membership lookup failure fails closed with partial identity", func(t *testing.T) {
		q := &scriptedPGQueryer{t: t, steps: []scriptedPGStep{
			{match: platformAdminSQL, values: []any{true}},
			{match: membershipSQL, err: errors.New("database unavailable")},
		}}
		id, err := resolve(t, q, middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: dual}, tenantA)
		if err == nil || err.Status != http.StatusInternalServerError || err.Code != CodeInternal {
			t.Fatalf("dual role membership lookup failure = %+v, want 500 INTERNAL", err)
		}
		if err.resolution == nil || !err.resolution.security || err.resolution.reason != "tenant_lookup_failed" {
			t.Errorf("dual role membership lookup failure resolution = %+v", err.resolution)
		}
		if id.UserID != dual || id.EffectiveUserID != dual || id.TenantID != "" ||
			id.ActorType != authz.ActorUser || id.PlatformAdmin ||
			id.Source != authz.SourcePAT || id.CredentialType != string(middleware.CredentialPAT) {
			t.Errorf("dual role membership lookup failure partial identity = %+v", id)
		}
	})
}

func TestPGDirectoryPlatformAdminTenantResolutionIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire PostgreSQL test connection: %v", err)
	}
	defer conn.Release()

	for _, stmt := range []string{
		`SET search_path TO pg_temp`,
		`CREATE TEMP TABLE platform_admin (
			user_id uuid NOT NULL,
			revoked_at timestamptz
		)`,
		`CREATE TEMP TABLE tenant_membership (
			tenant_id uuid NOT NULL,
			user_id uuid NOT NULL,
			status text NOT NULL,
			role text NOT NULL
		)`,
	} {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			t.Fatalf("prepare temp auth tables: %v", err)
		}
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `DROP TABLE IF EXISTS platform_admin, tenant_membership`)
		_, _ = conn.Exec(context.Background(), `RESET search_path`)
	}()

	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	tenantC := testUUID(t, 3)
	dual := testUUID(t, 20)
	pure := testUUID(t, 21)
	revoked := testUUID(t, 22)
	member := testUUID(t, 23)

	if _, err := conn.Exec(ctx, `
		INSERT INTO platform_admin (user_id, revoked_at)
		VALUES ($1, NULL), ($2, NULL), ($3, now())
	`, dual, pure, revoked); err != nil {
		t.Fatalf("insert platform_admin fixtures: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO tenant_membership (tenant_id, user_id, status, role)
		VALUES ($1, $2, 'active', 'admin'),
		       ($3, $2, 'active', 'member'),
		       ($4, $2, 'removed', 'admin'),
		       ($4, $2, 'left', 'member'),
		       ($1, $5, 'active', 'member'),
		       ($1, $6, 'active', 'admin')
	`, tenantA, dual, tenantB, tenantC, member, revoked); err != nil {
		t.Fatalf("insert tenant_membership fixtures: %v", err)
	}

	d := NewPGDirectory(conn)
	bearer := func(userID string) middleware.Principal {
		return middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}
	}

	t.Run("dual role matching membership uses tenant identity", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			hint   string
			tenant string
		}{
			{"tenant A", tenantA, tenantA},
			{"tenant B", tenantB, tenantB},
			{"trimmed tenant A", " " + tenantA + " ", tenantA},
		} {
			t.Run(tc.name, func(t *testing.T) {
				id, aerr := d.ResolveIdentity(ctx, bearer(dual), tc.hint)
				if aerr != nil {
					t.Fatalf("resolve dual role: %+v", aerr)
				}
				if id.TenantID != tc.tenant || id.UserID != dual || id.EffectiveUserID != dual ||
					id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT {
					t.Errorf("dual role identity = %+v, want tenant %s user identity", id, tc.tenant)
				}
			})
		}
	})

	t.Run("dual role absent removed left or unmatched membership keeps audit identity", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			hint string
		}{
			{"absent hint", ""},
			{"removed and left only", tenantC},
			{"unknown tenant", testUUID(t, 4)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				id, aerr := d.ResolveIdentity(ctx, bearer(dual), tc.hint)
				if aerr != nil {
					t.Fatalf("resolve dual role audit view: %+v", aerr)
				}
				if id.TenantID != "" || id.UserID != dual || id.EffectiveUserID != dual ||
					id.ActorType != authz.ActorPlatformAdmin || !id.PlatformAdmin || id.Source != authz.SourcePlatform {
					t.Errorf("dual role audit identity = %+v", id)
				}
			})
		}
	})

	t.Run("pure platform admin never switches to tenant identity", func(t *testing.T) {
		id, aerr := d.ResolveIdentity(ctx, bearer(pure), tenantA)
		if aerr != nil {
			t.Fatalf("resolve pure platform admin: %+v", aerr)
		}
		if id.TenantID != "" || id.ActorType != authz.ActorPlatformAdmin || !id.PlatformAdmin || id.Source != authz.SourcePlatform {
			t.Errorf("pure platform admin identity = %+v", id)
		}
	})

	t.Run("revoked platform admin uses ordinary membership resolution", func(t *testing.T) {
		id, aerr := d.ResolveIdentity(ctx, bearer(revoked), tenantA)
		if aerr != nil {
			t.Fatalf("resolve revoked platform admin: %+v", aerr)
		}
		if id.TenantID != tenantA || id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT {
			t.Errorf("revoked platform admin identity = %+v", id)
		}
	})

	t.Run("ordinary member resolution unchanged", func(t *testing.T) {
		id, aerr := d.ResolveIdentity(ctx, bearer(member), tenantA)
		if aerr != nil {
			t.Fatalf("resolve ordinary member: %+v", aerr)
		}
		if id.TenantID != tenantA || id.ActorType != authz.ActorUser || id.PlatformAdmin || id.Source != authz.SourceJWT {
			t.Errorf("ordinary member identity = %+v", id)
		}
	})
}

type scriptedPGStep struct {
	match  string
	values []any
	err    error
}

type scriptedPGQueryer struct {
	t     *testing.T
	steps []scriptedPGStep
}

func (q *scriptedPGQueryer) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if len(q.steps) == 0 {
		q.t.Errorf("unexpected SQL query: %s", compactSQL(sql))
		return scriptedRow{err: errors.New("unexpected query")}
	}
	step := q.steps[0]
	q.steps = q.steps[1:]
	if step.match != "" && !strings.Contains(sql, step.match) {
		q.t.Errorf("SQL query %q does not contain %q", compactSQL(sql), step.match)
		return scriptedRow{err: fmt.Errorf("query %q does not match %q", compactSQL(sql), step.match)}
	}
	return scriptedRow{values: step.values, err: step.err}
}

func compactSQL(sql string) string {
	return strings.Join(strings.Fields(sql), " ")
}

type scriptedRow struct {
	values []any
	err    error
}

func (r scriptedRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("Scan destinations = %d, scripted values = %d", len(dest), len(r.values))
	}
	for i, target := range dest {
		switch d := target.(type) {
		case *bool:
			v, ok := r.values[i].(bool)
			if !ok {
				return fmt.Errorf("scripted value %d is %T, want bool", i, r.values[i])
			}
			*d = v
		case *string:
			v, ok := r.values[i].(string)
			if !ok {
				return fmt.Errorf("scripted value %d is %T, want string", i, r.values[i])
			}
			*d = v
		case *int64:
			v, ok := r.values[i].(int64)
			if !ok {
				return fmt.Errorf("scripted value %d is %T, want int64", i, r.values[i])
			}
			*d = v
		default:
			return fmt.Errorf("unsupported Scan destination %T", target)
		}
	}
	return nil
}
