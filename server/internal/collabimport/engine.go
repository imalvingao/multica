package collabimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

type mappedRow struct {
	Kind     string
	OldID    string
	NewID    string
	Scope    collabv1.Scope
	Batch    string
	Existing bool
}

type templateInfo struct {
	ID      string
	Version int64
	Rev     int64
	States  map[string]bool
}

type engine struct {
	ctx    context.Context
	q      Querier
	in     *Inputs
	idx    *sourceIndex
	auth   *authorizationView
	target targetState
	now    time.Time
	apply  bool
	write  bool

	existing      map[string]mappedRow
	mapped        map[string]mappedRow
	quarantined   []QuarantineItem
	excluded      []ExcludedItem
	unauthorized  []ObjectRef
	orphans       []OrphanItem
	counts        map[string]*KindCount
	createdIDs    map[string][]string
	reqScope      map[string]collabv1.Scope
	orgScope      map[string]collabv1.Scope
	baselineIDMap map[string]map[string]string
	noteIDMap     map[string]string
	templates     map[string]*templateInfo
}

func newEngine(ctx context.Context, q Querier, in *Inputs, target targetState, now time.Time, apply, write bool) *engine {
	idx := buildSourceIndex(in.Sample)
	e := &engine{
		ctx:           ctx,
		q:             q,
		in:            in,
		idx:           idx,
		auth:          newAuthorizationView(in.Manifest),
		target:        target,
		now:           now.UTC(),
		apply:         apply,
		write:         write,
		existing:      map[string]mappedRow{},
		mapped:        map[string]mappedRow{},
		counts:        map[string]*KindCount{},
		createdIDs:    map[string][]string{},
		reqScope:      map[string]collabv1.Scope{},
		orgScope:      map[string]collabv1.Scope{},
		baselineIDMap: map[string]map[string]string{},
		noteIDMap:     map[string]string{},
		templates:     map[string]*templateInfo{},
	}
	for _, kind := range allKinds() {
		e.counts[kind] = &KindCount{
			Kind:            kind,
			SourceTotal:     idx.sourceTotal(kind),
			AuthorizedTotal: e.auth.authorizedCount(idx, kind),
			Excluded:        e.auth.excludedCount(idx, kind),
		}
	}
	return e
}

func (e *engine) loadExisting() error {
	rows, err := e.q.Query(e.ctx, `
		SELECT old_id, new_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), batch
		  FROM collab.import_map
		 WHERE tenant_id = $1::uuid AND source = $2
		 ORDER BY old_id
	`, e.target.tenantID, e.in.Manifest.Source)
	if err != nil {
		return fmt.Errorf("load import_map: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oldKey, newID, kind, wsID, projID, batch string
		if err := rows.Scan(&oldKey, &newID, &kind, &wsID, &projID, &batch); err != nil {
			return fmt.Errorf("scan import_map: %w", err)
		}
		objKind, oldID, ok := splitOldKey(oldKey)
		if !ok {
			continue
		}
		scope := collabv1.Scope{Kind: collabv1.ScopeKind(kind), TenantID: e.target.tenantID, WorkspaceID: wsID, ProjectID: projID}
		e.existing[importOldKey(objKind, oldID)] = mappedRow{
			Kind: objKind, OldID: oldID, NewID: newID, Scope: scope, Batch: batch, Existing: true,
		}
	}
	return rows.Err()
}

func splitOldKey(key string) (kind, oldID string, ok bool) {
	kind, oldID, ok = strings.Cut(key, ":")
	if !ok || kind == "" || oldID == "" {
		return "", "", false
	}
	return kind, oldID, true
}

func (e *engine) entityExists(kind, newID string) (bool, error) {
	table, ok := entityTable(kind)
	if !ok {
		return false, nil
	}
	var exists bool
	err := e.q.QueryRow(e.ctx, fmt.Sprintf(`
		SELECT EXISTS(SELECT 1 FROM collab.%s WHERE tenant_id = $1::uuid AND id = $2::uuid)
	`, table), e.target.tenantID, newID).Scan(&exists)
	return exists, err
}

func entityTable(kind string) (string, bool) {
	switch kind {
	case KindTeam:
		return "org", true
	case KindMember:
		return "org_member", true
	case KindBinding:
		return "binding", true
	case KindRequirement:
		return "requirement", true
	case KindNote:
		return "note", true
	case KindReview:
		return "review", true
	case KindBaseline:
		return "baseline", true
	case KindChange:
		return "change_req", true
	case KindEdge:
		return "relation", true
	case KindFile:
		return "attachment", true
	}
	return "", false
}

// existingEntityOK returns the existing mapping only when the mapped entity
// still exists. A dangling map row is surfaced as an orphan and quarantines
// the item instead of silently creating a duplicate.
func (e *engine) existingEntityOK(kind, oldID string) (mappedRow, bool, bool) {
	row, ok := e.existing[importOldKey(kind, oldID)]
	if !ok {
		return mappedRow{}, false, true
	}
	exists, err := e.entityExists(kind, row.NewID)
	if err != nil || exists {
		return row, true, exists
	}
	return row, true, false
}

func (e *engine) beginItem(kind, oldID, stage string) (skip bool, quarantine bool) {
	key := importOldKey(kind, oldID)
	if e.auth.excluded[key] {
		e.excluded = append(e.excluded, ExcludedItem{Kind: kind, OldID: oldID})
		return true, false
	}
	if !e.auth.isAuthorized(kind, oldID) {
		e.unauthorized = append(e.unauthorized, ObjectRef{Kind: kind, OldID: oldID})
		e.counts[kind].UnauthorizedSkipped++
		return true, false
	}
	return false, false
}

func (e *engine) quarantine(kind, oldID, reason, field, detail, stage string) {
	e.quarantined = append(e.quarantined, QuarantineItem{
		Kind: kind, OldID: oldID, Reason: reason, Field: field, Detail: detail, Stage: stage,
	})
	e.counts[kind].Quarantined++
}

// markExisting records a reused mapping. It counts as success + existing.
func (e *engine) markExisting(row mappedRow, scope collabv1.Scope) {
	row.Scope = scope
	e.mapped[importOldKey(row.Kind, row.OldID)] = row
	e.counts[row.Kind].Success++
	e.counts[row.Kind].Existing++
}

func (e *engine) markPlanned(kind, oldID string, scope collabv1.Scope) mappedRow {
	newID := ObjectID(e.target.tenantID, e.in.Manifest.Source, kind, oldID)
	row := mappedRow{
		Kind: kind, OldID: oldID, NewID: newID, Scope: scope, Batch: e.in.Manifest.Batch,
	}
	e.mapped[importOldKey(kind, oldID)] = row
	e.counts[kind].Success++
	e.counts[kind].Created++
	if e.write {
		e.createdIDs[kind] = append(e.createdIDs[kind], newID)
	}
	return row
}

func (e *engine) mappedID(kind, oldID string) (string, bool) {
	row, ok := e.mapped[importOldKey(kind, oldID)]
	if !ok {
		return "", false
	}
	return row.NewID, true
}

func (e *engine) isQuarantined(kind, oldID string) bool {
	key := importOldKey(kind, oldID)
	for _, q := range e.quarantined {
		if importOldKey(q.Kind, q.OldID) == key {
			return true
		}
	}
	return false
}

// ---- resolution helpers ----

func uniqueCandidates(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func (e *engine) resolveWorkspace(oldID string) (string, string, string) {
	candidates := uniqueCandidates(e.target.workspaceOldToID[oldID])
	res, hasRes := e.auth.resolutions[importOldKey("workspace", oldID)]
	if hasRes && strings.TrimSpace(res.WorkspaceID) != "" {
		chosen := strings.TrimSpace(res.WorkspaceID)
		if e.target.validWorkspaces[chosen] {
			return chosen, "", ""
		}
		return "", QuarantineScopeConflict, "resolution workspace_id is not a verified target workspace"
	}
	switch len(candidates) {
	case 0:
		return "", QuarantineScopeUnmapped, "workspace old_id has no real target mapping"
	case 1:
		if !e.target.validWorkspaces[candidates[0]] {
			return "", QuarantineScopeConflict, "mapped workspace is not verified"
		}
		return candidates[0], "", ""
	default:
		return "", QuarantineScopeAmbiguous, "workspace old_id maps to multiple real workspaces; administrator adjudication required"
	}
}

func (e *engine) resolveProject(oldID string) (collabv1.Scope, string, string) {
	candidates := uniqueCandidates(e.target.projectOldToID[oldID])
	res, hasRes := e.auth.resolutions[importOldKey("project", oldID)]
	chosen := ""
	if hasRes && strings.TrimSpace(res.ProjectID) != "" {
		chosen = strings.TrimSpace(res.ProjectID)
		if !e.target.validProjects[chosen] {
			return collabv1.Scope{}, QuarantineScopeConflict, "resolution project_id is not a verified target project"
		}
	} else {
		switch len(candidates) {
		case 0:
			return collabv1.Scope{}, QuarantineScopeUnmapped, "project old_id has no real target mapping"
		case 1:
			chosen = candidates[0]
		default:
			return collabv1.Scope{}, QuarantineScopeAmbiguous, "project old_id maps to multiple real projects; administrator adjudication required"
		}
	}
	wsID := e.target.projectWorkspaceID[chosen]
	if wsID == "" {
		return collabv1.Scope{}, QuarantineScopeConflict, "mapped project has no workspace containment"
	}
	return collabv1.Scope{
		Kind: collabv1.ScopeKindProject, TenantID: e.target.tenantID, WorkspaceID: wsID, ProjectID: chosen,
	}, "", ""
}

func (e *engine) tenantScope() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: e.target.tenantID}
}

// resolveBindingScope applies the binding scope rule: an explicit scope_ref
// is resolved normally, while an omitted scope_ref inherits the owning
// organization's scope instead of widening the grant to tenant scope.
func (e *engine) resolveBindingScope(ref *SourceScopeRef, teamOldID string) (collabv1.Scope, string, string) {
	if ref == nil {
		scope := e.orgScope[teamOldID]
		if scope.Kind == "" {
			scope = e.tenantScope()
		}
		return scope, "", ""
	}
	return e.resolveScope(ref)
}

func (e *engine) resolveScope(ref *SourceScopeRef) (collabv1.Scope, string, string) {
	if ref == nil {
		return e.tenantScope(), "", ""
	}
	switch strings.TrimSpace(ref.Kind) {
	case "", "tenant":
		if old := strings.TrimSpace(ref.TenantOldID); old != "" && old != e.in.Manifest.Target.DefaultTenantOldID {
			return collabv1.Scope{}, QuarantineScopeConflict, "tenant_old_id is not the authorized default tenant mapping"
		}
		return e.tenantScope(), "", ""
	case "workspace":
		wsID, reason, detail := e.resolveWorkspace(ref.WorkspaceOldID)
		if reason != "" {
			return collabv1.Scope{}, reason, detail
		}
		return collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: e.target.tenantID, WorkspaceID: wsID}, "", ""
	case "project":
		scope, reason, detail := e.resolveProject(ref.ProjectOldID)
		if reason != "" {
			return collabv1.Scope{}, reason, detail
		}
		if wsOld := strings.TrimSpace(ref.WorkspaceOldID); wsOld != "" {
			if mapped := e.target.projectWorkspaceOld[scope.ProjectID]; mapped != "" && mapped != wsOld {
				return collabv1.Scope{}, QuarantineScopeConflict, "project belongs to workspace " + mapped + ", source scope_ref declares " + wsOld
			}
		}
		return scope, "", ""
	default:
		return collabv1.Scope{}, QuarantineScopeConflict, "unsupported scope_ref.kind " + ref.Kind
	}
}

func (e *engine) resolveUser(oldRef string) (string, string, string) {
	oldRef = strings.TrimSpace(oldRef)
	if oldRef == "" {
		return "", QuarantineUserUnmapped, "user reference is required"
	}
	candidates := uniqueCandidates(e.target.userOldToID[oldRef])
	res, hasRes := e.auth.resolutions[importOldKey("user", oldRef)]
	chosen := ""
	if hasRes && strings.TrimSpace(res.UserID) != "" {
		chosen = strings.TrimSpace(res.UserID)
	} else {
		switch len(candidates) {
		case 0:
			return "", QuarantineUserUnmapped, "user old_id has no real user mapping"
		case 1:
			chosen = candidates[0]
		default:
			return "", QuarantineUserAmbiguous, "user old_id maps to multiple real users; administrator adjudication required"
		}
	}
	if !e.target.validUsers[chosen] {
		return "", QuarantineUserNotFound, "mapped real user does not exist"
	}
	if !e.target.memberUsers[chosen] {
		return "", QuarantineUserNotMember, "mapped real user has no active tenant membership"
	}
	return chosen, "", ""
}

func (e *engine) mapRole(legacy string) (string, bool) {
	legacy = strings.TrimSpace(legacy)
	if legacy == "" {
		return "", false
	}
	mapped, ok := e.in.Manifest.RoleMap[legacy]
	if !ok {
		return "", false
	}
	mapped = strings.TrimSpace(mapped)
	if !roleFormatRe.MatchString(mapped) {
		return "", false
	}
	return mapped, true
}

func (e *engine) resolveTemplate(scope collabv1.Scope, typ string) (*templateInfo, error) {
	key := string(scope.Kind) + "|" + scope.ScopeKey() + "|" + typ
	if cached, ok := e.templates[key]; ok {
		return cached, nil
	}
	var id, statesRaw string
	var version, rev int64
	err := e.q.QueryRow(e.ctx, `
		SELECT id::text, version, rev, states_json::text
		  FROM collab.template
		 WHERE tenant_id = $1::uuid AND type = $2 AND state = 'active'
		   AND (
		       scope_kind = 'tenant'
		       OR (scope_kind = 'workspace' AND workspace_id = NULLIF($3, '')::uuid)
		       OR (scope_kind = 'project' AND workspace_id = NULLIF($3, '')::uuid AND project_id = NULLIF($4, '')::uuid)
		   )
		 ORDER BY CASE scope_kind WHEN 'project' THEN 0 WHEN 'workspace' THEN 1 ELSE 2 END, version DESC
		 LIMIT 1
	`, e.target.tenantID, typ, scope.WorkspaceID, scope.ProjectID).Scan(&id, &version, &rev, &statesRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			e.templates[key] = nil
			return nil, nil
		}
		return nil, err
	}
	states := map[string]bool{}
	var defs []struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(statesRaw), &defs); err != nil {
		return nil, fmt.Errorf("decode template states: %w", err)
	}
	for _, d := range defs {
		states[d.Code] = true
	}
	info := &templateInfo{ID: id, Version: version, Rev: rev, States: states}
	e.templates[key] = info
	return info, nil
}

func jsonObjectBytes(raw map[string]any) ([]byte, error) {
	if raw == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(raw)
}

func nullText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func (e *engine) insertImportMap(kind string, oldID, newID string, scope collabv1.Scope) error {
	if !e.write {
		return nil
	}
	mapID := ObjectID(e.target.tenantID, e.in.Manifest.Source, "import_map", importOldKey(kind, oldID))
	_, err := e.q.Exec(e.ctx, `
		INSERT INTO collab.import_map (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, source, old_id, new_id, batch
		) VALUES (
			$1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
			$7::uuid, $8::uuid, $9, $9, $10, $11, $12::uuid, $13
		)
	`, mapID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
		e.target.operatorID, e.target.operatorID, e.now, e.in.Manifest.Source, importOldKey(kind, oldID), newID, e.in.Manifest.Batch)
	if err != nil {
		return fmt.Errorf("insert import_map for %s: %w", importOldKey(kind, oldID), err)
	}
	return nil
}

// run executes the staged import (or dry-run plan) in the mandated order.
func (e *engine) run() error {
	if err := e.loadExisting(); err != nil {
		return err
	}
	if err := e.stageTeams(); err != nil {
		return err
	}
	if err := e.stageMembers(); err != nil {
		return err
	}
	if err := e.stageBindings(); err != nil {
		return err
	}
	if err := e.stageRequirements(); err != nil {
		return err
	}
	if err := e.stageHistory(); err != nil {
		return err
	}
	if err := e.stageEdges(); err != nil {
		return err
	}
	if err := e.stageFiles(); err != nil {
		return err
	}
	return nil
}

func (e *engine) stageTeams() error {
	for _, team := range e.idx.teams {
		kind := KindTeam
		stage := StageOrg
		if skip, _ := e.beginItem(kind, team.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, team.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: team.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, team.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			e.orgScope[team.OldID] = row.Scope
			continue
		}
		scope, reason, detail := e.resolveScope(team.ScopeRef)
		if reason != "" {
			e.quarantine(kind, team.OldID, reason, "scope_ref", detail, stage)
			continue
		}
		name := strings.TrimSpace(team.Name)
		if name == "" || len([]rune(name)) > 200 {
			e.quarantine(kind, team.OldID, QuarantineInvalidObject, "name", "organization name must be non-empty and at most 200 characters", stage)
			continue
		}
		row := e.markPlanned(kind, team.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.org (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at, name, state
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10, 'active')
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, name); err != nil {
				return fmt.Errorf("insert org %s: %w", team.OldID, err)
			}
			if err := e.insertImportMap(kind, team.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
		e.orgScope[team.OldID] = scope
	}
	return nil
}

func (e *engine) parentUnavailable(parentKind, parentOldID string, e2 *engine) (string, string) {
	_ = e2
	if e.isQuarantined(parentKind, parentOldID) {
		return QuarantineParentQuarantined, "parent " + parentKind + ":" + parentOldID + " is quarantined"
	}
	if !e.auth.isAuthorized(parentKind, parentOldID) {
		return QuarantineParentUnmapped, "parent " + parentKind + ":" + parentOldID + " is not authorized or not imported"
	}
	if _, ok := e.mappedID(parentKind, parentOldID); !ok {
		return QuarantineParentUnmapped, "parent " + parentKind + ":" + parentOldID + " has no imported mapping"
	}
	return "", ""
}

func (e *engine) stageMembers() error {
	kind := KindMember
	stage := StagePeopleRoles
	primarySeen := map[string]bool{}
	for _, item := range e.idx.members {
		member := item.Member
		if skip, _ := e.beginItem(kind, member.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, member.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: member.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, member.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		if reason, detail := e.parentUnavailable(KindTeam, item.Team.OldID, nil); reason != "" {
			e.quarantine(kind, member.OldID, reason, "team_ref", detail, stage)
			continue
		}
		orgID, _ := e.mappedID(KindTeam, item.Team.OldID)
		orgScope := e.orgScope[item.Team.OldID]
		if orgScope.Kind == "" {
			orgScope = e.tenantScope()
		}
		role, ok := e.mapRole(member.LegacyRole)
		if !ok {
			e.quarantine(kind, member.OldID, QuarantineRoleUnmapped, "legacy_role", "legacy role "+member.LegacyRole+" has no authorized manual mapping; no permission granted", stage)
			continue
		}
		userID, reason, detail := e.resolveUser(member.UserRef)
		if reason != "" {
			e.quarantine(kind, member.OldID, reason, "user_ref", detail, stage)
			continue
		}
		if member.Rank < 0 {
			e.quarantine(kind, member.OldID, QuarantineInvalidObject, "rank", "rank must be non-negative", stage)
			continue
		}
		if member.Primary {
			key := orgID + "|" + role
			if primarySeen[key] {
				e.quarantine(kind, member.OldID, QuarantineInvalidObject, "primary", "duplicate primary member for the same organization role", stage)
				continue
			}
			primarySeen[key] = true
		}
		row := e.markPlanned(kind, member.OldID, orgScope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.org_member (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at, org_id, user_id, role, rank, is_primary
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11::uuid, $12, $13, $14)
			`, row.NewID, e.target.tenantID, string(orgScope.Kind), orgScope.WorkspaceID, orgScope.ProjectID, orgScope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, orgID, userID, role, member.Rank, member.Primary); err != nil {
				return fmt.Errorf("insert org_member %s: %w", member.OldID, err)
			}
			if err := e.insertImportMap(kind, member.OldID, row.NewID, orgScope); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) stageBindings() error {
	kind := KindBinding
	stage := StageBinding
	for _, item := range e.idx.bindings {
		binding := item.Binding
		if skip, _ := e.beginItem(kind, binding.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, binding.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: binding.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, binding.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		if reason, detail := e.parentUnavailable(KindTeam, item.Team.OldID, nil); reason != "" {
			e.quarantine(kind, binding.OldID, reason, "team_ref", detail, stage)
			continue
		}
		orgID, _ := e.mappedID(KindTeam, item.Team.OldID)
		role, ok := e.mapRole(binding.LegacyRole)
		if !ok {
			e.quarantine(kind, binding.OldID, QuarantineRoleUnmapped, "legacy_role", "legacy role "+binding.LegacyRole+" has no authorized manual mapping; no binding created", stage)
			continue
		}
		scope, reason, detail := e.resolveBindingScope(binding.ScopeRef, item.Team.OldID)
		if reason != "" {
			e.quarantine(kind, binding.OldID, reason, "scope_ref", detail, stage)
			continue
		}
		mode := strings.TrimSpace(binding.Mode)
		if mode == "" {
			mode = "all"
		}
		switch mode {
		case "primary", "all", "any", "sequential":
		default:
			e.quarantine(kind, binding.OldID, QuarantineInvalidObject, "mode", "binding mode must be primary, all, any or sequential", stage)
			continue
		}
		row := e.markPlanned(kind, binding.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.binding (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at, org_id, role, mode, state
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11, $12, 'active')
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, orgID, role, mode); err != nil {
				return fmt.Errorf("insert binding %s: %w", binding.OldID, err)
			}
			if err := e.insertImportMap(kind, binding.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) stageRequirements() error {
	kind := KindRequirement
	stage := StageRequirement
	for _, req := range e.idx.requirements {
		if skip, _ := e.beginItem(kind, req.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, req.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: req.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, req.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			e.reqScope[req.OldID] = row.Scope
			continue
		}
		scope, reason, detail := e.resolveProject(req.ProjectRef)
		if reason != "" {
			e.quarantine(kind, req.OldID, reason, "project_ref", detail, stage)
			continue
		}
		typ := strings.TrimSpace(req.Type)
		if !typeFormatRe.MatchString(typ) {
			e.quarantine(kind, req.OldID, QuarantineInvalidObject, "type", "requirement type must match ^[a-z][a-z0-9_-]{0,63}$", stage)
			continue
		}
		title := strings.TrimSpace(req.Title)
		if title == "" {
			e.quarantine(kind, req.OldID, QuarantineInvalidObject, "title", "title is required", stage)
			continue
		}
		state := strings.TrimSpace(req.State)
		if !typeFormatRe.MatchString(state) {
			e.quarantine(kind, req.OldID, QuarantineStateInvalid, "state", "state must match ^[a-z][a-z0-9_-]{0,63}$", stage)
			continue
		}
		tpl, err := e.resolveTemplate(scope, typ)
		if err != nil {
			return err
		}
		if tpl == nil || len(tpl.States) == 0 {
			e.quarantine(kind, req.OldID, QuarantineTemplateMissing, "type", "no active template for type "+typ+" in the target scope chain", stage)
			continue
		}
		if !tpl.States[state] {
			e.quarantine(kind, req.OldID, QuarantineStateInvalid, "state", "state "+state+" is not in the effective template states", stage)
			continue
		}
		owner := ""
		if strings.TrimSpace(req.OwnerRef) != "" {
			userID, reason, detail := e.resolveUser(req.OwnerRef)
			if reason != "" {
				e.quarantine(kind, req.OldID, reason, "owner_ref", detail, stage)
				continue
			}
			owner = userID
		}
		values, err := jsonObjectBytes(req.Values)
		if err != nil {
			e.quarantine(kind, req.OldID, QuarantineInvalidObject, "values", "values must be a JSON object", stage)
			continue
		}
		row := e.markPlanned(kind, req.OldID, scope)
		if e.write {
			var ownerArg any
			if owner != "" {
				ownerArg = owner
			}
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.requirement (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					type, template_id, template_version, template_rev, title, owner, priority,
					values_json, roles_json, state
				) VALUES (
					$1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9,
					$10, $11::uuid, $12, $13, $14, $15::uuid, $16,
					$17::jsonb, '[]'::jsonb, $18
				)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now,
				typ, tpl.ID, tpl.Version, tpl.Rev, title, ownerArg, nullText(req.Priority),
				string(values), state); err != nil {
				return fmt.Errorf("insert requirement %s: %w", req.OldID, err)
			}
			if err := e.insertImportMap(kind, req.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
		e.reqScope[req.OldID] = scope
	}
	return nil
}

func (e *engine) stageHistory() error {
	stage := StageRequirement
	// Baselines first so requirement current_baseline and changes can resolve.
	for _, item := range e.idx.baselines {
		b := item.Baseline
		kind := KindBaseline
		if skip, _ := e.beginItem(kind, b.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, b.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: b.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, b.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			e.recordBaseline(item.RequirementOldID, b.OldID, row.NewID)
			continue
		}
		if reason, detail := e.parentUnavailable(KindRequirement, item.RequirementOldID, nil); reason != "" {
			e.quarantine(kind, b.OldID, reason, "requirement_ref", detail, stage)
			continue
		}
		reqID, _ := e.mappedID(KindRequirement, item.RequirementOldID)
		scope := e.reqScope[item.RequirementOldID]
		state := strings.TrimSpace(b.State)
		if state != "draft" && state != "confirmed" && state != "superseded" {
			e.quarantine(kind, b.OldID, QuarantineStateInvalid, "state", "baseline state must be draft, confirmed or superseded", stage)
			continue
		}
		target := strings.TrimSpace(b.Target)
		if target == "" {
			e.quarantine(kind, b.OldID, QuarantineInvalidObject, "target", "baseline target is required", stage)
			continue
		}
		var noArg any
		var confirmedBy any
		var confirmedAtArg any
		if state == "draft" {
			noArg = nil
		} else {
			if b.No < 1 {
				e.quarantine(kind, b.OldID, QuarantineInvalidObject, "no", "confirmed baseline requires no >= 1", stage)
				continue
			}
			noArg = b.No
			if strings.TrimSpace(b.ConfirmedByRef) == "" {
				e.quarantine(kind, b.OldID, QuarantineInvalidObject, "confirmed_by_ref", "confirmed baseline requires confirmed_by_ref", stage)
				continue
			}
			confirmedByID, reason, detail := e.resolveUser(b.ConfirmedByRef)
			if reason != "" {
				e.quarantine(kind, b.OldID, reason, "confirmed_by_ref", detail, stage)
				continue
			}
			confirmedBy = confirmedByID
			confirmedTime, ok := parseTimeOrZero(b.ConfirmedAt)
			if !ok {
				e.quarantine(kind, b.OldID, QuarantineInvalidObject, "confirmed_at", "confirmed_at must be RFC3339", stage)
				continue
			}
			if confirmedTime.IsZero() {
				confirmedTime = e.now
			}
			confirmedAtArg = confirmedTime
		}
		snapshot, _ := jsonObjectBytes(b.Snapshot)
		proof, _ := jsonObjectBytes(b.Proof)
		row := e.markPlanned(kind, b.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.baseline (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					requirement_id, no, state, title, snapshot, target, proof,
					acceptance_refs_json, confirmed_by, confirmed_at
				) VALUES (
					$1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9,
					$10::uuid, $11, $12, $13, $14::jsonb, $15, $16::jsonb,
					'[]'::jsonb, $17::uuid, $18
				)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now,
				reqID, noArg, state, b.Title, string(snapshot), target, string(proof),
				confirmedBy, confirmedAtArg); err != nil {
				return fmt.Errorf("insert baseline %s: %w", b.OldID, err)
			}
			if err := e.insertImportMap(kind, b.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
		e.recordBaseline(item.RequirementOldID, b.OldID, row.NewID)
	}
	// Point each imported requirement at its highest confirmed baseline.
	for reqOld, baselines := range e.baselineIDMap {
		reqID, ok := e.mappedID(KindRequirement, reqOld)
		if !ok {
			continue
		}
		var chosenNo int64
		chosenID := ""
		for _, item := range e.idx.baselines {
			if item.RequirementOldID != reqOld {
				continue
			}
			if item.Baseline.State != "confirmed" && item.Baseline.State != "superseded" {
				continue
			}
			if id := baselines[item.Baseline.OldID]; id != "" && (chosenID == "" || item.Baseline.No > chosenNo) {
				chosenNo = item.Baseline.No
				chosenID = id
			}
		}
		if chosenID != "" && e.write {
			if _, err := e.q.Exec(e.ctx, `
				UPDATE collab.requirement SET current_baseline = $2::uuid
				WHERE tenant_id = $1::uuid AND id = $3::uuid AND current_baseline IS NULL
			`, e.target.tenantID, chosenID, reqID); err != nil {
				return fmt.Errorf("set requirement current_baseline %s: %w", reqOld, err)
			}
		}
	}

	// Notes.
	for _, item := range e.idx.notes {
		note := item.Note
		kind := KindNote
		if skip, _ := e.beginItem(kind, note.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, note.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: note.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, note.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			e.noteIDMap[note.OldID] = row.NewID
			continue
		}
		if reason, detail := e.parentUnavailable(KindRequirement, item.RequirementOldID, nil); reason != "" {
			e.quarantine(kind, note.OldID, reason, "requirement_ref", detail, stage)
			continue
		}
		reqID, _ := e.mappedID(KindRequirement, item.RequirementOldID)
		scope := e.reqScope[item.RequirementOldID]
		noteKind := strings.TrimSpace(note.Kind)
		if noteKind == "" {
			noteKind = "comment"
		}
		if noteKind != "comment" && noteKind != "clarification" && noteKind != "transition" {
			e.quarantine(kind, note.OldID, QuarantineInvalidObject, "kind", "note kind must be comment, clarification or transition", stage)
			continue
		}
		body := strings.TrimSpace(note.Body)
		if body == "" || len([]rune(body)) > 40000 {
			e.quarantine(kind, note.OldID, QuarantineInvalidObject, "body", "note body must be non-empty and at most 40000 characters", stage)
			continue
		}
		author := e.target.operatorID
		if strings.TrimSpace(note.AuthorRef) != "" {
			userID, reason, detail := e.resolveUser(note.AuthorRef)
			if reason != "" {
				e.quarantine(kind, note.OldID, reason, "author_ref", detail, stage)
				continue
			}
			author = userID
		}
		createdAt := e.now
		if t, ok := parseTimeOrZero(note.CreatedAt); !ok {
			e.quarantine(kind, note.OldID, QuarantineInvalidObject, "created_at", "created_at must be RFC3339", stage)
			continue
		} else if !t.IsZero() {
			createdAt = t
		}
		row := e.markPlanned(kind, note.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.note (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					requirement_id, kind, body, file_refs_json
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11, $12, '[]'::jsonb)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				author, author, createdAt, reqID, noteKind, body); err != nil {
				return fmt.Errorf("insert note %s: %w", note.OldID, err)
			}
			if err := e.insertImportMap(kind, note.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
		e.noteIDMap[note.OldID] = row.NewID
	}

	// Reviews.
	for _, item := range e.idx.reviews {
		review := item.Review
		kind := KindReview
		if skip, _ := e.beginItem(kind, review.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, review.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: review.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, review.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		if reason, detail := e.parentUnavailable(KindRequirement, item.RequirementOldID, nil); reason != "" {
			e.quarantine(kind, review.OldID, reason, "requirement_ref", detail, stage)
			continue
		}
		reqID, _ := e.mappedID(KindRequirement, item.RequirementOldID)
		scope := e.reqScope[item.RequirementOldID]
		result := strings.TrimSpace(review.Result)
		if result != "passed" && result != "returned" && result != "rejected" {
			e.quarantine(kind, review.OldID, QuarantineInvalidObject, "result", "review result must be passed, returned or rejected", stage)
			continue
		}
		opinion := strings.TrimSpace(review.Opinion)
		if opinion == "" || len([]rune(opinion)) > 4000 {
			e.quarantine(kind, review.OldID, QuarantineInvalidObject, "opinion", "review opinion must be non-empty and at most 4000 characters", stage)
			continue
		}
		reviewerID, reason, detail := e.resolveUser(review.ReviewerRef)
		if reason != "" {
			e.quarantine(kind, review.OldID, reason, "reviewer_ref", detail, stage)
			continue
		}
		reviewerType := strings.TrimSpace(review.ReviewerType)
		if reviewerType == "" {
			reviewerType = "user"
		}
		if reviewerType != "user" && reviewerType != "agent" {
			e.quarantine(kind, review.OldID, QuarantineInvalidObject, "reviewer_type", "reviewer_type must be user or agent", stage)
			continue
		}
		createdAt := e.now
		if t, ok := parseTimeOrZero(review.At); !ok {
			e.quarantine(kind, review.OldID, QuarantineInvalidObject, "at", "at must be RFC3339", stage)
			continue
		} else if !t.IsZero() {
			createdAt = t
		}
		row := e.markPlanned(kind, review.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.review (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					requirement_id, result, opinion, reviewer_id, reviewer_type
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11, $12, $13::uuid, $14)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, createdAt, reqID, result, opinion, reviewerID, reviewerType); err != nil {
				return fmt.Errorf("insert review %s: %w", review.OldID, err)
			}
			if err := e.insertImportMap(kind, review.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
	}

	// Changes.
	for _, item := range e.idx.changes {
		change := item.Change
		kind := KindChange
		if skip, _ := e.beginItem(kind, change.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, change.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: change.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, change.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		if reason, detail := e.parentUnavailable(KindRequirement, item.RequirementOldID, nil); reason != "" {
			e.quarantine(kind, change.OldID, reason, "requirement_ref", detail, stage)
			continue
		}
		reqID, _ := e.mappedID(KindRequirement, item.RequirementOldID)
		scope := e.reqScope[item.RequirementOldID]
		fromID, fromOK := e.baselineLookup(item.RequirementOldID, change.FromBaselineRef)
		if !fromOK {
			e.quarantine(kind, change.OldID, QuarantineReferenceMissing, "from_baseline_ref", "from baseline is not imported or mapped", stage)
			continue
		}
		var toArg any
		if strings.TrimSpace(change.ToBaselineRef) != "" {
			toID, toOK := e.baselineLookup(item.RequirementOldID, change.ToBaselineRef)
			if !toOK {
				e.quarantine(kind, change.OldID, QuarantineReferenceMissing, "to_baseline_ref", "to baseline is not imported or mapped", stage)
				continue
			}
			toArg = toID
		}
		kindField := strings.TrimSpace(change.Kind)
		if kindField == "" {
			kindField = "standard"
		}
		switch kindField {
		case "standard", "temporary_insertion", "production_hotfix":
		default:
			e.quarantine(kind, change.OldID, QuarantineInvalidObject, "kind", "change kind is invalid", stage)
			continue
		}
		state := strings.TrimSpace(change.State)
		switch state {
		case "draft", "assessing", "pending_confirm", "confirmed", "rejected", "merged":
		default:
			e.quarantine(kind, change.OldID, QuarantineStateInvalid, "state", "change state is invalid", stage)
			continue
		}
		reason := strings.TrimSpace(change.Reason)
		if reason == "" {
			e.quarantine(kind, change.OldID, QuarantineInvalidObject, "reason", "change reason is required", stage)
			continue
		}
		var decidedBy any
		var decidedAt any
		if strings.TrimSpace(change.DecidedByRef) != "" {
			userID, reason, detail := e.resolveUser(change.DecidedByRef)
			if reason != "" {
				e.quarantine(kind, change.OldID, reason, "decided_by_ref", detail, stage)
				continue
			}
			t, ok := parseTimeOrZero(change.DecidedAt)
			if !ok {
				e.quarantine(kind, change.OldID, QuarantineInvalidObject, "decided_at", "decided_at must be RFC3339", stage)
				continue
			}
			if t.IsZero() {
				t = e.now
			}
			decidedBy = userID
			decidedAt = t
		}
		delta, _ := jsonObjectBytes(change.Delta)
		impact, _ := jsonObjectBytes(change.Impact)
		row := e.markPlanned(kind, change.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.change_req (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					requirement_id, from_id, to_id, kind, reason, delta, impact, state, decided_by, decided_at
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11::uuid, $12::uuid, $13, $14, $15::jsonb, $16::jsonb, $17, $18::uuid, $19)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, reqID, fromID, toArg, kindField, reason,
				string(delta), string(impact), state, decidedBy, decidedAt); err != nil {
				return fmt.Errorf("insert change %s: %w", change.OldID, err)
			}
			if err := e.insertImportMap(kind, change.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) recordBaseline(reqOld, baselineOld, newID string) {
	if e.baselineIDMap[reqOld] == nil {
		e.baselineIDMap[reqOld] = map[string]string{}
	}
	e.baselineIDMap[reqOld][baselineOld] = newID
}

func (e *engine) baselineLookup(reqOld, baselineRef string) (string, bool) {
	baselineRef = strings.TrimSpace(baselineRef)
	if baselineRef == "" {
		return "", false
	}
	if m := e.baselineIDMap[reqOld]; m != nil {
		if id := m[baselineRef]; id != "" {
			return id, true
		}
	}
	// A baseline might predate this batch and already be mapped by old id.
	if row, ok := e.existing[importOldKey(KindBaseline, baselineRef)]; ok {
		// Only accept a baseline belonging to the same requirement.
		var rowReq string
		if err := e.q.QueryRow(e.ctx, `
			SELECT requirement_id::text FROM collab.baseline WHERE tenant_id = $1::uuid AND id = $2::uuid
		`, e.target.tenantID, row.NewID).Scan(&rowReq); err == nil {
			if reqID, ok := e.mappedID(KindRequirement, reqOld); ok && rowReq == reqID {
				return row.NewID, true
			}
		}
	}
	return "", false
}

func (e *engine) stageEdges() error {
	kind := KindEdge
	stage := StageEdgesFiles
	for _, edge := range e.idx.edges {
		if skip, _ := e.beginItem(kind, edge.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, edge.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: edge.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, edge.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		srcID, srcOK := e.mappedID(KindRequirement, edge.SrcRef)
		dstID, dstOK := e.mappedID(KindRequirement, edge.DstRef)
		if !srcOK || !dstOK {
			reason := QuarantineParentUnmapped
			if e.isQuarantined(KindRequirement, edge.SrcRef) || e.isQuarantined(KindRequirement, edge.DstRef) {
				reason = QuarantineParentQuarantined
			}
			e.quarantine(kind, edge.OldID, reason, "src_ref/dst_ref", "one of the edge requirements is not imported", stage)
			continue
		}
		srcScope := e.reqScope[edge.SrcRef]
		dstScope := e.reqScope[edge.DstRef]
		var scope collabv1.Scope
		if edge.ScopeRef != nil {
			resolved, reason, detail := e.resolveScope(edge.ScopeRef)
			if reason != "" {
				e.quarantine(kind, edge.OldID, reason, "scope_ref", detail, stage)
				continue
			}
			scope = resolved
		} else {
			scope = srcScope
		}
		if srcScope.TenantID != e.target.tenantID || dstScope.TenantID != e.target.tenantID {
			e.quarantine(kind, edge.OldID, QuarantineScopeMismatch, "", "edge requirements are not in the target tenant", stage)
			continue
		}
		if !collabv1.ScopeCovers(scope, srcScope) || !collabv1.ScopeCovers(scope, dstScope) {
			e.quarantine(kind, edge.OldID, QuarantineScopeMismatch, "scope_ref", "edge scope does not cover both requirement scopes", stage)
			continue
		}
		relKind := strings.TrimSpace(edge.Kind)
		if relKind == "" {
			e.quarantine(kind, edge.OldID, QuarantineInvalidObject, "kind", "edge kind is required", stage)
			continue
		}
		row := e.markPlanned(kind, edge.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.relation (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					src_kind, src_id, dst_kind, dst_id, kind, valid_from
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, 'requirement', $10::uuid, 'requirement', $11::uuid, $12, $13)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, srcID, dstID, relKind, e.now); err != nil {
				return fmt.Errorf("insert relation %s: %w", edge.OldID, err)
			}
			if err := e.insertImportMap(kind, edge.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) stageFiles() error {
	kind := KindFile
	stage := StageEdgesFiles
	for _, file := range e.idx.files {
		if skip, _ := e.beginItem(kind, file.OldID, stage); skip {
			continue
		}
		if row, has, ok := e.existingEntityOK(kind, file.OldID); has {
			if !ok {
				e.orphans = append(e.orphans, OrphanItem{Kind: kind, OldID: file.OldID, NewID: row.NewID, Reason: "import_map target missing"})
				e.quarantine(kind, file.OldID, QuarantineInvalidObject, "", "existing import_map target is missing", stage)
				continue
			}
			e.markExisting(row, row.Scope)
			continue
		}
		if reason, detail := e.parentUnavailable(KindRequirement, file.RequirementRef, nil); reason != "" {
			e.quarantine(kind, file.OldID, reason, "requirement_ref", detail, stage)
			continue
		}
		reqID, _ := e.mappedID(KindRequirement, file.RequirementRef)
		scope := e.reqScope[file.RequirementRef]
		var noteArg any
		if strings.TrimSpace(file.NoteRef) != "" {
			noteID, ok := e.noteIDMap[file.NoteRef]
			if !ok {
				e.quarantine(kind, file.OldID, QuarantineReferenceMissing, "note_ref", "note is not imported or mapped", stage)
				continue
			}
			noteArg = noteID
		}
		if strings.TrimSpace(file.Filename) == "" {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "filename", "filename is required", stage)
			continue
		}
		ext := strings.ToLower(filepath.Ext(file.Filename))
		declaredBase := mediaTypeBase(file.ContentType)
		if ext == ".svg" || ext == ".svgz" || strings.Contains(declaredBase, "svg") {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content_type", "SVG attachments are rejected", stage)
			continue
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(file.ContentBase64))
		if err != nil || len(data) == 0 {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content_base64", "file content must be non-empty base64", stage)
			continue
		}
		if len(data) > 50*1024*1024 {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content_base64", "attachment exceeds 50 MB", stage)
			continue
		}
		if file.SizeBytes != 0 && file.SizeBytes != len(data) {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "size_bytes", "declared size does not match decoded content", stage)
			continue
		}
		sum := sha256.Sum256(data)
		computedSHA := hex.EncodeToString(sum[:])
		if file.SHA256 != "" && strings.ToLower(file.SHA256) != computedSHA {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "sha256", "declared sha256 does not match decoded content", stage)
			continue
		}
		if looksLikeSVGContent(data) {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content", "SVG attachments are rejected", stage)
			continue
		}
		contentType := strings.TrimSpace(file.ContentType)
		if contentType == "" {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content_type", "content_type is required", stage)
			continue
		}
		detected := http.DetectContentType(data)
		if !contentTypeCompatibleWithData(contentType, detected, data) {
			e.quarantine(kind, file.OldID, QuarantineFileRejected, "content_type", "detected content type "+detected+" does not match declared "+contentType, stage)
			continue
		}
		row := e.markPlanned(kind, file.OldID, scope)
		if e.write {
			if _, err := e.q.Exec(e.ctx, `
				INSERT INTO collab.attachment (
					id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
					created_by, updated_by, created_at, updated_at,
					requirement_id, note_id, filename, content_type, size_bytes, sha256, content
				) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6::uuid, 1,
					$7::uuid, $8::uuid, $9, $9, $10::uuid, $11::uuid, $12, $13, $14, $15, $16)
			`, row.NewID, e.target.tenantID, string(scope.Kind), scope.WorkspaceID, scope.ProjectID, scope.ScopeKey(),
				e.target.operatorID, e.target.operatorID, e.now, reqID, noteArg, file.Filename, contentType,
				len(data), computedSHA, data); err != nil {
				return fmt.Errorf("insert attachment %s: %w", file.OldID, err)
			}
			if err := e.insertImportMap(kind, file.OldID, row.NewID, scope); err != nil {
				return err
			}
		}
	}
	return nil
}

func mediaTypeBase(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if mediaType, _, err := mime.ParseMediaType(raw); err == nil {
		return strings.ToLower(strings.TrimSpace(mediaType))
	}
	if i := strings.IndexByte(raw, ';'); i >= 0 {
		raw = raw[:i]
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func isXMLMediaType(mediaType string) bool {
	return mediaType == "text/xml" || mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml")
}

var errSVGFound = errors.New("svg markup found")

// looksLikeSVGContent rejects SVG documents by inspecting the full actual
// content regardless of declared content type, filename extension, or Unicode
// encoding. It checks the raw UTF-8 bytes plus streaming UTF-16/UTF-32 decoded
// candidates so long declarations, comments, or whitespace cannot push the
// root element outside a fixed inspection window.
func looksLikeSVGContent(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if svgStreamLooksLikeSVG(bytes.NewReader(data)) {
		return true
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		if svgStreamLooksLikeSVG(bytes.NewReader(data[3:])) {
			return true
		}
	}
	for _, enc := range []struct {
		width     int
		bigEndian bool
	}{
		{width: 2, bigEndian: false},
		{width: 2, bigEndian: true},
		{width: 4, bigEndian: false},
		{width: 4, bigEndian: true},
	} {
		if svgStreamLooksLikeSVG(newUnicodeDecodeReader(data, enc.width, enc.bigEndian)) {
			return true
		}
	}
	return false
}

func svgStreamLooksLikeSVG(r io.Reader) bool {
	scanner := &svgMarkupScanner{}
	tee := io.TeeReader(r, scanner)
	if xmlRootIsSVG(tee) {
		return true
	}
	if scanner.found {
		return true
	}
	_, err := io.Copy(io.Discard, tee)
	if scanner.found || errors.Is(err, errSVGFound) {
		return true
	}
	return scanner.Finish()
}

const svgDoctypeNeedle = "<!doctype svg"

type svgMarkupScanner struct {
	tail  []byte
	found bool
}

func (s *svgMarkupScanner) Write(p []byte) (int, error) {
	if s.found {
		return len(p), errSVGFound
	}
	if len(p) == 0 {
		return 0, nil
	}
	lower := bytes.ToLower(p)
	combined := make([]byte, 0, len(s.tail)+len(lower))
	combined = append(combined, s.tail...)
	combined = append(combined, lower...)
	if svgMarkupContains(combined, false) {
		s.found = true
		return len(p), errSVGFound
	}
	keep := len(svgDoctypeNeedle) - 1
	if len(combined) > keep {
		combined = combined[len(combined)-keep:]
	}
	s.tail = append(s.tail[:0], combined...)
	return len(p), nil
}

func (s *svgMarkupScanner) Finish() bool {
	if !s.found {
		s.found = svgMarkupContains(s.tail, true)
	}
	return s.found
}

func svgMarkupContains(lower []byte, allowTrailing bool) bool {
	if bytes.Contains(lower, []byte(svgDoctypeNeedle)) {
		return true
	}
	needle := []byte("<svg")
	for offset := 0; offset < len(lower); {
		idx := bytes.Index(lower[offset:], needle)
		if idx < 0 {
			return false
		}
		next := offset + idx + len(needle)
		if next >= len(lower) {
			return allowTrailing
		}
		switch lower[next] {
		case ' ', '\t', '\r', '\n', '>', '/', ':':
			return true
		}
		offset = next
	}
	return false
}

type unicodeDecodeReader struct {
	data      []byte
	pos       int
	width     int
	bigEndian bool
	first     bool
	buf       []byte
	pending   []byte
}

func newUnicodeDecodeReader(data []byte, width int, bigEndian bool) *unicodeDecodeReader {
	return &unicodeDecodeReader{data: data, width: width, bigEndian: bigEndian, first: true}
}

func (r *unicodeDecodeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		if r.buf == nil {
			r.buf = make([]byte, 0, 4096)
		}
		r.buf = r.buf[:0]
		for r.pos+r.width <= len(r.data) && len(r.buf) < 4096 {
			r.decodeNext()
		}
		r.pending = r.buf
		if len(r.pending) == 0 {
			return 0, io.EOF
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *unicodeDecodeReader) decodeNext() {
	offset := r.pos
	r.pos += r.width
	var cp rune
	if r.width == 2 {
		var unit uint16
		if r.bigEndian {
			unit = uint16(r.data[offset])<<8 | uint16(r.data[offset+1])
		} else {
			unit = uint16(r.data[offset]) | uint16(r.data[offset+1])<<8
		}
		switch {
		case unit >= 0xD800 && unit <= 0xDBFF:
			if r.pos+2 <= len(r.data) {
				var next uint16
				if r.bigEndian {
					next = uint16(r.data[r.pos])<<8 | uint16(r.data[r.pos+1])
				} else {
					next = uint16(r.data[r.pos]) | uint16(r.data[r.pos+1])<<8
				}
				if next >= 0xDC00 && next <= 0xDFFF {
					r.pos += 2
					cp = utf16.DecodeRune(rune(unit), rune(next))
					break
				}
			}
			cp = utf8.RuneError
		case unit >= 0xDC00 && unit <= 0xDFFF:
			cp = utf8.RuneError
		default:
			cp = rune(unit)
		}
	} else {
		var raw uint32
		if r.bigEndian {
			raw = uint32(r.data[offset])<<24 | uint32(r.data[offset+1])<<16 | uint32(r.data[offset+2])<<8 | uint32(r.data[offset+3])
		} else {
			raw = uint32(r.data[offset]) | uint32(r.data[offset+1])<<8 | uint32(r.data[offset+2])<<16 | uint32(r.data[offset+3])<<24
		}
		if r.first {
			r.first = false
			if raw == 0xFEFF {
				return
			}
		}
		if raw > utf8.MaxRune || (raw >= 0xD800 && raw <= 0xDFFF) {
			return
		}
		r.buf = utf8.AppendRune(r.buf, rune(raw))
		return
	}
	if r.first {
		r.first = false
		if cp == 0xFEFF {
			return
		}
	}
	r.buf = utf8.AppendRune(r.buf, cp)
}

func xmlRootIsSVG(r io.Reader) bool {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			space := strings.ToLower(t.Name.Space)
			return local == "svg" || strings.Contains(space, "w3.org/2000/svg")
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return false
			}
		}
	}
}

func contentTypeCompatible(declared, detected string) bool {
	declaredBase := mediaTypeBase(declared)
	detectedBase := mediaTypeBase(detected)
	if declaredBase == "" || detectedBase == "" {
		return false
	}
	if strings.Contains(declaredBase, "svg") || strings.Contains(detectedBase, "svg") {
		return false
	}
	if isXMLMediaType(detectedBase) {
		return declaredBase == detectedBase ||
			(declaredBase == "application/xml" && detectedBase == "text/xml") ||
			(declaredBase == "text/xml" && detectedBase == "application/xml")
	}
	if declaredBase == detectedBase {
		return true
	}
	if strings.HasPrefix(declaredBase, "text/") && strings.HasPrefix(detectedBase, "text/") {
		return true
	}
	if declaredBase == "application/json" && strings.HasPrefix(detectedBase, "text/") {
		return true
	}
	if declaredBase == "application/octet-stream" {
		return true
	}
	return false
}

// contentTypeCompatibleWithData applies the declared-type compatibility rules
// and recognizes well-formed Unicode text when Go's content sniffer reports a
// generic octet-stream for UTF-16/UTF-32 data. Binary and SVG mismatches remain
// rejected.
func contentTypeCompatibleWithData(declared, detected string, data []byte) bool {
	if contentTypeCompatible(declared, detected) {
		return true
	}
	declaredBase := mediaTypeBase(declared)
	detectedBase := mediaTypeBase(detected)
	if detectedBase != "application/octet-stream" || strings.Contains(declaredBase, "svg") {
		return false
	}
	if !strings.HasPrefix(declaredBase, "text/") || isXMLMediaType(declaredBase) {
		return false
	}
	return isUnicodeTextContent(data)
}

// isUnicodeTextContent recognizes UTF-16LE/BE and UTF-32LE/BE text without
// relying on a truncating content sniffer. BOM-marked data must decode strictly
// in the declared byte order; BOM-less UTF-32 requires valid scalar values with
// printable text, and BOM-less UTF-16 additionally requires zero-byte evidence
// in the high-byte positions so arbitrary binaries are not mistaken for text.
func isUnicodeTextContent(data []byte) bool {
	if len(data) < 2 {
		return false
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE, 0x00, 0x00}):
		return isStrictUnicodeText(data[4:], 4, false)
	case bytes.HasPrefix(data, []byte{0x00, 0x00, 0xFE, 0xFF}):
		return isStrictUnicodeText(data[4:], 4, true)
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		return isStrictUnicodeText(data[2:], 2, false)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		return isStrictUnicodeText(data[2:], 2, true)
	}
	if len(data)%4 == 0 {
		if isStrictUnicodeText(data, 4, false) || isStrictUnicodeText(data, 4, true) {
			return true
		}
	}
	if len(data)%2 == 0 {
		if utf16NoBOMEvidence(data, false) && isStrictUnicodeText(data, 2, false) {
			return true
		}
		if utf16NoBOMEvidence(data, true) && isStrictUnicodeText(data, 2, true) {
			return true
		}
	}
	return false
}

func utf16NoBOMEvidence(data []byte, bigEndian bool) bool {
	if len(data) < 2 || len(data)%2 != 0 {
		return false
	}
	expectedZero := 0
	unexpectedZero := 0
	for i, b := range data {
		if b != 0 {
			continue
		}
		highByte := i%2 == 1
		if bigEndian {
			highByte = i%2 == 0
		}
		if highByte {
			expectedZero++
		} else {
			unexpectedZero++
		}
	}
	units := len(data) / 2
	return expectedZero > 0 && expectedZero*2 >= units && expectedZero > unexpectedZero
}

func isStrictUnicodeText(data []byte, width int, bigEndian bool) bool {
	if len(data) == 0 || len(data)%width != 0 {
		return false
	}
	runes := 0
	for i := 0; i < len(data); {
		var r rune
		if width == 2 {
			unit := uint16(data[i]) | uint16(data[i+1])<<8
			if bigEndian {
				unit = uint16(data[i])<<8 | uint16(data[i+1])
			}
			i += 2
			switch {
			case unit >= 0xD800 && unit <= 0xDBFF:
				if i+2 > len(data) {
					return false
				}
				next := uint16(data[i]) | uint16(data[i+1])<<8
				if bigEndian {
					next = uint16(data[i])<<8 | uint16(data[i+1])
				}
				if next < 0xDC00 || next > 0xDFFF {
					return false
				}
				i += 2
				r = utf16.DecodeRune(rune(unit), rune(next))
			case unit >= 0xDC00 && unit <= 0xDFFF:
				return false
			default:
				r = rune(unit)
			}
		} else {
			cp := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
			if bigEndian {
				cp = uint32(data[i])<<24 | uint32(data[i+1])<<16 | uint32(data[i+2])<<8 | uint32(data[i+3])
			}
			i += 4
			if cp > utf8.MaxRune || (cp >= 0xD800 && cp <= 0xDFFF) {
				return false
			}
			r = rune(cp)
		}
		if !isUnicodeTextRune(r) {
			return false
		}
		runes++
	}
	return runes > 0
}

func isUnicodeTextRune(r rune) bool {
	switch r {
	case '\t', '\n', '\r':
		return true
	case '\uFEFF':
		return false
	}
	if unicode.IsControl(r) {
		return false
	}
	return unicode.IsPrint(r) || unicode.IsSpace(r)
}

func (e *engine) totals() KindCount {
	var total KindCount
	total.Kind = "total"
	for _, kind := range allKinds() {
		c := e.counts[kind]
		total.SourceTotal += c.SourceTotal
		total.AuthorizedTotal += c.AuthorizedTotal
		total.Success += c.Success
		total.Existing += c.Existing
		total.Created += c.Created
		total.Quarantined += c.Quarantined
		total.UnauthorizedSkipped += c.UnauthorizedSkipped
		total.Excluded += c.Excluded
	}
	return total
}

func (e *engine) sortedCounts() []KindCount {
	out := make([]KindCount, 0, len(allKinds()))
	for _, kind := range allKinds() {
		out = append(out, *e.counts[kind])
	}
	return out
}

// deterministicUUID validates id format used in map/import rows.
func mustUUID(id string) uuid.UUID {
	parsed, _ := uuid.Parse(id)
	return parsed
}
