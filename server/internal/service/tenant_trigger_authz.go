package service

import (
	"context"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func tenantTriggerChecksEnabled() bool {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	return mode == "dual" || mode == "tenant"
}

// tenantTriggerDenied reports whether a scheduled/planned/webhook trigger must
// be stopped before execution because its tenant is not active or its
// creator/requester no longer holds active tenant membership. Legacy mode
// always returns false so pre-multi-tenant behavior is unchanged.
func tenantTriggerDenied(ctx context.Context, q *db.Queries, workspaceID, userID pgtype.UUID) (bool, error) {
	if !tenantTriggerChecksEnabled() || !workspaceID.Valid {
		return false, nil
	}
	status, err := q.GetTenantStatusForWorkspace(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	if status != "active" {
		return true, nil
	}
	if !userID.Valid {
		return true, nil
	}
	active, err := q.IsTenantMembershipActive(ctx, db.IsTenantMembershipActiveParams{ID: workspaceID, UserID: userID})
	if err != nil {
		return false, err
	}
	return !active, nil
}
