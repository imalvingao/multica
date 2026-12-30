package collabv1

import (
	"net/http"
	"strings"
)

// ScopeSource says where the guard reads the target scope of a route.
type ScopeSource string

const (
	// ScopeFromQuery reads scope_kind/tenant_id/workspace_id/project_id from
	// the query string (list endpoints).
	ScopeFromQuery ScopeSource = "query"
	// ScopeFromBody reads the scope object from the JSON request body (creates
	// and body-scoped reads such as resolve).
	ScopeFromBody ScopeSource = "body"
	// ScopeFromResource loads the target resource through the route loader and
	// authorizes against the resource scope (item and action endpoints).
	ScopeFromResource ScopeSource = "resource"
)

// Endpoint describes one contract v0.1 route binding: the operation it
// performs, exactly one permission key, how it resolves scope, and whether it
// is a write requiring Idempotency-Key / If-Match. Every phase-1 endpoint from
// The contract has a row here; route registration in implementation slices
// uses the same values so the contract test can assert coverage.
type Endpoint struct {
	Method      string      `json:"method"`
	Path        string      `json:"path"`
	Permission  Permission  `json:"permission"`
	ScopeFrom   ScopeSource `json:"scope_from"`
	IDParam     string      `json:"id_param,omitempty"`
	Write       bool        `json:"write"`
	IfMatch     bool        `json:"if_match"`
	HumanOnly   bool        `json:"human_only"`
	Description string      `json:"description,omitempty"`
}

// EffectiveIDParam returns the chi path parameter carrying the resource id.
func (e Endpoint) EffectiveIDParam() string {
	if e.IDParam != "" {
		return e.IDParam
	}
	return "id"
}

func ep(method, path string, perm Permission, scope ScopeSource, desc string) Endpoint {
	write := method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut || method == http.MethodDelete
	// POST /resolve is a read-only lookup despite using POST for its body.
	if path == "/resolve" || method == http.MethodGet {
		write = false
	}
	humanOnly := false
	if spec, ok := LookupPermission(perm); ok {
		humanOnly = spec.HumanOnly
	}
	return Endpoint{
		Method:      method,
		Path:        path,
		Permission:  perm,
		ScopeFrom:   scope,
		Write:       write,
		IfMatch:     write && scope == ScopeFromResource,
		HumanOnly:   humanOnly,
		Description: desc,
	}
}

// EndpointCatalog lists every phase-1 API endpoint with its permission binding.
// Paths are relative to APIPrefix and use chi-style {param} placeholders.
var EndpointCatalog = []Endpoint{
	// 01: templates and requirements.
	ep(http.MethodGet, "/templates", PermTemplateRead, ScopeFromQuery, "List templates (nearest complete version inherited project → workspace → tenant)"),
	ep(http.MethodPost, "/templates", PermTemplateCreate, ScopeFromBody, "Create template version"),
	ep(http.MethodPost, "/templates/default", PermTemplateCreate, ScopeFromBody, "Create or get the default S1-S5 workflow template (idempotent)"),
	ep(http.MethodGet, "/templates/{id}", PermTemplateRead, ScopeFromResource, "Get template"),
	ep(http.MethodPatch, "/templates/{id}", PermTemplateUpdate, ScopeFromResource, "Update template config (fields, states, transitions, stage gates, acceptance, custom fields)"),
	ep(http.MethodDelete, "/templates/{id}", PermTemplateArchive, ScopeFromResource, "Archive an unreferenced template draft"),
	ep(http.MethodPost, "/templates/{id}/archive", PermTemplateArchive, ScopeFromResource, "Archive an active template version (active → archived; stops participating in effective resolution)"),
	ep(http.MethodPost, "/templates/{id}/activate", PermTemplateUpdate, ScopeFromResource, "Activate template draft version (draft → active; active versions are immutable)"),
	ep(http.MethodGet, "/requirements", PermRequirementRead, ScopeFromQuery, "List requirements (view=all|participating|created|pending|stale, per-item authorization)"),
	ep(http.MethodPost, "/requirements", PermRequirementCreate, ScopeFromBody, "Create requirement"),
	ep(http.MethodGet, "/requirements/{id}", PermRequirementRead, ScopeFromResource, "Get requirement"),
	ep(http.MethodPatch, "/requirements/{id}", PermRequirementUpdate, ScopeFromResource, "Edit requirement fields allowed by its state"),
	ep(http.MethodDelete, "/requirements/{id}", PermRequirementArchive, ScopeFromResource, "Archive requirement (no hard delete)"),
	ep(http.MethodPost, "/requirements/{id}/transition", PermRequirementTransition, ScopeFromResource, "Transition requirement state (validates template edges, required fields, comments, assignees, handover lock, baseline gate)"),
	ep(http.MethodGet, "/requirements/{id}/nominations/{role}", PermRequirementRead, ScopeFromResource, "Get requirement role nominations (ordered active users and rev)"),
	ep(http.MethodPut, "/requirements/{id}/nominations/{role}", PermRequirementUpdate, ScopeFromResource, "Replace requirement role nominations (ordered deduped users, [] revokes)"),
	ep(http.MethodGet, "/requirements/{id}/notes", PermNoteRead, ScopeFromResource, "List requirement comments/notes"),
	ep(http.MethodPost, "/requirements/{id}/notes", PermNoteCreate, ScopeFromResource, "Add comment/note (with attachment references)"),
	ep(http.MethodGet, "/notes/{id}", PermNoteRead, ScopeFromResource, "Get comment/note"),
	ep(http.MethodPatch, "/notes/{id}", PermNoteUpdate, ScopeFromResource, "Edit comment/note"),
	ep(http.MethodDelete, "/notes/{id}", PermNoteArchive, ScopeFromResource, "Archive comment/note"),
	ep(http.MethodGet, "/attachments", PermAttachmentRead, ScopeFromQuery, "List attachments (filtered by object permission)"),
	ep(http.MethodPost, "/attachments", PermAttachmentCreate, ScopeFromBody, "Upload attachment (max 50 MB, SVG rejected, content type verified)"),
	ep(http.MethodGet, "/attachments/{id}", PermAttachmentRead, ScopeFromResource, "Get attachment metadata (object permission checked)"),
	ep(http.MethodGet, "/attachments/{id}/download", PermAttachmentRead, ScopeFromResource, "Download attachment (object permission checked)"),

	// 02: reviews, baselines, changes.
	ep(http.MethodGet, "/requirements/{id}/reviews", PermReviewRead, ScopeFromResource, "List requirement reviews"),
	ep(http.MethodPost, "/requirements/{id}/reviews", PermReviewCreate, ScopeFromResource, "Submit review conclusion"),
	ep(http.MethodGet, "/reviews/{id}", PermReviewRead, ScopeFromResource, "Get review"),
	ep(http.MethodGet, "/baselines", PermBaselineRead, ScopeFromQuery, "List baselines"),
	ep(http.MethodPost, "/baselines", PermBaselineCreate, ScopeFromBody, "Generate baseline snapshot (draft)"),
	ep(http.MethodGet, "/baselines/{id}", PermBaselineRead, ScopeFromResource, "Get baseline"),
	ep(http.MethodPost, "/baselines/{id}/confirm", PermBaselineConfirm, ScopeFromResource, "Confirm baseline (human only; issues baseline_id, number, event_id)"),
	ep(http.MethodGet, "/changes", PermChangeRead, ScopeFromQuery, "List change requests"),
	ep(http.MethodPost, "/changes", PermChangeCreate, ScopeFromBody, "Create change request"),
	ep(http.MethodGet, "/changes/{id}", PermChangeRead, ScopeFromResource, "Get change request"),
	ep(http.MethodPatch, "/changes/{id}", PermChangeUpdate, ScopeFromResource, "Edit change draft or impact assessment"),
	ep(http.MethodDelete, "/changes/{id}", PermChangeArchive, ScopeFromResource, "Archive an unconfirmed change draft"),
	ep(http.MethodPost, "/changes/{id}/decide", PermChangeDecide, ScopeFromResource, "Approve or reject change request (rejection keeps current baseline pointer)"),

	// 03: people organization, bindings, resolve.
	ep(http.MethodGet, "/orgs", PermOrgRead, ScopeFromQuery, "List organizations"),
	ep(http.MethodPost, "/orgs", PermOrgCreate, ScopeFromBody, "Create organization"),
	ep(http.MethodGet, "/orgs/{id}", PermOrgRead, ScopeFromResource, "Get organization"),
	ep(http.MethodPatch, "/orgs/{id}", PermOrgUpdate, ScopeFromResource, "Update organization"),
	ep(http.MethodDelete, "/orgs/{id}", PermOrgArchive, ScopeFromResource, "Archive organization"),
	ep(http.MethodGet, "/orgs/{id}/members", PermOrgRead, ScopeFromResource, "List organization members"),
	ep(http.MethodPost, "/orgs/{id}/members", PermOrgMemberManage, ScopeFromResource, "Add organization member (user, role, primary)"),
	ep(http.MethodPatch, "/orgs/{id}/members/{user_id}", PermOrgMemberManage, ScopeFromResource, "Update organization member role or primary flag"),
	ep(http.MethodDelete, "/orgs/{id}/members/{user_id}", PermOrgMemberManage, ScopeFromResource, "Remove organization member"),
	ep(http.MethodGet, "/bindings", PermBindingRead, ScopeFromQuery, "List role bindings"),
	ep(http.MethodPost, "/bindings", PermBindingCreate, ScopeFromBody, "Create binding of role, person, and workspace/organization"),
	ep(http.MethodGet, "/bindings/{id}", PermBindingRead, ScopeFromResource, "Get binding"),
	ep(http.MethodPatch, "/bindings/{id}", PermBindingUpdate, ScopeFromResource, "Update binding (including multi-assignee policy)"),
	ep(http.MethodDelete, "/bindings/{id}", PermBindingArchive, ScopeFromResource, "Delete binding"),
	ep(http.MethodPost, "/resolve", PermBindingRead, ScopeFromBody, "Resolve stage/acceptance role assignees (users, source, mode, blocked_reason, policy_rev, exempt, allow_basis)"),

	// 04: policy, iterations, releases.
	ep(http.MethodGet, "/policies", PermPolicyRead, ScopeFromQuery, "List authorization policies"),
	ep(http.MethodPost, "/policies", PermPolicyManage, ScopeFromBody, "Create allow/deny policy (deny wins)"),
	ep(http.MethodPatch, "/policies/{id}", PermPolicyManage, ScopeFromResource, "Update authorization policy"),
	ep(http.MethodDelete, "/policies/{id}", PermPolicyManage, ScopeFromResource, "Delete authorization policy"),
	ep(http.MethodGet, "/iterations", PermIterationRead, ScopeFromQuery, "List iterations (master data and sync status)"),
	ep(http.MethodPost, "/iterations", PermIterationCreate, ScopeFromBody, "Create iteration master data"),
	ep(http.MethodGet, "/iterations/{id}", PermIterationRead, ScopeFromResource, "Get iteration"),
	ep(http.MethodPatch, "/iterations/{id}", PermIterationUpdate, ScopeFromResource, "Edit iteration fields or change scope (scope change requires iteration.scope_change, validates old/new scopes and all associated edges before sync; locked after sync)"),
	ep(http.MethodDelete, "/iterations/{id}", PermIterationArchive, ScopeFromResource, "Archive iteration"),
	ep(http.MethodPost, "/iterations/{id}/transition", PermIterationUpdate, ScopeFromResource, "Transition iteration state (plan, in_progress, completed, cancelled; leaving completed or cancelled requires iteration.reopen)"),
	ep(http.MethodGet, "/releases", PermReleaseRead, ScopeFromQuery, "List releases (master data and sync status)"),
	ep(http.MethodPost, "/releases", PermReleaseCreate, ScopeFromBody, "Create release master data (major, patch, temporary; parent and merge-back flag)"),
	ep(http.MethodGet, "/releases/{id}", PermReleaseRead, ScopeFromResource, "Get release"),
	ep(http.MethodPatch, "/releases/{id}", PermReleaseUpdate, ScopeFromResource, "Edit release fields or change scope (scope change requires release.scope_change, validates old/new scopes and all associated edges before sync; locked after sync)"),
	ep(http.MethodDelete, "/releases/{id}", PermReleaseArchive, ScopeFromResource, "Archive release"),
	ep(http.MethodPost, "/releases/{id}/transition", PermReleaseUpdate, ScopeFromResource, "Transition release state (plan, in_development, pending_publish, published, closed, cancelled; non-terminal states can be cancelled)"),

	// 05: sync and execution views.
	ep(http.MethodGet, "/sync", PermSyncRead, ScopeFromQuery, "View sync records and backlog status"),
	ep("POST", "/sync/{event}/retry", PermSyncRetry, ScopeFromResource, "Resend sync event with the original event ID (202 returns the original event_id)"),
	ep(http.MethodGet, "/execution/iterations", PermIterationRead, ScopeFromQuery, "Read-only execution-side iteration projection"),
	ep(http.MethodGet, "/execution/releases", PermReleaseRead, ScopeFromQuery, "Read-only execution-side release projection (master vs local)"),
	ep(http.MethodPost, "/execution/releases/{id}/merge", PermReleaseMerge, ScopeFromResource, "Record merge-back-to-trunk evidence (returns missing gate items)"),
	ep(http.MethodGet, "/execution/epics", PermEpicRead, ScopeFromQuery, "Execution-side epic projection"),
	ep(http.MethodGet, "/execution/stories", PermStoryRead, ScopeFromQuery, "Execution-side story projection"),

	// 06: epics, solutions, stories.
	ep(http.MethodGet, "/epics", PermEpicRead, ScopeFromQuery, "List epics (pinned requirement and baseline references)"),
	ep(http.MethodPost, "/epics", PermEpicCreate, ScopeFromBody, "Create epic (rejected when baseline is unconfirmed)"),
	ep(http.MethodGet, "/epics/{id}", PermEpicRead, ScopeFromResource, "Get epic"),
	ep(http.MethodPatch, "/epics/{id}", PermEpicUpdate, ScopeFromResource, "Edit epic"),
	ep(http.MethodDelete, "/epics/{id}", PermEpicArchive, ScopeFromResource, "Archive epic"),
	ep(http.MethodGet, "/solutions", PermSolutionRead, ScopeFromQuery, "List solution versions (with stale-reference marker)"),
	ep(http.MethodPost, "/solutions", PermSolutionCreate, ScopeFromBody, "Create solution version (product or technical)"),
	ep(http.MethodGet, "/solutions/{id}", PermSolutionRead, ScopeFromResource, "Get solution version"),
	ep(http.MethodPatch, "/solutions/{id}", PermSolutionUpdate, ScopeFromResource, "Edit solution version"),
	ep(http.MethodDelete, "/solutions/{id}", PermSolutionArchive, ScopeFromResource, "Archive an unreferenced solution version"),
	ep(http.MethodPost, "/solutions/{id}/activate", PermSolutionUpdate, ScopeFromResource, "Activate solution version (only one active)"),
	ep(http.MethodGet, "/stories", PermStoryRead, ScopeFromQuery, "List stories with related and reverse traceability filters"),
	ep(http.MethodPost, "/stories", PermStoryCreate, ScopeFromBody, "Create story under a confirmed-baseline epic"),
	ep(http.MethodGet, "/stories/{id}", PermStoryRead, ScopeFromResource, "Get story detail with links, evidence, gaps, and trace"),
	ep(http.MethodPatch, "/stories/{id}", PermStoryUpdate, ScopeFromResource, "Edit story fields and state linkage"),
	ep(http.MethodDelete, "/stories/{id}", PermStoryArchive, ScopeFromResource, "Archive story"),
	ep(http.MethodPost, "/stories/{id}/links", PermStoryUpdate, ScopeFromResource, "Link story to issue, iteration, release, or evidence (validates scope containment)"),
	ep(http.MethodPost, "/stories/{id}/dispatch", PermStoryDispatch, ScopeFromResource, "Dispatch story (binds main issue, execution sub-issues, assignee, stage; optional issue-creation port)"),

	// 07: handovers.
	ep(http.MethodGet, "/handovers", PermHandoverRead, ScopeFromQuery, "List handovers"),
	ep(http.MethodPost, "/handovers", PermHandoverCreate, ScopeFromBody, "Create handover (locks source object, freezes recipients)"),
	ep(http.MethodGet, "/handovers/{id}", PermHandoverRead, ScopeFromResource, "Get handover"),
	ep("POST", "/handovers/{id}/decide", PermHandoverDecide, ScopeFromResource, "Decide handover: accept, reject, revoke, remind"),

	// 08: gates and acceptances.
	ep(http.MethodGet, "/gates", PermGateRead, ScopeFromQuery, "List stage gate records"),
	ep(http.MethodPost, "/gates", PermGateCreate, ScopeFromBody, "Submit stage gate deliverables (agents may submit)"),
	ep(http.MethodGet, "/gates/{id}", PermGateRead, ScopeFromResource, "Get stage gate record"),
	ep(http.MethodPost, "/gates/{id}/vote", PermGateVote, ScopeFromResource, "Vote on stage gate: pass, return, reject (human only, round and roster frozen)"),
	ep(http.MethodPost, "/gates/{id}/reopen", PermGateCreate, ScopeFromResource, "Reopen a paused stage gate as a new round after checker eligibility changes"),
	ep(http.MethodGet, "/acceptances", PermAcceptanceRead, ScopeFromQuery, "List acceptance stages"),
	ep(http.MethodPost, "/acceptances", PermAcceptanceCreate, ScopeFromBody, "Create acceptance stage (stage_acceptance, final_acceptance, user_final)"),
	ep(http.MethodGet, "/acceptances/{id}", PermAcceptanceRead, ScopeFromResource, "Get acceptance stage"),
	ep("POST", "/acceptances/{id}/decide", PermAcceptanceDecide, ScopeFromResource, "Decide acceptance stage: a human submits passed, returned, or rejected; pending and exempt are system-generated states (human only; user_final uses acceptance.user_confirm)"),

	// 09: events, context, notices, audit.
	ep(http.MethodGet, "/events", PermEventRead, ScopeFromQuery, "Process event timeline (entity filters, since, format=json|csv export)"),
	ep(http.MethodGet, "/events/options", PermEventRead, ScopeFromQuery, "Filter options derived from visible events (field=entity or actor, q, limit, cursor)"),
	ep(http.MethodGet, "/context", PermContextRead, ScopeFromQuery, "Task context: {principal, refs, relations, valid_at}"),
	ep(http.MethodGet, "/context/options", PermContextRead, ScopeFromQuery, "Task options with visible context (as_of, q, limit, cursor)"),
	ep(http.MethodGet, "/notices", PermNoticeRead, ScopeFromQuery, "List in-app notices (own only)"),
	ep(http.MethodPost, "/notices/{id}/read", PermNoticeRead, ScopeFromResource, "Mark notice as read (own only; events are immutable)"),
	ep(http.MethodGet, "/audit", PermAuditRead, ScopeFromQuery, "View audit log (scope admin)"),
	ep(http.MethodGet, "/audit/export", PermAuditExport, ScopeFromQuery, "Export audit log (authorized)"),
	ep(http.MethodGet, "/audit/options", PermAuditRead, ScopeFromQuery, "Actor filter options derived from visible audit entries (field=actor, q, limit, cursor)"),
}

func init() {
	for i := range EndpointCatalog {
		if strings.Contains(EndpointCatalog[i].Path, "{event}") {
			EndpointCatalog[i].IDParam = "event"
		}
	}
}

// EndpointKey is a stable lookup key for an endpoint catalog entry.
func EndpointKey(method, path string) string {
	return strings.ToUpper(method) + " " + path
}

// LookupEndpoint finds a catalog entry by method and path.
func LookupEndpoint(method, path string) (Endpoint, bool) {
	key := EndpointKey(method, path)
	for _, e := range EndpointCatalog {
		if EndpointKey(e.Method, e.Path) == key {
			return e, true
		}
	}
	return Endpoint{}, false
}
