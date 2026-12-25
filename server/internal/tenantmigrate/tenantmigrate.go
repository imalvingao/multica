// Package tenantmigrate implements the two-phase tenant data migration and
// readiness checks: inventory/preflight/apply/verify/rollback plus the
// service-start preflight for dual and tenant modes.
//
// The only supported sequence is:
//
//	migrate up --to 992 -> tenant-migrate apply -> migrate up --to 993 -> verify
//
// Rollback: migrate down --to 992 -> tenant-migrate rollback -> migrate down --to 986.
package tenantmigrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/authz"
)

// Versions and state constants shared by verify, runtime preflight and rollback.
const (
	ConstraintMigrationPrefix  = "993_"
	ConstraintMigrationVersion = "993_tenant_constraints"
	StateKey                   = "default"
	PhaseApplied               = "applied"
	PhaseRolledBack            = "rolled_back"
	DefaultTenantName          = "Default Organization"
	MigrationMarker            = "tenant_migration_v1"
)

// Options configure inventory/preflight/apply.
type Options struct {
	DefaultTenantName string
	AdminEmail        string
	BatchSize         int
	ReportDir         string
	AllowConflicts    bool
	DryRun            bool
	// TenantID, when set, restricts inventory and conflict scans to one tenant.
	// The migration CLI leaves it empty (whole database); tenant console and
	// platform proxy endpoints pass the target tenant so reports never leak
	// other tenants' workspaces.
	TenantID string
}

func (o Options) tenantName() string {
	if strings.TrimSpace(o.DefaultTenantName) != "" {
		return strings.TrimSpace(o.DefaultTenantName)
	}
	if v := strings.TrimSpace(os.Getenv("DEFAULT_TENANT_NAME")); v != "" {
		return v
	}
	return DefaultTenantName
}

func (o Options) adminEmail() string {
	if strings.TrimSpace(o.AdminEmail) != "" {
		return strings.TrimSpace(o.AdminEmail)
	}
	return strings.TrimSpace(os.Getenv("DEFAULT_TENANT_ADMIN_EMAIL"))
}

func (o Options) batchSize() int {
	if o.BatchSize > 0 {
		return o.BatchSize
	}
	return 1000
}

func (o Options) tenantFilter() any {
	if strings.TrimSpace(o.TenantID) == "" {
		return nil
	}
	return strings.TrimSpace(o.TenantID)
}

// MigrationEnabled reports whether write commands are explicitly enabled.
func MigrationEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MIGRATION_ENABLED"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Mode is the server tenant mode from MULTICA_TENANT_MODE (default legacy).
type Mode string

const (
	ModeLegacy Mode = "legacy"
	ModeDual   Mode = "dual"
	ModeTenant Mode = "tenant"
)

// ModeFromEnv resolves MULTICA_TENANT_MODE. Unknown values fail closed.
func ModeFromEnv() (Mode, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	switch raw {
	case "", "legacy":
		return ModeLegacy, nil
	case "dual":
		return ModeDual, nil
	case "tenant":
		return ModeTenant, nil
	default:
		return "", fmt.Errorf("invalid MULTICA_TENANT_MODE %q (want legacy, dual or tenant)", raw)
	}
}

type schemaState struct {
	AppliedVersions map[string]bool
	PreBackfillOK   bool
	HasConstraint   bool
	ConstraintCols  int // number of the 4 constrained columns that are NOT NULL
}

func inspectSchema(ctx context.Context, pool *pgxpool.Pool) (schemaState, error) {
	st := schemaState{AppliedVersions: map[string]bool{}}
	rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return st, fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return st, err
		}
		st.AppliedVersions[v] = true
		if strings.HasPrefix(v, ConstraintMigrationPrefix) {
			st.HasConstraint = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	required := []int{987, 988, 989, 990, 991, 992}
	st.PreBackfillOK = true
	for _, n := range required {
		found := false
		for v := range st.AppliedVersions {
			if strings.HasPrefix(v, fmt.Sprintf("%d_", n)) {
				found = true
				break
			}
		}
		if !found {
			st.PreBackfillOK = false
			break
		}
	}
	// Count NOT NULL among the four constraint columns.
	colRows, err := pool.Query(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND is_nullable = 'NO'
		  AND ((table_name='workspace' AND column_name='tenant_id')
		    OR (table_name='agent' AND column_name IN ('tenant_id','scope_type','scope_id')))
	`)
	if err != nil {
		return st, fmt.Errorf("inspect constrained columns: %w", err)
	}
	for colRows.Next() {
		if err := colRows.Scan(&st.ConstraintCols); err != nil {
			colRows.Close()
			return st, err
		}
	}
	colRows.Close()
	return st, colRows.Err()
}

func (s schemaState) constraintReady() bool {
	return s.HasConstraint && s.ConstraintCols == 4
}

// ---------------------------------------------------------------------------
// Reports
// ---------------------------------------------------------------------------

type DefaultTenantPlan struct {
	Name                 string `json:"name"`
	PlannedStatus        string `json:"planned_status"`
	AdminEmailConfigured bool   `json:"admin_email_configured"`
}

type OwnerCandidate struct {
	UserID     string `json:"user_id"`
	EmailHash  string `json:"email_hash"`
	Workspaces int    `json:"workspaces"`
}

type DefaultTenantCandidate struct {
	TenantName      string           `json:"tenant_name"`
	WorkspaceCount  int              `json:"workspace_count"`
	OwnerCandidates []OwnerCandidate `json:"owner_candidates"`
}

type InventoryMemberCounts struct {
	Owner  int `json:"owner"`
	Admin  int `json:"admin"`
	Member int `json:"member"`
	Guest  int `json:"guest"`
}

type InventoryProject struct {
	ID                     string `json:"id"`
	Title                  string `json:"title,omitempty"`
	Visibility             string `json:"visibility"`
	EffectiveAccessors     int    `json:"effective_accessors"`
	ExplicitProjectMembers int    `json:"explicit_project_members"`
}

type InventoryAgent struct {
	ID                 string   `json:"id"`
	PermissionMode     string   `json:"permission_mode"`
	Targets            []string `json:"targets"`
	ProposedScope      string   `json:"proposed_scope"`
	LegacyBehaviorKept bool     `json:"legacy_behavior_kept"`
}

type InventoryWorkspace struct {
	ID       string                `json:"id"`
	Slug     string                `json:"slug"`
	Members  InventoryMemberCounts `json:"members"`
	Projects []InventoryProject    `json:"projects"`
	Agents   []InventoryAgent      `json:"agents"`
}

// InventoryReport is permission-inventory.json.
type InventoryReport struct {
	GeneratedAt             string                   `json:"generated_at"`
	SourceDB                string                   `json:"source_db"`
	DefaultTenant           DefaultTenantPlan        `json:"default_tenant"`
	DefaultTenantCandidates []DefaultTenantCandidate `json:"default_tenant_candidates"`
	Workspaces              []InventoryWorkspace     `json:"workspaces"`
}

// ConflictItem is one entry of conflicts.json.
type ConflictItem struct {
	ID                        string   `json:"id"`
	Type                      string   `json:"type"`
	WorkspaceID               string   `json:"workspace_id,omitempty"`
	ObjectType                string   `json:"object_type"`
	ObjectID                  string   `json:"object_id"`
	UserID                    string   `json:"user_id,omitempty"`
	ExistingProjects          []string `json:"existing_projects,omitempty"`
	CurrentEffectiveAccess    []string `json:"current_effective_access"`
	TargetRuleEffectiveAccess []string `json:"target_rule_effective_access"`
	Impact                    string   `json:"impact"`
	RecommendedResolution     string   `json:"recommended_resolution"`
	SupportedDecisions        []string `json:"supported_decisions"`
	Status                    string   `json:"status"`
	ResolvedBy                *string  `json:"resolved_by"`
	Resolution                *string  `json:"resolution"`
	ExpectedHash              string   `json:"expected_hash"`
}

// defaultConflictDecision is the decision accepted by the resolver for every
// conflict type that has no type-specific handling: it keeps the legacy
// behavior and records the acknowledgement without mutating data.
const defaultConflictDecision = "keep_legacy"

type conflictDecisionPolicy struct {
	recommended string
	supported   []string
}

// conflictDecisionPolicies is the single authoritative mapping between a
// conflict type and the decisions the resolver accepts. Conflict reporting
// (recommended_resolution / supported_decisions) and conflict resolution
// validation both read this table, so the recommendation a UI submits can
// never be rejected by the resolver.
var conflictDecisionPolicies = map[string]conflictDecisionPolicy{
	"guest_membership": {
		recommended: "keep_guest",
		supported:   []string{"promote_member", "keep_guest"},
	},
	"legacy_project_visibility": {
		recommended: "convert_project",
		supported:   []string{"convert_project", "keep_legacy"},
	},
	"legacy_private_project_admin_access": {
		recommended: "keep_legacy",
		supported:   []string{"convert_project", "keep_legacy"},
	},
	"private_agent_scope": {
		recommended: defaultConflictDecision,
		supported:   []string{defaultConflictDecision},
	},
	"agent_member_targets": {
		recommended: defaultConflictDecision,
		supported:   []string{defaultConflictDecision},
	},
	"orphan_private_agent": {
		recommended: defaultConflictDecision,
		supported:   []string{defaultConflictDecision},
	},
	"orphan_runtime": {
		recommended: defaultConflictDecision,
		supported:   []string{defaultConflictDecision},
	},
	"multi_workspace_owner": {
		recommended: defaultConflictDecision,
		supported:   []string{defaultConflictDecision},
	},
}

// SupportedDecisions returns the decisions the resolver accepts for the given
// conflict type. Unknown types accept only keep_legacy, matching the resolver's
// default branch.
func SupportedDecisions(conflictType string) []string {
	if p, ok := conflictDecisionPolicies[conflictType]; ok {
		return append([]string(nil), p.supported...)
	}
	return []string{defaultConflictDecision}
}

// RecommendedResolution returns the recommended decision for the given
// conflict type. It is always one of SupportedDecisions(conflictType).
func RecommendedResolution(conflictType string) string {
	if p, ok := conflictDecisionPolicies[conflictType]; ok {
		return p.recommended
	}
	return defaultConflictDecision
}

// IsSupportedDecision reports whether decision is accepted for conflictType.
func IsSupportedDecision(conflictType, decision string) bool {
	for _, d := range SupportedDecisions(conflictType) {
		if d == decision {
			return true
		}
	}
	return false
}

type ConflictSummary struct {
	Total  int            `json:"total"`
	ByType map[string]int `json:"by_type"`
}

type Readiness struct {
	ReadyForTenantMode bool                 `json:"ready_for_tenant_mode"`
	DefaultTenant      DefaultTenantSummary `json:"default_tenant"`
	Blockers           []Blocker            `json:"blockers"`
}

type DefaultTenantSummary struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	AdminCount int    `json:"admin_count"`
}

type Blocker struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ConflictsReport is conflicts.json.
type ConflictsReport struct {
	GeneratedAt string          `json:"generated_at"`
	Readiness   Readiness       `json:"readiness"`
	Summary     ConflictSummary `json:"summary"`
	Items       []ConflictItem  `json:"items"`
}

func hashString(parts ...string) string {
	h := sha256.New()
	h.Write([]byte(strings.Join(parts, "|")))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func maskDBURL(raw string) string {
	if raw == "" {
		return ""
	}
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		return "redacted"
	}
	prefix := "postgres://"
	if i := strings.Index(raw, "://"); i >= 0 {
		prefix = raw[:i+3]
	}
	rest := raw[at+1:]
	if q := strings.Index(rest, "?"); q >= 0 {
		rest = rest[:q]
	}
	return prefix + "redacted@" + rest
}

// Inventory scans existing data without modifying anything.
func Inventory(ctx context.Context, pool *pgxpool.Pool, opts Options) (InventoryReport, ConflictsReport, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	inv := InventoryReport{
		GeneratedAt: now,
		SourceDB:    maskDBURL(os.Getenv("DATABASE_URL")),
		DefaultTenant: DefaultTenantPlan{
			Name:                 opts.tenantName(),
			PlannedStatus:        authz.TenantPendingAdmin,
			AdminEmailConfigured: opts.adminEmail() != "",
		},
		DefaultTenantCandidates: []DefaultTenantCandidate{},
		Workspaces:              []InventoryWorkspace{},
	}

	// Owners aggregated to candidate admins.
	ownerRows, err := pool.Query(ctx, `
		SELECT m.user_id::text, u.email, count(DISTINCT m.workspace_id)::int
		FROM member m
		JOIN "user" u ON u.id = m.user_id
		JOIN workspace w ON w.id = m.workspace_id
		WHERE m.role = 'owner' AND u.deleted_at IS NULL
		  AND ($1::uuid IS NULL OR w.tenant_id = $1::uuid)
		GROUP BY m.user_id, u.email
		ORDER BY count(DISTINCT m.workspace_id) DESC, m.user_id
	`, opts.tenantFilter())
	if err != nil {
		return inv, ConflictsReport{}, err
	}
	candidates := []OwnerCandidate{}
	multiOwner := []ConflictItem{}
	for ownerRows.Next() {
		var uid, email string
		var count int
		if err := ownerRows.Scan(&uid, &email, &count); err != nil {
			ownerRows.Close()
			return inv, ConflictsReport{}, err
		}
		emailHash := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
		candidates = append(candidates, OwnerCandidate{UserID: uid, EmailHash: hex.EncodeToString(emailHash[:8]), Workspaces: count})
		if count > 1 {
			multiOwner = append(multiOwner, ConflictItem{
				Type: "multi_workspace_owner", ObjectType: "member", ObjectID: uid, UserID: uid,
				CurrentEffectiveAccess: []string{uid}, TargetRuleEffectiveAccess: []string{uid},
				Impact: "behavior_unchanged_but_flagged",
			})
		}
	}
	ownerRows.Close()
	inv.DefaultTenantCandidates = append(inv.DefaultTenantCandidates, DefaultTenantCandidate{
		TenantName: opts.tenantName(), WorkspaceCount: len(inv.Workspaces), OwnerCandidates: candidates,
	})

	wsRows, err := pool.Query(ctx, `
		SELECT id::text, slug FROM workspace
		WHERE ($1::uuid IS NULL OR tenant_id = $1::uuid)
		ORDER BY slug, id
	`, opts.tenantFilter())
	if err != nil {
		return inv, ConflictsReport{}, err
	}
	type wsRow struct{ id, slug string }
	var wss []wsRow
	for wsRows.Next() {
		var w wsRow
		if err := wsRows.Scan(&w.id, &w.slug); err != nil {
			wsRows.Close()
			return inv, ConflictsReport{}, err
		}
		wss = append(wss, w)
	}
	wsRows.Close()
	inv.DefaultTenantCandidates[0].WorkspaceCount = len(wss)

	conflicts := []ConflictItem{}

	// Load resolutions so already-resolved items show their state.
	resolutions := map[string]ConflictItem{}
	resRows, err := pool.Query(ctx, `SELECT conflict_id, decision, COALESCE(resolved_by::text,'') FROM migration_conflict_resolution`)
	if err == nil {
		for resRows.Next() {
			var cid, decision, by string
			if err := resRows.Scan(&cid, &decision, &by); err == nil {
				resolutions[cid] = ConflictItem{Status: "resolved", Resolution: &decision, ResolvedBy: &by}
			}
		}
		resRows.Close()
	}

	guestRows, err := pool.Query(ctx, `
		SELECT m.user_id::text, m.workspace_id::text,
		  COALESCE((SELECT array_agg(pm.project_id::text ORDER BY pm.project_id) FROM project_member pm WHERE pm.workspace_id=m.workspace_id AND pm.user_id=m.user_id), '{}'),
		  COALESCE(tm.role, ''), COALESCE(tm.status, '')
		FROM member m
		JOIN workspace w ON w.id = m.workspace_id
		LEFT JOIN tenant_membership tm ON tm.user_id = m.user_id AND tm.tenant_id = w.tenant_id
		WHERE m.role = 'guest'
		  AND ($1::uuid IS NULL OR w.tenant_id = $1::uuid)
		ORDER BY m.workspace_id, m.user_id
	`, opts.tenantFilter())
	if err != nil {
		return inv, ConflictsReport{}, err
	}
	if guestRows != nil {
		for guestRows.Next() {
			var uid, wid, tmRole, tmStatus string
			var projects []string
			if err := guestRows.Scan(&uid, &wid, &projects, &tmRole, &tmStatus); err != nil {
				guestRows.Close()
				return inv, ConflictsReport{}, err
			}
			promoted := tmRole != "" && !(tmRole == authz.TenantRoleGuest) && tmStatus == authz.MembershipActive
			item := ConflictItem{
				ID: "guest:" + uid + ":" + wid, Type: "guest_membership", WorkspaceID: wid,
				ObjectType: "member", ObjectID: uid, UserID: uid, ExistingProjects: projects,
				CurrentEffectiveAccess: []string{uid}, TargetRuleEffectiveAccess: []string{uid},
				Impact:       "behavior_unchanged_but_flagged",
				ExpectedHash: hashString("guest_membership", uid, wid, strings.Join(projects, ",")),
			}
			if promoted {
				item.Status = "resolved"
				d := "promote_member"
				item.Resolution = &d
			} else {
				item.Status = "pending_confirmation"
			}
			conflicts = append(conflicts, item)
		}
		guestRows.Close()
	}

	for _, w := range wss {
		iw := InventoryWorkspace{ID: w.id, Slug: w.slug, Projects: []InventoryProject{}, Agents: []InventoryAgent{}}
		if err := pool.QueryRow(ctx, `
			SELECT COALESCE(count(*) FILTER (WHERE role='owner'),0), COALESCE(count(*) FILTER (WHERE role='admin'),0),
			       COALESCE(count(*) FILTER (WHERE role='member'),0), COALESCE(count(*) FILTER (WHERE role='guest'),0)
			FROM member WHERE workspace_id=$1
		`, w.id).Scan(&iw.Members.Owner, &iw.Members.Admin, &iw.Members.Member, &iw.Members.Guest); err != nil {
			return inv, ConflictsReport{}, err
		}
		// Projects.
		pRows, err := pool.Query(ctx, `
			SELECT p.id::text, p.title, p.visibility,
			  (SELECT count(*) FROM project_member pm WHERE pm.project_id = p.id)::int,
			  CASE
			    WHEN p.legacy_access THEN
			      CASE WHEN p.visibility='private' THEN
			        (SELECT count(*) FROM (
			           SELECT pm.user_id FROM project_member pm WHERE pm.project_id=p.id
			           UNION
			           SELECT m.user_id FROM member m WHERE m.workspace_id=p.workspace_id AND m.role IN ('owner','admin')
			        ) x)::int
			      ELSE
			        (SELECT count(*) FROM member m WHERE m.workspace_id=p.workspace_id AND m.role <> 'guest')::int
			      END
			    ELSE (SELECT count(*) FROM project_member pm JOIN member m ON m.workspace_id=pm.workspace_id AND m.user_id=pm.user_id WHERE pm.project_id=p.id)::int
			  END
			FROM project p WHERE p.workspace_id=$1 ORDER BY p.id
		`, w.id)
		if err != nil {
			return inv, ConflictsReport{}, err
		}
		for pRows.Next() {
			var p InventoryProject
			var legacy bool
			if err := pRows.Scan(&p.ID, &p.Title, &p.Visibility, &p.ExplicitProjectMembers, &p.EffectiveAccessors); err != nil {
				pRows.Close()
				return inv, ConflictsReport{}, err
			}
			_ = legacy
			iw.Projects = append(iw.Projects, p)
		}
		pRows.Close()

		// Project conflicts derived from visibility.
		cRows, err := pool.Query(ctx, `
			SELECT p.id::text, p.visibility,
			  (SELECT count(*) FROM member m WHERE m.workspace_id=p.workspace_id AND m.role<>'guest')::int,
			  (SELECT COALESCE(array_agg(DISTINCT uid::text ORDER BY uid::text), '{}') FROM (
			     SELECT pm.user_id AS uid FROM project_member pm WHERE pm.project_id=p.id
			   ) q)::text[]
			FROM project p WHERE p.workspace_id=$1 AND (p.visibility='workspace' OR p.visibility='private') ORDER BY p.id
		`, w.id)
		if err != nil {
			return inv, ConflictsReport{}, err
		}
		type pcRow struct {
			id, vis     string
			memberCount int
			explicit    []string
		}
		var pcs []pcRow
		for cRows.Next() {
			var r pcRow
			if err := cRows.Scan(&r.id, &r.vis, &r.memberCount, &r.explicit); err != nil {
				cRows.Close()
				return inv, ConflictsReport{}, err
			}
			pcs = append(pcs, r)
		}
		cRows.Close()
		for _, pc := range pcs {
			if pc.vis == "workspace" {
				current, err := stringSliceQuery(ctx, pool, `SELECT COALESCE(array_agg(user_id::text ORDER BY user_id::text), '{}') FROM member WHERE workspace_id=$1 AND role<>'guest'`, w.id)
				if err != nil {
					return inv, ConflictsReport{}, err
				}
				item := ConflictItem{
					ID: "project-workspace:" + pc.id, Type: "legacy_project_visibility", WorkspaceID: w.id,
					ObjectType: "project", ObjectID: pc.id,
					CurrentEffectiveAccess: current, TargetRuleEffectiveAccess: pc.explicit,
					Impact:       "would_lose_access",
					ExpectedHash: hashString("legacy_project_visibility", w.id, pc.id, strings.Join(current, ","), strings.Join(pc.explicit, ",")),
				}
				conflicts = append(conflicts, item)
			} else if pc.vis == "private" {
				nonMemberAdmins, err := stringSliceQuery(ctx, pool, `
					SELECT COALESCE(array_agg(m.user_id::text ORDER BY m.user_id::text), '{}')
					FROM member m
					WHERE m.workspace_id=$1 AND m.role IN ('owner','admin')
					  AND NOT EXISTS (SELECT 1 FROM project_member pm WHERE pm.project_id=$2 AND pm.user_id=m.user_id)
				`, w.id, pc.id)
				if err != nil {
					return inv, ConflictsReport{}, err
				}
				if len(nonMemberAdmins) > 0 {
					current, err := stringSliceQuery(ctx, pool, `
						SELECT COALESCE(array_agg(DISTINCT uid::text ORDER BY uid::text), '{}') FROM (
							SELECT user_id AS uid FROM project_member WHERE project_id=$1
							UNION SELECT user_id FROM member WHERE workspace_id=$2 AND role IN ('owner','admin')
						) q
					`, pc.id, w.id)
					if err != nil {
						return inv, ConflictsReport{}, err
					}
					item := ConflictItem{
						ID: "project-private:" + pc.id, Type: "legacy_private_project_admin_access", WorkspaceID: w.id,
						ObjectType: "project", ObjectID: pc.id,
						CurrentEffectiveAccess: current, TargetRuleEffectiveAccess: pc.explicit,
						Impact:       "behavior_unchanged_but_flagged",
						ExpectedHash: hashString("legacy_private_project_admin_access", w.id, pc.id, strings.Join(current, ","), strings.Join(pc.explicit, ",")),
					}
					conflicts = append(conflicts, item)
				}
			}
		}

		// Agents.
		aRows, err := pool.Query(ctx, `
			SELECT a.id::text, a.permission_mode, COALESCE(a.owner_id::text,''),
			  COALESCE((SELECT array_agg(DISTINCT t.target_type || ':' || t.target_id::text) FROM agent_invocation_target t WHERE t.agent_id=a.id), '{}')
			FROM agent a WHERE a.workspace_id=$1 ORDER BY a.id
		`, w.id)
		if err != nil {
			return inv, ConflictsReport{}, err
		}
		type aRow struct {
			id, mode, owner string
			targets         []string
		}
		var ars []aRow
		for aRows.Next() {
			var r aRow
			if err := aRows.Scan(&r.id, &r.mode, &r.owner, &r.targets); err != nil {
				aRows.Close()
				return inv, ConflictsReport{}, err
			}
			ars = append(ars, r)
		}
		aRows.Close()
		for _, a := range ars {
			ia := InventoryAgent{ID: a.id, PermissionMode: a.mode, Targets: a.targets, ProposedScope: authz.ScopeWorkspace, LegacyBehaviorKept: true}
			if ia.Targets == nil {
				ia.Targets = []string{}
			}
			iw.Agents = append(iw.Agents, ia)
			if a.mode == "private" {
				ownerList := []string{}
				if a.owner != "" {
					ownerList = []string{a.owner}
				}
				conflicts = append(conflicts, ConflictItem{
					ID: "agent-private:" + a.id, Type: "private_agent_scope", WorkspaceID: w.id,
					ObjectType: "agent", ObjectID: a.id,
					CurrentEffectiveAccess: ownerList, TargetRuleEffectiveAccess: []string{a.owner},
					Impact:       "behavior_unchanged_but_flagged",
					ExpectedHash: hashString("private_agent_scope", w.id, a.id, a.owner),
				})
				if a.owner == "" {
					conflicts = append(conflicts, ConflictItem{
						ID: "agent-orphan:" + a.id, Type: "orphan_private_agent", WorkspaceID: w.id,
						ObjectType: "agent", ObjectID: a.id,
						CurrentEffectiveAccess: []string{}, TargetRuleEffectiveAccess: []string{},
						Impact:       "behavior_unchanged_but_flagged",
						ExpectedHash: hashString("orphan_private_agent", w.id, a.id),
					})
				}
			}
			if len(a.targets) > 0 || a.mode == "public_to" {
				hasMemberTarget := len(a.targets) > 1
				for _, t := range a.targets {
					if strings.HasPrefix(t, "member:") || strings.HasPrefix(t, "team:") {
						hasMemberTarget = true
					}
				}
				if hasMemberTarget || len(a.targets) > 0 {
					conflicts = append(conflicts, ConflictItem{
						ID: "agent-targets:" + a.id, Type: "agent_member_targets", WorkspaceID: w.id,
						ObjectType: "agent", ObjectID: a.id,
						CurrentEffectiveAccess: a.targets, TargetRuleEffectiveAccess: []string{"workspace"},
						Impact:       "behavior_unchanged_but_flagged",
						ExpectedHash: hashString("agent_member_targets", w.id, a.id, strings.Join(a.targets, ",")),
					})
				}
			}
		}
		inv.Workspaces = append(inv.Workspaces, iw)
	}

	// Orphan runtimes.
	rtRows, err := pool.Query(ctx, `
		SELECT r.id::text, r.workspace_id::text FROM agent_runtime r
		JOIN workspace w ON w.id = r.workspace_id
		WHERE r.owner_id IS NULL AND ($1::uuid IS NULL OR w.tenant_id = $1::uuid)
		ORDER BY r.id
	`, opts.tenantFilter())
	if err == nil {
		for rtRows.Next() {
			var id, wid string
			if err := rtRows.Scan(&id, &wid); err == nil {
				conflicts = append(conflicts, ConflictItem{
					ID: "runtime-orphan:" + id, Type: "orphan_runtime", WorkspaceID: wid,
					ObjectType: "runtime", ObjectID: id,
					CurrentEffectiveAccess: []string{}, TargetRuleEffectiveAccess: []string{},
					Impact:       "behavior_unchanged_but_flagged",
					ExpectedHash: hashString("orphan_runtime", wid, id),
				})
			}
		}
		rtRows.Close()
	}

	conflicts = append(conflicts, multiOwner...)

	// Stable ordering and conflict IDs. Items whose type/object identity has a
	// resolution recorded are marked resolved (except guest, handled above).
	sort.SliceStable(conflicts, func(i, j int) bool { return conflicts[i].ID < conflicts[j].ID })
	summary := ConflictSummary{Total: len(conflicts), ByType: map[string]int{}}
	for i := range conflicts {
		c := &conflicts[i]
		if c.Status == "" {
			c.Status = "pending_confirmation"
		}
		if res, ok := resolutions[c.ID]; ok && c.Status == "pending_confirmation" {
			c.Status = res.Status
			c.Resolution = res.Resolution
			c.ResolvedBy = res.ResolvedBy
		}
		if c.CurrentEffectiveAccess == nil {
			c.CurrentEffectiveAccess = []string{}
		}
		if c.TargetRuleEffectiveAccess == nil {
			c.TargetRuleEffectiveAccess = []string{}
		}
		if c.ExpectedHash == "" {
			c.ExpectedHash = hashString(c.Type, c.ObjectID)
		}
		c.RecommendedResolution = RecommendedResolution(c.Type)
		c.SupportedDecisions = SupportedDecisions(c.Type)
		summary.ByType[c.Type]++
	}
	_ = now
	conf := ConflictsReport{GeneratedAt: now, Summary: summary, Items: conflicts}
	readiness, err := ComputeReadiness(ctx, pool)
	if err != nil {
		return inv, conf, err
	}
	conf.Readiness = readiness
	return inv, conf, nil
}

func stringSliceQuery(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) ([]string, error) {
	var out []string
	err := pool.QueryRow(ctx, sql, args...).Scan(&out)
	if out == nil {
		out = []string{}
	}
	return out, err
}

// ---------------------------------------------------------------------------
// Preflight
// ---------------------------------------------------------------------------

// PreflightResult is the preflight report.
type PreflightResult struct {
	OK              bool              `json:"ok"`
	DefaultTenant   DefaultTenantPlan `json:"default_tenant"`
	AdminUserID     string            `json:"admin_user_id,omitempty"`
	ConflictSummary ConflictSummary   `json:"conflicts"`
	Warnings        []string          `json:"warnings"`
}

// Preflight validates parameters and migration prerequisites without writing.
func Preflight(ctx context.Context, pool *pgxpool.Pool, opts Options) (PreflightResult, error) {
	res := PreflightResult{Warnings: []string{}}
	if !MigrationEnabled() {
		return res, fmt.Errorf("MULTICA_TENANT_MIGRATION_ENABLED must be true for tenant migration commands")
	}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return res, err
	}
	if !st.PreBackfillOK {
		return res, fmt.Errorf("pre-backfill migrations 987-992 are not all applied; run `migrate up --to 992` first")
	}
	if st.HasConstraint {
		return res, fmt.Errorf("constraint migration %s is already applied; data backfill must run before it", ConstraintMigrationVersion)
	}
	var applied bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenant_migration_state WHERE key=$1 AND phase=$2)`, StateKey, PhaseApplied).Scan(&applied); err != nil {
		return res, err
	}
	if applied {
		return res, fmt.Errorf("tenant migration is already applied; nothing to preflight")
	}
	adminEmail := opts.adminEmail()
	plan := DefaultTenantPlan{Name: opts.tenantName(), PlannedStatus: authz.TenantPendingAdmin, AdminEmailConfigured: adminEmail != ""}
	if adminEmail != "" {
		uid, err := lookupAdminCandidate(ctx, pool, adminEmail)
		if err != nil {
			return res, err
		}
		res.AdminUserID = uid
		plan.PlannedStatus = authz.TenantActive
	}
	res.DefaultTenant = plan
	_, conf, err := Inventory(ctx, pool, opts)
	if err != nil {
		return res, err
	}
	res.ConflictSummary = conf.Summary
	if conf.Summary.Total > 0 && !opts.AllowConflicts {
		return res, fmt.Errorf("%d migration conflict(s) are pending confirmation (%v); review conflicts.json and re-run with --allow-conflicts (all conflicts stay pending_confirmation)", conf.Summary.Total, conf.Summary.ByType)
	}
	if conf.Summary.Total > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d conflict(s) remain pending_confirmation and keep legacy behavior", conf.Summary.Total))
	}
	if adminEmail == "" {
		res.Warnings = append(res.Warnings, "no --admin-email/DEFAULT_TENANT_ADMIN_EMAIL supplied: default tenant will be pending_admin; assign an admin in dual mode before switching to tenant mode")
	}
	res.OK = true
	return res, nil
}

func lookupAdminCandidate(ctx context.Context, pool *pgxpool.Pool, email string) (string, error) {
	var uid string
	err := pool.QueryRow(ctx, `
		SELECT u.id::text FROM "user" u
		WHERE lower(u.email) = lower($1) AND u.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM member m WHERE m.user_id = u.id AND m.role <> 'guest')
		  AND NOT EXISTS (SELECT 1 FROM member m WHERE m.user_id = u.id AND m.role = 'guest')
	`, strings.TrimSpace(email)).Scan(&uid)
	if err == nil {
		return uid, nil
	}
	// Provide candidate owner hints without leaking emails.
	rows, qerr := pool.Query(ctx, `
		SELECT m.user_id::text, count(DISTINCT m.workspace_id)
		FROM member m JOIN "user" u ON u.id=m.user_id
		WHERE m.role='owner' AND u.deleted_at IS NULL
		GROUP BY m.user_id ORDER BY count(DISTINCT m.workspace_id) DESC LIMIT 10
	`)
	cands := []string{}
	if qerr == nil {
		for rows.Next() {
			var id string
			var n int
			if rows.Scan(&id, &n) == nil {
				cands = append(cands, fmt.Sprintf("%s (%d workspaces)", id, n))
			}
		}
		rows.Close()
	}
	return "", fmt.Errorf("admin email %q does not match an existing active non-guest user; candidate owners: %s", email, strings.Join(cands, ", "))
}

// ---------------------------------------------------------------------------
// Apply
// ---------------------------------------------------------------------------

// ApplyResult summarizes an apply run.
type ApplyResult struct {
	DefaultTenantID     string         `json:"default_tenant_id"`
	DefaultTenantStatus string         `json:"default_tenant_status"`
	AdminUserID         string         `json:"admin_user_id,omitempty"`
	MigrationRunID      string         `json:"migration_run_id"`
	Counts              map[string]int `json:"counts"`
	DryRun              bool           `json:"dry_run"`
}

// Apply backfills tenant ownership and execution scope. It refuses to run after
// 993_tenant_constraints has been applied and never applies 993 itself.
func Apply(ctx context.Context, pool *pgxpool.Pool, opts Options) (ApplyResult, error) {
	res := ApplyResult{Counts: map[string]int{}, DryRun: opts.DryRun}
	if !MigrationEnabled() {
		return res, fmt.Errorf("MULTICA_TENANT_MIGRATION_ENABLED must be true to run apply")
	}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return res, err
	}
	if !st.PreBackfillOK {
		return res, fmt.Errorf("pre-backfill migrations 987-992 are not all applied; run `migrate up --to 992` first")
	}
	if st.HasConstraint {
		return res, fmt.Errorf("constraint migration %s is already applied; apply must run before `migrate up --to 993`", ConstraintMigrationVersion)
	}
	adminEmail := opts.adminEmail()
	adminUserID := ""
	if adminEmail != "" {
		adminUserID, err = lookupAdminCandidate(ctx, pool, adminEmail)
		if err != nil {
			return res, err
		}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)

	// Ensure state row exists and fetch its run id for idempotent re-runs.
	var runID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO tenant_migration_state (key, phase, started_at, marker)
		VALUES ($1, 'applying', now(), $2)
		ON CONFLICT (key) DO UPDATE SET phase = CASE WHEN tenant_migration_state.phase='applied' THEN 'applied' ELSE 'applying' END,
			started_at = COALESCE(tenant_migration_state.started_at, now()), marker=$2, updated_at=now()
		RETURNING migration_run_id::text
	`, StateKey, MigrationMarker).Scan(&runID); err != nil {
		return res, err
	}
	res.MigrationRunID = runID

	// 1. Default tenant.
	var tenantID, tenantStatus string
	err = tx.QueryRow(ctx, `SELECT id::text, status FROM tenant WHERE source='migration' ORDER BY created_at LIMIT 1`).Scan(&tenantID, &tenantStatus)
	if err != nil {
		if !isNoRows(err) {
			return res, err
		}
		status := authz.TenantPendingAdmin
		if adminUserID != "" {
			status = authz.TenantActive
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO tenant (name, status, source, activated_at, submitted_at)
			VALUES ($1, $2, 'migration', CASE WHEN $2='active' THEN now() ELSE NULL END, now())
			RETURNING id::text, status
		`, opts.tenantName(), status).Scan(&tenantID, &tenantStatus)
		if err != nil {
			return res, err
		}
	}
	res.DefaultTenantID = tenantID
	res.DefaultTenantStatus = tenantStatus

	// 2. Admin membership when configured.
	if adminUserID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
			VALUES ($1, $2, 'admin', 'active', now())
			ON CONFLICT (tenant_id, user_id) DO UPDATE SET role='admin', status='active', left_at=NULL, updated_at=now()
		`, tenantID, adminUserID); err != nil {
			return res, err
		}
		if tenantStatus != authz.TenantActive {
			if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', activated_at=COALESCE(activated_at, now()), updated_at=now() WHERE id=$1`, tenantID); err != nil {
				return res, err
			}
			res.DefaultTenantStatus = authz.TenantActive
		}
		res.AdminUserID = adminUserID
	}

	if opts.DryRun {
		if err := tx.Rollback(ctx); err != nil {
			return res, err
		}
		return res, nil
	}

	// 3. Workspaces -> default tenant.
	tag, err := tx.Exec(ctx, `
		UPDATE workspace SET tenant_id=$1, migration_run_id=$2
		WHERE tenant_id IS NULL OR (migration_run_id IS NULL AND tenant_id=$1)
	`, tenantID, runID)
	if err != nil {
		return res, err
	}
	res.Counts["workspaces"] = int(tag.RowsAffected())

	// 4. Members -> tenant_membership (non-guests active members, guests restricted).
	for {
		tag, err := tx.Exec(ctx, `
			WITH batch AS (
				SELECT m.user_id,
				       CASE WHEN bool_or(m.role <> 'guest') THEN 'member' ELSE 'guest' END AS role,
				       CASE WHEN bool_or(m.role <> 'guest') THEN 'active' ELSE 'restricted' END AS status
				FROM member m JOIN workspace w ON w.id=m.workspace_id
				WHERE w.tenant_id=$1
				  AND NOT EXISTS (SELECT 1 FROM tenant_membership tm WHERE tm.tenant_id=$1 AND tm.user_id=m.user_id)
				GROUP BY m.user_id
				ORDER BY m.user_id
				LIMIT $2
			)
			INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
			SELECT $1, b.user_id, b.role, b.status, now() FROM batch b
			ON CONFLICT (tenant_id, user_id) DO NOTHING
		`, tenantID, opts.batchSize())
		if err != nil {
			return res, err
		}
		res.Counts["tenant_memberships"] += int(tag.RowsAffected())
		if tag.RowsAffected() == 0 {
			break
		}
	}

	// 5. Agents -> workspace scope, legacy invocation preserved.
	tag, err = tx.Exec(ctx, `
		UPDATE agent a SET
			tenant_id = w.tenant_id,
			scope_type = 'workspace',
			scope_id = a.workspace_id,
			lifecycle_status = COALESCE(NULLIF(a.lifecycle_status,''), 'active'),
			manager_user_id = a.owner_id,
			created_by = a.owner_id,
			legacy_invocation = true,
			migration_run_id = $2
		FROM workspace w
		WHERE a.workspace_id = w.id AND w.tenant_id = $1
		  AND (a.tenant_id IS NULL OR a.scope_type IS NULL OR a.scope_id IS NULL OR a.migration_run_id IS NULL)
	`, tenantID, runID)
	if err != nil {
		return res, err
	}
	res.Counts["agents"] = int(tag.RowsAffected())

	// 6. Projects -> legacy_access=true keeps original effective access.
	tag, err = tx.Exec(ctx, `
		UPDATE project p SET legacy_access = true, migration_run_id = $2
		FROM workspace w
		WHERE p.workspace_id = w.id AND w.tenant_id = $1 AND p.migration_run_id IS NULL
	`, tenantID, runID)
	if err != nil {
		return res, err
	}
	res.Counts["projects"] = int(tag.RowsAffected())

	// 7. Runtimes.
	tag, err = tx.Exec(ctx, `
		UPDATE agent_runtime r SET tenant_id = w.tenant_id
		FROM workspace w WHERE r.workspace_id = w.id AND w.tenant_id=$1 AND r.tenant_id IS NULL
	`, tenantID)
	if err != nil {
		return res, err
	}
	res.Counts["agent_runtimes"] = int(tag.RowsAffected())

	// 8. Chat sessions.
	type csRow struct {
		id, agentID, workspaceID, projectID string
	}
	for {
		rows, err := tx.Query(ctx, `
			SELECT id::text, agent_id::text, workspace_id::text, COALESCE(project_id::text,'')
			FROM chat_session WHERE tenant_id IS NULL LIMIT $1
		`, opts.batchSize())
		if err != nil {
			return res, err
		}
		var batch []csRow
		for rows.Next() {
			var r csRow
			if err := rows.Scan(&r.id, &r.agentID, &r.workspaceID, &r.projectID); err != nil {
				rows.Close()
				return res, err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		for _, r := range batch {
			scope := authz.ExecutionScopeWorkspace
			projectID := ""
			if r.projectID != "" {
				scope = authz.ExecutionScopeProject
				projectID = r.projectID
			}
			ns := authz.ExecutionNamespace(authz.ExecutionSnapshot{
				TenantID: tenantID, WorkspaceID: r.workspaceID, ProjectID: projectID,
				AgentID: r.agentID, ScopeType: authz.ScopeWorkspace, ScopeID: r.workspaceID,
			})
			if _, err := tx.Exec(ctx, `UPDATE chat_session SET tenant_id=$2, execution_scope=$3, execution_namespace=$4 WHERE id=$1`, r.id, tenantID, scope, ns); err != nil {
				return res, err
			}
		}
		res.Counts["chat_sessions"] += len(batch)
	}

	// 9. Agent task queue.
	type tqRow struct{ id, agentID, workspaceID, projectID string }
	for {
		rows, err := tx.Query(ctx, `
			SELECT q.id::text, q.agent_id::text, a.workspace_id::text, COALESCE(q.project_id::text, i.project_id::text, '')
			FROM agent_task_queue q
			JOIN agent a ON a.id = q.agent_id
			LEFT JOIN issue i ON i.id = q.issue_id
			WHERE q.tenant_id IS NULL LIMIT $1
		`, opts.batchSize())
		if err != nil {
			return res, err
		}
		var batch []tqRow
		for rows.Next() {
			var r tqRow
			if err := rows.Scan(&r.id, &r.agentID, &r.workspaceID, &r.projectID); err != nil {
				rows.Close()
				return res, err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		for _, r := range batch {
			scope := authz.ExecutionScopeWorkspace
			projectID := ""
			if r.projectID != "" {
				scope = authz.ExecutionScopeProject
				projectID = r.projectID
			}
			ns := authz.ExecutionNamespace(authz.ExecutionSnapshot{
				TenantID: tenantID, WorkspaceID: r.workspaceID, ProjectID: projectID,
				AgentID: r.agentID, ScopeType: authz.ScopeWorkspace, ScopeID: r.workspaceID,
			})
			if _, err := tx.Exec(ctx, `UPDATE agent_task_queue SET tenant_id=$2, execution_scope=$3, execution_namespace=$4 WHERE id=$1`, r.id, tenantID, scope, ns); err != nil {
				return res, err
			}
		}
		res.Counts["agent_tasks"] += len(batch)
	}

	// 10. Attachments.
	type attRow struct{ id, workspaceID, projectID, taskID, sessionID string }
	for {
		rows, err := tx.Query(ctx, `
			SELECT id::text, workspace_id::text, COALESCE(project_id::text,''), COALESCE(task_id::text,''), COALESCE(chat_session_id::text,'')
			FROM attachment WHERE tenant_id IS NULL LIMIT $1
		`, opts.batchSize())
		if err != nil {
			return res, err
		}
		var batch []attRow
		for rows.Next() {
			var r attRow
			if err := rows.Scan(&r.id, &r.workspaceID, &r.projectID, &r.taskID, &r.sessionID); err != nil {
				rows.Close()
				return res, err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		for _, r := range batch {
			scope := authz.ExecutionScopeWorkspace
			projectID := ""
			projectID = r.projectID
			if projectID != "" {
				scope = authz.ExecutionScopeProject
			}
			ns := authz.ExecutionNamespace(authz.ExecutionSnapshot{
				TenantID: tenantID, WorkspaceID: r.workspaceID, ProjectID: projectID,
				AgentID: "none", ScopeType: authz.ScopeWorkspace, ScopeID: r.workspaceID,
			})
			if _, err := tx.Exec(ctx, `UPDATE attachment SET tenant_id=$2, execution_scope=$3, execution_namespace=$4 WHERE id=$1`, r.id, tenantID, scope, ns); err != nil {
				return res, err
			}
		}
		res.Counts["attachments"] += len(batch)
	}

	// 11. Mark state applied.
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_migration_state SET phase='applied', applied_at=now(), batch_cursor=NULL, updated_at=now() WHERE key=$1
	`, StateKey); err != nil {
		return res, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_event (tenant_id, category, action, actor_type, target_type, target_id, result, metadata)
		VALUES ($1, 'tenant', 'tenant.migrated', 'system', 'tenant', $1, 'success', $2::jsonb)
	`, tenantID, mustJSON(map[string]any{
		"migration_run_id": runID, "counts": res.Counts, "marker": MigrationMarker,
	})); err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	return res, nil
}

func isNoRows(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no rows")
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---------------------------------------------------------------------------
// Verify / readiness
// ---------------------------------------------------------------------------

// VerifyReport is verify's JSON output.
type VerifyReport struct {
	GeneratedAt string         `json:"generated_at"`
	Readiness   Readiness      `json:"readiness"`
	Counts      map[string]int `json:"counts"`
	Schema      SchemaReport   `json:"schema"`
	Guests      GuestReport    `json:"guests"`
}

type SchemaReport struct {
	ConstraintVersionApplied bool   `json:"constraint_version_applied"`
	ConstraintColumnsNotNull int    `json:"constraint_columns_not_null"`
	MigrationPhase           string `json:"migration_phase"`
}

type GuestReport struct {
	Restricted       int `json:"restricted"`
	Unrestricted     int `json:"unrestricted"`
	PendingConflicts int `json:"pending_conflicts"`
	Resolved         int `json:"resolved"`
}

// ComputeReadiness evaluates every readiness assertion (design §5.2 verify).
func ComputeReadiness(ctx context.Context, pool *pgxpool.Pool) (Readiness, error) {
	r := Readiness{Blockers: []Blocker{}}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return r, err
	}
	if !st.constraintReady() {
		r.Blockers = append(r.Blockers, Blocker{Code: "constraint_migration_pending", Message: "993_tenant_constraints is not applied or its NOT NULL columns are missing; run `migrate up --to 993` after apply"})
	}
	var phase string
	if err := pool.QueryRow(ctx, `SELECT phase FROM tenant_migration_state WHERE key=$1`, StateKey).Scan(&phase); err != nil {
		r.Blockers = append(r.Blockers, Blocker{Code: "migration_not_applied", Message: "tenant_migration_state has no applied record; run apply first"})
	} else if phase != PhaseApplied {
		r.Blockers = append(r.Blockers, Blocker{Code: "migration_not_applied", Message: fmt.Sprintf("tenant_migration_state.phase=%q; expected applied", phase)})
	}
	if st.PreBackfillOK {
		var nullWS, nullAgent, mismatched int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM workspace WHERE tenant_id IS NULL`).Scan(&nullWS)
		if nullWS > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "workspace_tenant_missing", Message: fmt.Sprintf("%d workspace(s) have no tenant_id; re-run apply", nullWS)})
		}
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE tenant_id IS NULL OR scope_type IS NULL OR scope_id IS NULL`).Scan(&nullAgent)
		if nullAgent > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "agent_scope_missing", Message: fmt.Sprintf("%d agent(s) lack tenant/scope; re-run apply", nullAgent)})
		}
		_ = pool.QueryRow(ctx, `
			SELECT count(*) FROM agent a JOIN workspace w ON w.id=a.workspace_id WHERE a.tenant_id IS NOT NULL AND a.tenant_id <> w.tenant_id
		`).Scan(&mismatched)
		if mismatched > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "agent_tenant_mismatch", Message: fmt.Sprintf("%d agent(s) have a tenant_id inconsistent with their workspace", mismatched)})
		}
		var nullProjectWs int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE w.tenant_id IS NULL`).Scan(&nullProjectWs)
		if nullProjectWs > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "project_tenant_missing", Message: fmt.Sprintf("%d project(s) belong to workspaces without a tenant", nullProjectWs)})
		}
		var activeTenants, activeTenantsNoAdmin int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant WHERE status='active'`).Scan(&activeTenants)
		_ = pool.QueryRow(ctx, `
			SELECT count(*) FROM tenant t WHERE t.status='active' AND NOT EXISTS (
				SELECT 1 FROM tenant_membership tm WHERE tm.tenant_id=t.id AND tm.role='admin' AND tm.status='active'
			)
		`).Scan(&activeTenantsNoAdmin)
		if activeTenantsNoAdmin > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "active_tenant_without_admin", Message: fmt.Sprintf("%d active tenant(s) have no active tenant admin", activeTenantsNoAdmin)})
		}
		var tid, status string
		var adminCount int
		err := pool.QueryRow(ctx, `
			SELECT t.id::text, t.status,
			  (SELECT count(*) FROM tenant_membership tm WHERE tm.tenant_id=t.id AND tm.role='admin' AND tm.status='active')::int
			FROM tenant t WHERE t.source='migration' ORDER BY t.created_at LIMIT 1
		`).Scan(&tid, &status, &adminCount)
		if err != nil {
			r.Blockers = append(r.Blockers, Blocker{Code: "default_tenant_missing", Message: "default migration tenant not found; run apply first"})
			r.DefaultTenant = DefaultTenantSummary{}
		} else {
			r.DefaultTenant = DefaultTenantSummary{ID: tid, Status: status, AdminCount: adminCount}
			if adminCount < 1 {
				r.Blockers = append(r.Blockers, Blocker{Code: "default_tenant_has_no_active_admin", Message: "default tenant has no active admin; start in dual mode and assign one via POST /api/platform/tenants/{id}/admins or accept an admin invitation"})
			}
			if status != authz.TenantActive {
				r.Blockers = append(r.Blockers, Blocker{Code: "default_tenant_not_active", Message: fmt.Sprintf("default tenant status is %q; assign an active admin to activate it", status)})
			}
		}
		var guestUnrestricted int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE role='guest' AND status <> 'restricted'`).Scan(&guestUnrestricted)
		if guestUnrestricted > 0 {
			r.Blockers = append(r.Blockers, Blocker{Code: "guest_not_restricted", Message: fmt.Sprintf("%d guest membership(s) are not restricted", guestUnrestricted)})
		}
	}
	r.ReadyForTenantMode = len(r.Blockers) == 0
	return r, nil
}

// Verify runs every assertion and reports counts.
func Verify(ctx context.Context, pool *pgxpool.Pool) (VerifyReport, error) {
	readiness, err := ComputeReadiness(ctx, pool)
	if err != nil {
		return VerifyReport{}, err
	}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return VerifyReport{}, err
	}
	rep := VerifyReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Readiness:   readiness,
		Counts:      map[string]int{},
		Schema: SchemaReport{
			ConstraintVersionApplied: st.HasConstraint,
			ConstraintColumnsNotNull: st.ConstraintCols,
		},
	}
	_ = pool.QueryRow(ctx, `SELECT phase FROM tenant_migration_state WHERE key=$1`, StateKey).Scan(&rep.Schema.MigrationPhase)
	for name, q := range map[string]string{
		"tenants":                      `SELECT count(*) FROM tenant`,
		"workspaces":                   `SELECT count(*) FROM workspace`,
		"workspaces_with_tenant":       `SELECT count(*) FROM workspace WHERE tenant_id IS NOT NULL`,
		"members":                      `SELECT count(*) FROM member`,
		"tenant_memberships":           `SELECT count(*) FROM tenant_membership`,
		"projects":                     `SELECT count(*) FROM project`,
		"projects_legacy_access":       `SELECT count(*) FROM project WHERE legacy_access`,
		"project_members":              `SELECT count(*) FROM project_member`,
		"agents":                       `SELECT count(*) FROM agent`,
		"agents_workspace_scope":       `SELECT count(*) FROM agent WHERE scope_type='workspace' AND scope_id=workspace_id`,
		"agent_tasks":                  `SELECT count(*) FROM agent_task_queue`,
		"agent_tasks_with_namespace":   `SELECT count(*) FROM agent_task_queue WHERE execution_namespace <> ''`,
		"chat_sessions":                `SELECT count(*) FROM chat_session`,
		"chat_sessions_with_namespace": `SELECT count(*) FROM chat_session WHERE execution_namespace <> ''`,
		"attachments":                  `SELECT count(*) FROM attachment`,
		"attachments_with_namespace":   `SELECT count(*) FROM attachment WHERE execution_namespace <> ''`,
		"audit_events":                 `SELECT count(*) FROM audit_event`,
	} {
		var n int
		if qerr := pool.QueryRow(ctx, q).Scan(&n); qerr == nil {
			rep.Counts[name] = n
		}
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE role='guest' AND status='restricted'`).Scan(&rep.Guests.Restricted)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE role='guest' AND status<>'restricted'`).Scan(&rep.Guests.Unrestricted)
	_ = pool.QueryRow(ctx, `
		SELECT count(*) FROM member m JOIN workspace w ON w.id=m.workspace_id
		WHERE m.role='guest' AND NOT EXISTS (
			SELECT 1 FROM tenant_membership tm WHERE tm.user_id=m.user_id AND tm.role<>'guest' AND tm.status='active'
			UNION ALL
			SELECT 1 FROM migration_conflict_resolution r WHERE r.conflict_id = 'guest:' || m.user_id::text || ':' || m.workspace_id::text AND r.decision IN ('keep_guest','promote_member')
		)
	`).Scan(&rep.Guests.PendingConflicts)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM migration_conflict_resolution`).Scan(&rep.Guests.Resolved)
	return rep, nil
}

// ---------------------------------------------------------------------------
// Rollback
// ---------------------------------------------------------------------------

// Rollback clears migration-written columns after verifying 993 is no longer
// applied and no new tenant data has appeared since apply.
func Rollback(ctx context.Context, pool *pgxpool.Pool, opts Options) (map[string]int, error) {
	counts := map[string]int{}
	if !MigrationEnabled() {
		return counts, fmt.Errorf("MULTICA_TENANT_MIGRATION_ENABLED must be true to run rollback")
	}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return counts, err
	}
	if st.HasConstraint || st.ConstraintCols > 0 {
		return counts, fmt.Errorf("constraint migration %s is still active; run `migrate down --to 992` before rollback", ConstraintMigrationVersion)
	}
	var tenantID, phase string
	var appliedAt *time.Time
	err = pool.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM tenant WHERE source='migration' ORDER BY created_at LIMIT 1),''), phase, applied_at FROM tenant_migration_state WHERE key=$1`, StateKey).Scan(&tenantID, &phase, &appliedAt)
	if err != nil {
		return counts, fmt.Errorf("read tenant_migration_state: %w", err)
	}
	if phase != PhaseApplied {
		return counts, fmt.Errorf("migration phase is %q; nothing to roll back", phase)
	}

	// Refuse when new tenant data exists since apply.
	var newTenants, newInvites, newJoinRequests, newWorkspaces, newAgents, newAdminEvents int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant WHERE source <> 'migration'`).Scan(&newTenants)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM tenant_invitation`).Scan(&newInvites)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM workspace_join_request`).Scan(&newJoinRequests)
	if tenantID != "" {
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM workspace WHERE tenant_id=$1 AND migration_run_id IS NULL`, tenantID).Scan(&newWorkspaces)
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM agent a JOIN workspace w ON w.id=a.workspace_id WHERE w.tenant_id=$1 AND a.migration_run_id IS NULL`, tenantID).Scan(&newAgents)
	}
	if appliedAt != nil {
		_ = pool.QueryRow(ctx, `
			SELECT count(*) FROM audit_event
			WHERE occurred_at > $1 AND (
				category IN ('platform_access','platform')
				OR action IN ('tenant.admin.assigned','tenant.admin.revoked','tenant.activated','tenant.member.guest_promoted',
				              'project.access.converted','project.access.batch_converted','tenant.conflict.resolved',
				              'tenant.created','tenant.application.submitted','agent.scope_change.requested','agent.scope_change.approved','agent.transfer.accepted')
			)
		`, *appliedAt).Scan(&newAdminEvents)
	}
	if newTenants+newInvites+newJoinRequests+newWorkspaces+newAgents+newAdminEvents > 0 {
		return counts, fmt.Errorf("new tenant data exists since apply (tenants=%d invitations=%d join_requests=%d workspaces=%d agents=%d admin_events=%d); rollback refused, restore from the pre-migration backup instead",
			newTenants, newInvites, newJoinRequests, newWorkspaces, newAgents, newAdminEvents)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return counts, err
	}
	defer tx.Rollback(ctx)
	steps := []struct {
		name string
		sql  string
		args []any
	}{
		{"workspaces", `UPDATE workspace SET tenant_id=NULL, migration_run_id=NULL WHERE migration_run_id IS NOT NULL OR tenant_id IS NOT NULL`, nil},
		{"agents", `UPDATE agent SET tenant_id=NULL, scope_type=NULL, scope_id=NULL, manager_user_id=NULL, created_by=NULL, legacy_invocation=true, lifecycle_status='active', paused_at=NULL, pause_reason=NULL, migration_run_id=NULL WHERE migration_run_id IS NOT NULL OR tenant_id IS NOT NULL`, nil},
		{"projects", `UPDATE project SET legacy_access=false, migration_run_id=NULL WHERE migration_run_id IS NOT NULL OR legacy_access = true`, nil},
		{"runtimes", `UPDATE agent_runtime SET tenant_id=NULL WHERE tenant_id IS NOT NULL`, nil},
		{"chat_sessions", `UPDATE chat_session SET tenant_id=NULL, execution_scope='workspace', execution_namespace='' WHERE tenant_id IS NOT NULL OR execution_namespace <> ''`, nil},
		{"agent_tasks", `UPDATE agent_task_queue SET tenant_id=NULL, project_id=NULL, execution_scope='workspace', execution_namespace='' WHERE tenant_id IS NOT NULL OR execution_namespace <> ''`, nil},
		{"attachments", `UPDATE attachment SET tenant_id=NULL, project_id=NULL, execution_scope=NULL, execution_namespace='' WHERE tenant_id IS NOT NULL OR execution_namespace <> ''`, nil},
		{"plugin_storage", `UPDATE plugin_storage SET execution_namespace='' WHERE execution_namespace <> ''`, nil},
		{"conflict_resolutions", `DELETE FROM migration_conflict_resolution`, nil},
		{"tenant_memberships", `DELETE FROM tenant_membership WHERE tenant_id=$1`, []any{tenantID}},
		{"default_tenant", `DELETE FROM tenant WHERE id=$1 AND source='migration'`, []any{tenantID}},
	}
	for _, step := range steps {
		if tenantID == "" && (step.name == "tenant_memberships" || step.name == "default_tenant") {
			continue
		}
		tag, err := tx.Exec(ctx, step.sql, step.args...)
		if err != nil {
			return counts, fmt.Errorf("rollback %s: %w", step.name, err)
		}
		counts[step.name] = int(tag.RowsAffected())
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_migration_state SET phase='rolled_back', rolled_back_at=now(), batch_cursor=NULL, updated_at=now() WHERE key=$1
	`, StateKey); err != nil {
		return counts, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_event (category, action, actor_type, target_type, result, metadata)
		VALUES ('tenant', 'tenant.migration.rolled_back', 'system', 'tenant', 'success', $1::jsonb)
	`, mustJSON(map[string]any{"counts": counts})); err != nil {
		return counts, err
	}
	if err := tx.Commit(ctx); err != nil {
		return counts, err
	}
	return counts, nil
}

// ---------------------------------------------------------------------------
// Runtime preflight (server startup)
// ---------------------------------------------------------------------------

// CheckRuntimeReady fails closed unless the database satisfies the selected
// tenant mode. legacy always succeeds.
func CheckRuntimeReady(ctx context.Context, pool *pgxpool.Pool, mode Mode) error {
	switch mode {
	case ModeLegacy, "":
		return nil
	case ModeDual, ModeTenant:
	default:
		return fmt.Errorf("unknown tenant mode %q", mode)
	}
	st, err := inspectSchema(ctx, pool)
	if err != nil {
		return fmt.Errorf("tenant mode preflight failed: inspect schema: %w", err)
	}
	if !st.constraintReady() {
		return fmt.Errorf("tenant mode preflight failed: constraint_migration_pending (%s not applied or NOT NULL columns missing); run: migrate up --to 992 -> tenant-migrate apply -> migrate up --to 993", ConstraintMigrationVersion)
	}
	var phase string
	if err := pool.QueryRow(ctx, `SELECT phase FROM tenant_migration_state WHERE key=$1`, StateKey).Scan(&phase); err != nil || phase != PhaseApplied {
		return fmt.Errorf("tenant mode preflight failed: migration_state_not_applied (phase=%q); run: migrate up --to 992 -> tenant-migrate apply -> migrate up --to 993", phase)
	}
	var nulls int
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM workspace WHERE tenant_id IS NULL)
		     + (SELECT count(*) FROM agent WHERE tenant_id IS NULL OR scope_type IS NULL OR scope_id IS NULL)
	`).Scan(&nulls); err != nil {
		return fmt.Errorf("tenant mode preflight failed: backfill check: %w", err)
	}
	if nulls > 0 {
		return fmt.Errorf("tenant mode preflight failed: backfill_incomplete (%d rows missing tenant/scope); re-run tenant-migrate apply and migrate up --to 993", nulls)
	}
	if mode == ModeDual {
		return nil
	}
	readiness, err := ComputeReadiness(ctx, pool)
	if err != nil {
		return fmt.Errorf("tenant mode preflight failed: verify readiness: %w", err)
	}
	if !readiness.ReadyForTenantMode {
		codes := make([]string, 0, len(readiness.Blockers))
		for _, b := range readiness.Blockers {
			codes = append(codes, b.Code)
		}
		return fmt.Errorf("tenant mode preflight failed: %s; start in dual mode, assign a tenant admin, and run `tenant-migrate verify` until ready_for_tenant_mode=true before switching to tenant mode", strings.Join(codes, ", "))
	}
	return nil
}

// WriteReports writes reports into dir as JSON and Markdown.
func WriteReports(dir string, inv *InventoryReport, conflicts *ConflictsReport, verify *VerifyReport) (map[string]string, error) {
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	paths := map[string]string{}
	write := func(name string, v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
			return err
		}
		paths[name] = p
		return nil
	}
	if inv != nil {
		if err := write("permission-inventory.json", inv); err != nil {
			return paths, err
		}
	}
	if conflicts != nil {
		if err := write("conflicts.json", conflicts); err != nil {
			return paths, err
		}
	}
	if verify != nil {
		if err := write("verify.json", verify); err != nil {
			return paths, err
		}
	}
	// Human-readable summary.
	var sb strings.Builder
	sb.WriteString("# Tenant migration report\n\n")
	if inv != nil {
		fmt.Fprintf(&sb, "- Generated: %s\n- Source DB: %s\n- Workspaces: %d\n- Candidate admins: %d\n",
			inv.GeneratedAt, inv.SourceDB, len(inv.Workspaces), len(inv.DefaultTenantCandidates[0].OwnerCandidates))
	}
	if conflicts != nil {
		fmt.Fprintf(&sb, "- Conflicts: %d (", conflicts.Summary.Total)
		keys := make([]string, 0, len(conflicts.Summary.ByType))
		for k := range conflicts.Summary.ByType {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			if i > 0 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "%s=%d", k, conflicts.Summary.ByType[k])
		}
		sb.WriteString(")\n")
		fmt.Fprintf(&sb, "- Readiness: ready_for_tenant_mode=%v\n", conflicts.Readiness.ReadyForTenantMode)
		for _, b := range conflicts.Readiness.Blockers {
			fmt.Fprintf(&sb, "  - blocker `%s`: %s\n", b.Code, b.Message)
		}
	}
	if verify != nil {
		fmt.Fprintf(&sb, "\n## Verify\n\n- Ready for tenant mode: %v\n", verify.Readiness.ReadyForTenantMode)
		for _, b := range verify.Readiness.Blockers {
			fmt.Fprintf(&sb, "  - blocker `%s`: %s\n", b.Code, b.Message)
		}
		keys := make([]string, 0, len(verify.Counts))
		for k := range verify.Counts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		sb.WriteString("\n| Metric | Count |\n| --- | --- |\n")
		for _, k := range keys {
			fmt.Fprintf(&sb, "| %s | %d |\n", k, verify.Counts[k])
		}
	}
	p := filepath.Join(dir, "tenant-migration-report.md")
	if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
		return paths, err
	}
	paths["tenant-migration-report.md"] = p
	return paths, nil
}
