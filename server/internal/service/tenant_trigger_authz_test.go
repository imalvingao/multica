package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func pgUUIDFromString(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	u, err := uuid.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return pgtype.UUID{Bytes: u, Valid: true}
}

func TestTenantTriggerDeniedChecksTenantAndMembership(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	tenantID := uuid.NewString()
	wsID := uuid.NewString()
	userID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name, status, source) VALUES ($1,'Trigger Tenant','active','platform')`, tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace (id, name, slug, tenant_id) VALUES ($1,'Trigger WS',$2,$3)`, wsID, "trigger-ws-"+wsID[:8], tenantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM workspace WHERE id=$1`, wsID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenant WHERE id=$1`, tenantID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenant_membership WHERE tenant_id=$1`, tenantID)
	})
	ws := pgUUIDFromString(t, wsID)
	user := pgUUIDFromString(t, userID)

	// Legacy mode never denies so pre-multi-tenant behavior is unchanged.
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	if denied, err := tenantTriggerDenied(ctx, q, ws, user); err != nil || denied {
		t.Fatalf("legacy mode denied=%v err=%v, want false", denied, err)
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	// No membership yet: denied.
	if denied, err := tenantTriggerDenied(ctx, q, ws, user); err != nil || !denied {
		t.Fatalf("missing membership denied=%v err=%v, want true", denied, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_membership (tenant_id, user_id, role, status) VALUES ($1,$2,'member','active')`, tenantID, userID); err != nil {
		t.Fatal(err)
	}
	if denied, err := tenantTriggerDenied(ctx, q, ws, user); err != nil || denied {
		t.Fatalf("active membership denied=%v err=%v, want false", denied, err)
	}
	// Suspended tenant denies even an active member.
	if _, err := pool.Exec(ctx, `UPDATE tenant SET status='suspended' WHERE id=$1`, tenantID); err != nil {
		t.Fatal(err)
	}
	if denied, err := tenantTriggerDenied(ctx, q, ws, user); err != nil || !denied {
		t.Fatalf("suspended tenant denied=%v err=%v, want true", denied, err)
	}
	// Removed membership denies even when tenant is active again.
	if _, err := pool.Exec(ctx, `UPDATE tenant SET status='active' WHERE id=$1`, tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1 AND user_id=$2`, tenantID, userID); err != nil {
		t.Fatal(err)
	}
	if denied, err := tenantTriggerDenied(ctx, q, ws, user); err != nil || !denied {
		t.Fatalf("removed membership denied=%v err=%v, want true", denied, err)
	}
}
