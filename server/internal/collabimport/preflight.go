package collabimport

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
)

// Querier is satisfied by pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ConflictChecker reports pending tenantmigrate conflicts in the target
// tenant. The default implementation reuses tenantmigrate.Inventory so the
// import sees the exact same conflict rules as the tenant rollout.
type ConflictChecker interface {
	PendingConflicts(ctx context.Context, pool *pgxpool.Pool, tenantID string) (ids []string, byType map[string]int, readyForTenantMode bool, err error)
}

type tenantMigrateConflictChecker struct{}

func (tenantMigrateConflictChecker) PendingConflicts(ctx context.Context, pool *pgxpool.Pool, tenantID string) ([]string, map[string]int, bool, error) {
	_, conflicts, err := tenantmigrate.Inventory(ctx, pool, tenantmigrate.Options{TenantID: tenantID})
	if err != nil {
		return nil, nil, false, err
	}
	ids := []string{}
	byType := map[string]int{}
	for _, item := range conflicts.Items {
		if item.Status == "resolved" {
			continue
		}
		ids = append(ids, item.ID)
		byType[item.Type]++
	}
	sort.Strings(ids)
	return ids, byType, conflicts.Readiness.ReadyForTenantMode, nil
}

// targetState is the verified real-ID mapping for focused scopes and users.
type targetState struct {
	tenantID            string
	operatorID          string
	workspaceOldToID    map[string][]string
	projectOldToID      map[string][]string
	projectWorkspaceID  map[string]string // project real ID -> workspace real ID
	projectWorkspaceOld map[string]string // project real ID -> workspace old id
	userOldToID         map[string][]string
	validWorkspaces     map[string]bool
	validProjects       map[string]bool
	validUsers          map[string]bool
	memberUsers         map[string]bool
}

// preflightResult is the read-only verification of the authorized target.
type preflightResult struct {
	target    targetState
	preflight TenantPreflightReport
	issues    []string
	blocking  bool
}

func runPreflight(ctx context.Context, pool *pgxpool.Pool, q Querier, in *Inputs, checker ConflictChecker) preflightResult {
	res := preflightResult{
		target: targetState{
			tenantID:            in.Manifest.Target.TenantID,
			operatorID:          in.Manifest.OperatorUserID,
			workspaceOldToID:    map[string][]string{},
			projectOldToID:      map[string][]string{},
			projectWorkspaceID:  map[string]string{},
			projectWorkspaceOld: map[string]string{},
			userOldToID:         map[string][]string{},
			validWorkspaces:     map[string]bool{},
			validProjects:       map[string]bool{},
			validUsers:          map[string]bool{},
			memberUsers:         map[string]bool{},
		},
		preflight: TenantPreflightReport{
			TenantID:        in.Manifest.Target.TenantID,
			ConflictIDs:     []string{},
			ConflictsByType: map[string]int{},
			Issues:          []string{},
		},
	}
	addIssue := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		res.issues = append(res.issues, msg)
		res.preflight.Issues = append(res.preflight.Issues, msg)
	}

	// Target tenant must already exist as active master data.
	var tenantStatus string
	if err := q.QueryRow(ctx, `SELECT status FROM tenant WHERE id = $1::uuid`, res.target.tenantID).Scan(&tenantStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			addIssue("target tenant %s does not exist", res.target.tenantID)
		} else {
			addIssue("verify target tenant: %v", err)
		}
	} else if tenantStatus != "active" {
		addIssue("target tenant %s status is %q, want active", res.target.tenantID, tenantStatus)
	}

	// The import operator must be an active tenant admin; an ordinary member
	// or guest cannot authorize or execute an import.
	var operatorRole, operatorStatus string
	if err := q.QueryRow(ctx, `
		SELECT role, status FROM tenant_membership
		WHERE tenant_id = $1::uuid AND user_id = $2::uuid
	`, res.target.tenantID, res.target.operatorID).Scan(&operatorRole, &operatorStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			addIssue("operator %s has no tenant membership in %s", res.target.operatorID, res.target.tenantID)
		} else {
			addIssue("verify operator membership: %v", err)
		}
	} else if operatorRole != "admin" || operatorStatus != "active" {
		addIssue("operator %s must be an active tenant admin (role=%s status=%s)", res.target.operatorID, operatorRole, operatorStatus)
	}

	// Workspace mappings: every real workspace must exist and belong to the
	// target tenant. Duplicate old_id mappings remain ambiguous for the planner
	// to quarantine or resolve.
	for _, w := range in.Manifest.Target.Workspaces {
		res.target.workspaceOldToID[w.OldID] = append(res.target.workspaceOldToID[w.OldID], w.WorkspaceID)
		var wsTenant string
		if err := q.QueryRow(ctx, `SELECT COALESCE(tenant_id::text, '') FROM workspace WHERE id = $1::uuid`, w.WorkspaceID).Scan(&wsTenant); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				addIssue("workspace mapping %s -> %s: workspace does not exist", w.OldID, w.WorkspaceID)
			} else {
				addIssue("workspace mapping %s: %v", w.OldID, err)
			}
			continue
		}
		if wsTenant != res.target.tenantID {
			addIssue("workspace mapping %s -> %s belongs to tenant %q, want %s", w.OldID, w.WorkspaceID, wsTenant, res.target.tenantID)
			continue
		}
		res.target.validWorkspaces[w.WorkspaceID] = true
	}

	// Project mappings: verify real project and containment in its mapped
	// workspace plus the target tenant.
	for _, p := range in.Manifest.Target.Projects {
		res.target.projectOldToID[p.OldID] = append(res.target.projectOldToID[p.OldID], p.ProjectID)
		var wsID, wsTenant string
		if err := q.QueryRow(ctx, `
			SELECT p.workspace_id::text, COALESCE(w.tenant_id::text, '')
			  FROM project p LEFT JOIN workspace w ON w.id = p.workspace_id
			 WHERE p.id = $1::uuid
		`, p.ProjectID).Scan(&wsID, &wsTenant); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				addIssue("project mapping %s -> %s: project does not exist", p.OldID, p.ProjectID)
			} else {
				addIssue("project mapping %s: %v", p.OldID, err)
			}
			continue
		}
		res.target.projectWorkspaceID[p.ProjectID] = wsID
		res.target.projectWorkspaceOld[p.ProjectID] = p.WorkspaceOldID
		if wsTenant != res.target.tenantID {
			addIssue("project mapping %s -> %s belongs to tenant %q, want %s", p.OldID, p.ProjectID, wsTenant, res.target.tenantID)
			continue
		}
		if wsIDs := res.target.workspaceOldToID[p.WorkspaceOldID]; len(wsIDs) == 1 && wsIDs[0] != wsID {
			addIssue("project mapping %s -> %s belongs to workspace %s, mapped workspace %s -> %s", p.OldID, p.ProjectID, wsID, p.WorkspaceOldID, wsIDs[0])
			continue
		}
		res.target.validProjects[p.ProjectID] = true
	}

	// User mappings: verify each real user exists and has an active membership
	// in the target tenant. Invalid user mappings quarantine dependent people
	// instead of granting anything.
	for _, u := range in.Manifest.Users {
		res.target.userOldToID[u.OldID] = append(res.target.userOldToID[u.OldID], u.UserID)
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM "user" WHERE id = $1::uuid)`, u.UserID).Scan(&exists); err != nil {
			addIssue("verify user mapping %s: %v", u.OldID, err)
			continue
		}
		if !exists {
			continue
		}
		res.target.validUsers[u.UserID] = true
		var membership bool
		if err := q.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM tenant_membership
				WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND status = 'active'
			)
		`, res.target.tenantID, u.UserID).Scan(&membership); err != nil {
			addIssue("verify user membership %s: %v", u.OldID, err)
			continue
		}
		if membership {
			res.target.memberUsers[u.UserID] = true
			res.preflight.VerifiedUsers++
		}
	}

	// Verify tenantmigrate conflicts and readiness for the target tenant.
	if checker == nil {
		checker = tenantMigrateConflictChecker{}
	}
	if pool == nil {
		addIssue("tenantmigrate conflict check requires a database pool")
	} else {
		ids, byType, ready, err := checker.PendingConflicts(ctx, pool, res.target.tenantID)
		if err != nil {
			addIssue("tenantmigrate conflict check failed: %v", err)
		} else {
			res.preflight.ConflictIDs = ids
			if res.preflight.ConflictIDs == nil {
				res.preflight.ConflictIDs = []string{}
			}
			res.preflight.ConflictsByType = byType
			if res.preflight.ConflictsByType == nil {
				res.preflight.ConflictsByType = map[string]int{}
			}
			res.preflight.PendingConflicts = len(ids)
			res.preflight.ReadyForTenantMode = ready
			if len(ids) > 0 {
				addIssue("tenantmigrate has %d unresolved conflict(s): %s", len(ids), strings.Join(ids, ", "))
			}
		}
	}

	res.preflight.TargetIDsVerified = len(res.issues) == 0
	res.blocking = len(res.issues) > 0 || in.Manifest == nil
	return res
}
