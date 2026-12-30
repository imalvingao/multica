// Package notice implements the in-app notice slice of collaboration API v0.1.
// It consumes persisted process events, fans them out to recipient inboxes with
// idempotent deduplication, stores read state, and exposes authorized list and
// mark-read endpoints.
package notice

import (
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// NoticeType is the stable client-facing notice category derived from a process
// event. Clients localize copy from this value and the business object.
type NoticeType string

const (
	TypeReviewPending     NoticeType = "review_pending"
	TypeBaselinePending   NoticeType = "baseline_pending"
	TypeHandoverPending   NoticeType = "handover_pending"
	TypeGatePending       NoticeType = "gate_pending"
	TypeAcceptancePending NoticeType = "acceptance_pending"
	TypeReturned          NoticeType = "returned"
	TypeStatusChanged     NoticeType = "status_changed"
	TypeSyncFailed        NoticeType = "sync_failed"
	TypeAgentBlocked      NoticeType = "agent_blocked"
	TypeAgentFailed       NoticeType = "agent_failed"
	TypeRoleUnmapped      NoticeType = "role_unmapped"
)

// AllNoticeTypes lists every supported notice category in stable order.
var AllNoticeTypes = []NoticeType{
	TypeReviewPending,
	TypeBaselinePending,
	TypeHandoverPending,
	TypeGatePending,
	TypeAcceptancePending,
	TypeReturned,
	TypeStatusChanged,
	TypeSyncFailed,
	TypeAgentBlocked,
	TypeAgentFailed,
	TypeRoleUnmapped,
}

// IsNoticeType reports whether value is a supported notice category.
func IsNoticeType(value string) bool {
	for _, typ := range AllNoticeTypes {
		if string(typ) == value {
			return true
		}
	}
	return false
}

// Notice states exposed in responses.
const (
	NoticeStateUnread = "unread"
	NoticeStateRead   = "read"
)

// Outbox delivery row statuses (shared collab.outbox status vocabulary).
const (
	OutboxPending = "pending"
	OutboxLeased  = "leased"
	OutboxSent    = "sent"
	OutboxFailed  = "failed"
	OutboxDead    = "dead"
)

// NoticeDestinationPrefix namespaces notice outbox rows inside collab.outbox.
const NoticeDestinationPrefix = "notice:"

// BusinessObject identifies the object a notice links to.
type BusinessObject struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// NoticeView is the authorized API representation of a notice. Read state is
// derived from read_at; GET /notices is read-only and never marks a notice read.
type NoticeView struct {
	ID             string         `json:"id"`
	Rev            int64          `json:"rev"`
	Scope          collabv1.Scope `json:"scope"`
	EventID        string         `json:"event_id"`
	EventType      string         `json:"event_type"`
	UserID         string         `json:"user_id"`
	Type           NoticeType     `json:"type"`
	State          string         `json:"state"`
	ReadAt         *string        `json:"read_at"`
	BusinessObject BusinessObject `json:"business_object"`
	JumpLink       string         `json:"jump_link"`
	Source         string         `json:"source,omitempty"`
	OccurredAt     string         `json:"occurred_at,omitempty"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

// NoticeRecord is one row of collab.notice. The notice type, business object
// and jump link are derived from the immutable event at read time.
type NoticeRecord struct {
	ID        string
	TenantID  string
	Scope     collabv1.Scope
	Rev       int64
	CreatedBy string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
	EventID   string
	UserID    string
	ReadAt    *time.Time
}

// OutboxRecord is one row of collab.outbox used for notice fan-out. The
// recipient user ID is encoded in Destination as "notice:<user_id>".
type OutboxRecord struct {
	ID          string
	TenantID    string
	Scope       collabv1.Scope
	Rev         int64
	CreatedBy   string
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	EventID     string
	Destination string
	Attempt     int
	NextAt      time.Time
	Lease       *time.Time
	Status      string
}

// NoticeFilter narrows a notice list query for one recipient.
type NoticeFilter struct {
	TenantID string
	UserID   string
	Scope    *collabv1.Scope
	State    string // "", "unread", "read"
	ID       string // optional exact notice ID
}

// OutboxClaimFilter selects due notice outbox rows to claim.
type OutboxClaimFilter struct {
	TenantID string // optional
	EventID  string // optional
	Limit    int
}

// BuildView derives the authorized view of a notice from its stored row and
// immutable source event.
func BuildView(rec NoticeRecord, ev trace.EventEnvelope) (NoticeView, bool) {
	typ, ok := Classify(ev)
	if !ok {
		return NoticeView{}, false
	}
	obj := BusinessObjectFor(ev, typ)
	state := NoticeStateUnread
	var readAt *string
	if rec.ReadAt != nil {
		state = NoticeStateRead
		formatted := rec.ReadAt.UTC().Format(collabv1.RFC3339)
		readAt = &formatted
	}
	return NoticeView{
		ID:             rec.ID,
		Rev:            rec.Rev,
		Scope:          rec.Scope,
		EventID:        rec.EventID,
		EventType:      ev.Type,
		UserID:         rec.UserID,
		Type:           typ,
		State:          state,
		ReadAt:         readAt,
		BusinessObject: obj,
		JumpLink:       JumpLinkFor(ev, typ, obj),
		Source:         ev.Source,
		OccurredAt:     ev.OccurredAt,
		CreatedAt:      rec.CreatedAt.UTC().Format(collabv1.RFC3339),
		UpdatedAt:      rec.UpdatedAt.UTC().Format(collabv1.RFC3339),
	}, true
}

// Classify maps a process event to a notice category. Events that are not key
// notification triggers return ok=false and produce no notice.
func Classify(ev trace.EventEnvelope) (NoticeType, bool) {
	if typ, ok := failureNoticeType(ev.Type); ok {
		return typ, true
	}
	if kind := payloadString(ev, "failure_kind"); kind != "" {
		switch kind {
		case trace.FailureSyncFailed:
			return TypeSyncFailed, true
		case trace.FailureRoleUnmapped:
			return TypeRoleUnmapped, true
		case trace.FailureAgentBlocked:
			return TypeAgentBlocked, true
		case trace.FailureAgentFailed:
			return TypeAgentFailed, true
		}
	}
	switch ev.Type {
	case "demand.requirement.transitioned":
		return classifyRequirementTransition(ev), true
	case "demand.baseline.confirmed":
		return TypeStatusChanged, true
	case "handover.accepted":
		return TypeStatusChanged, true
	case "review.requested", "demand.review.requested", "review.pending", "review.created":
		return TypeReviewPending, true
	case "review.returned", "review.rejected":
		return TypeReturned, true
	case "review.passed", "review.approved", "review.completed":
		return TypeStatusChanged, true
	case "baseline.requested", "demand.baseline.requested", "baseline.pending", "baseline.created":
		return TypeBaselinePending, true
	case "handover.created", "handover.requested", "handover.pending", "handover.reminded", "handover.remind":
		return TypeHandoverPending, true
	case "handover.rejected", "handover.returned", "handover.revoked":
		return TypeReturned, true
	case "handover.decided":
		return classifyHandoverDecision(ev), true
	case "gate.created", "gate.requested", "gate.pending", "gate.started":
		return TypeGatePending, true
	case "gate.voted", "delivery.gate.changed":
		return classifyGate(ev), true
	case "gate.rejected", "gate.returned", "gate.revoked":
		return TypeReturned, true
	case "acceptance.created", "acceptance.requested", "acceptance.pending":
		return TypeAcceptancePending, true
	case "acceptance.decided", "delivery.acceptance.changed":
		return classifyAcceptance(ev), true
	case "acceptance.rejected", "acceptance.returned":
		return TypeReturned, true
	}
	return "", false
}

func failureNoticeType(eventType string) (NoticeType, bool) {
	switch eventType {
	case trace.EventTypeSyncFailed:
		return TypeSyncFailed, true
	case trace.EventTypeAgentBlocked:
		return TypeAgentBlocked, true
	case trace.EventTypeAgentFailed:
		return TypeAgentFailed, true
	case trace.EventTypeRoleUnmapped:
		return TypeRoleUnmapped, true
	default:
		return "", false
	}
}

// categoryNoticeType maps an explicit state-category/notification hint field
// to a notice type supported by the event family.
func categoryNoticeType(ev trace.EventEnvelope, allowed ...NoticeType) (NoticeType, bool) {
	raw := payloadString(ev, "to_state_category", "state_category", "notice_type", "notice_hint")
	if raw == "" {
		return "", false
	}
	var hint NoticeType
	switch normalizeState(raw) {
	case "review_pending", "review", "reviewing", "in_review", "to_review", "pending_review":
		hint = TypeReviewPending
	case "baseline_pending", "baseline", "to_baseline_confirm", "baseline_review", "pending_baseline":
		hint = TypeBaselinePending
	case "handover_pending", "handover", "handing_over", "pending_handover":
		hint = TypeHandoverPending
	case "gate_pending", "gate", "check_pending", "pending_gate":
		hint = TypeGatePending
	case "acceptance_pending", "acceptance", "accepting", "pending_acceptance":
		hint = TypeAcceptancePending
	case "returned", "return", "rejected", "reject", "revoked", "revoke", "rework", "send_back", "reopened":
		hint = TypeReturned
	case "status_changed", "changed", "updated", "status":
		hint = TypeStatusChanged
	default:
		return "", false
	}
	for _, typ := range allowed {
		if typ == hint {
			return hint, true
		}
	}
	return "", false
}

func hasExplicitReturn(ev trace.EventEnvelope, result string) bool {
	return isReturnMarker(result) || payloadBool(ev, "returned", "is_returned")
}

func hasExplicitPending(ev trace.EventEnvelope, result string) bool {
	if payloadBool(ev, "pending", "is_pending") {
		return true
	}
	switch normalizeState(result) {
	case "pending", "waiting", "requested", "created":
		return true
	default:
		return false
	}
}

func classifyRequirementTransition(ev trace.EventEnvelope) NoticeType {
	action := payloadString(ev, "action", "result", "decision")
	if hasExplicitReturn(ev, action) {
		return TypeReturned
	}
	if hint, ok := categoryNoticeType(ev, TypeReviewPending, TypeBaselinePending, TypeHandoverPending, TypeAcceptancePending, TypeReturned, TypeStatusChanged); ok {
		return hint
	}
	if payloadBool(ev, "pending", "is_pending") {
		return TypeStatusChanged
	}
	to := normalizeState(payloadString(ev, "to_state", "to", "state", "new_state", "target_state"))
	switch {
	case isReturnMarker(to):
		return TypeReturned
	case to == "reviewing" || to == "review_pending" || to == "in_review" || to == "review":
		return TypeReviewPending
	case to == "to_baseline_confirm" || to == "baseline_review" || to == "to_baseline" || to == "baseline_confirm" || to == "baseline_pending":
		return TypeBaselinePending
	case to == "handing_over" || to == "handover_pending" || to == "pending_handover":
		return TypeHandoverPending
	case to == "accepting" || to == "acceptance_pending" || to == "pending_acceptance" || to == "to_accept":
		return TypeAcceptancePending
	default:
		return TypeStatusChanged
	}
}

func classifyHandoverDecision(ev trace.EventEnvelope) NoticeType {
	action := normalizeState(payloadString(ev, "action", "result", "decision", "status"))
	if hasExplicitReturn(ev, action) {
		return TypeReturned
	}
	if hint, ok := categoryNoticeType(ev, TypeHandoverPending, TypeReturned, TypeStatusChanged); ok {
		return hint
	}
	switch {
	case payloadBool(ev, "pending", "is_pending"):
		return TypeHandoverPending
	case action == "remind" || action == "reminded" || action == "pending" || action == "requested" || action == "request":
		return TypeHandoverPending
	default:
		return TypeStatusChanged
	}
}

func classifyGate(ev trace.EventEnvelope) NoticeType {
	result := normalizeState(payloadString(ev, "result", "action", "decision", "vote", "status", "state"))
	if hasExplicitReturn(ev, result) {
		return TypeReturned
	}
	if hint, ok := categoryNoticeType(ev, TypeGatePending, TypeReturned, TypeStatusChanged); ok {
		return hint
	}
	if hasExplicitPending(ev, result) {
		return TypeGatePending
	}
	return TypeStatusChanged
}

func classifyAcceptance(ev trace.EventEnvelope) NoticeType {
	result := normalizeState(payloadString(ev, "result", "action", "decision", "status", "state"))
	if hasExplicitReturn(ev, result) {
		return TypeReturned
	}
	if hint, ok := categoryNoticeType(ev, TypeAcceptancePending, TypeReturned, TypeStatusChanged); ok {
		return hint
	}
	if hasExplicitPending(ev, result) {
		return TypeAcceptancePending
	}
	return TypeStatusChanged
}

func isReturnMarker(value string) bool {
	switch normalizeState(value) {
	case "return", "returned", "reject", "rejected", "revoke", "revoked", "send_back", "sendback", "rework", "reopened":
		return true
	default:
		return false
	}
}

func normalizeState(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func payloadString(ev trace.EventEnvelope, keys ...string) string {
	for _, source := range []map[string]any{ev.Payload, ev.Refs} {
		if source == nil {
			continue
		}
		for _, key := range keys {
			if v, ok := source[key].(string); ok {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func payloadBool(ev trace.EventEnvelope, keys ...string) bool {
	for _, source := range []map[string]any{ev.Payload, ev.Refs} {
		if source == nil {
			continue
		}
		for _, key := range keys {
			if v, ok := source[key].(bool); ok && v {
				return true
			}
		}
	}
	return false
}

// Recipient resolution sources and diagnostic reasons. Missing-recipient
// reasons are recorded as desensitized audit reason codes.
const (
	RecipientSourceExplicit      = "explicit"
	RecipientSourceActorFallback = "actor_fallback"

	RecipientReasonAgentOnly = "agent_only_recipients"
	RecipientReasonInvalid   = "invalid_recipients"
	RecipientReasonEmpty     = "empty_recipients"
	RecipientReasonMissing   = "missing_recipient"
)

// RecipientResolution is the deterministic outcome of resolving people who
// should receive an in-app notice for an event.
type RecipientResolution struct {
	Recipients []string
	Source     string
	Explicit   bool
	Reason     string
}

// recipientKeys are event payload/refs fields that carry explicit recipient
// user IDs. Explicit recipient fields are authoritative: when any recipient
// field is present, a human actor is never substituted for unresolved
// recipients.
var recipientKeys = []string{
	"recipient_ids", "recipient_id", "recipients",
	"receivers", "remaining_receivers",
	"notify_user_ids", "notify_user_id", "notification_user_ids", "notification_user_id",
	"reviewer_ids", "reviewer_id", "reviewers",
	"checker_ids", "checker_id", "checkers",
	"assignee_ids", "assignee_id", "assignees", "assignee",
	"acceptance_assignee_ids", "acceptance_assignee_id",
	"acceptor_ids", "acceptor_id", "acceptors",
	"approver_ids", "approver_id", "approvers",
	"owner_ids", "owner_id", "owner_user_ids", "owner_user_id", "owners", "owner",
	"requester_ids", "requester_id", "requester",
	"submitter_ids", "submitter_id", "submitter",
	"target_user_ids", "target_user_id",
	"user_ids", "user_id", "users",
	"manager_user_id", "manager_id",
	"role_assignee_id", "role_owner_id",
}

// ResolveRecipients resolves recipient user IDs for an event and notice type.
// Explicit recipient fields always win. If explicit fields exist but resolve
// to no human user (for example agent-only or malformed values), delivery is
// skipped with a diagnostic reason. The event actor is used only when the
// event carries no explicit recipient field at all and the notice type is the
// informational status_changed category.
func ResolveRecipients(ev trace.EventEnvelope, typ NoticeType) RecipientResolution {
	seen := map[string]bool{}
	explicit := false
	sawAgent := false
	sawInvalid := false
	sawValue := false
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		sawValue = true
		id := strings.ToLower(trimmed)
		if collabv1.ValidUUID(id) {
			seen[id] = true
			return
		}
		sawInvalid = true
	}
	collect := func(value any) {
		collectRecipientValue(value, add, &sawAgent, &sawInvalid, &sawValue)
	}
	for _, source := range []map[string]any{ev.Payload, ev.Refs} {
		if source == nil {
			continue
		}
		for _, key := range recipientKeys {
			if value, ok := source[key]; ok {
				explicit = true
				collect(value)
			}
		}
		// Baseline snapshots pin acceptance assignees inside acceptance_refs.
		if value, ok := source["acceptance_refs"]; ok {
			explicit = true
			collectAcceptanceRefs(value, collect)
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	if len(out) > 0 {
		return RecipientResolution{Recipients: out, Source: RecipientSourceExplicit, Explicit: explicit}
	}
	if explicit {
		reason := RecipientReasonInvalid
		switch {
		case sawAgent:
			reason = RecipientReasonAgentOnly
		case sawInvalid || sawValue:
			reason = RecipientReasonInvalid
		default:
			reason = RecipientReasonEmpty
		}
		return RecipientResolution{Explicit: true, Reason: reason}
	}
	if typ == TypeStatusChanged && ev.Actor.Type == "user" && ev.Actor.ID != nil {
		actorID := strings.ToLower(strings.TrimSpace(*ev.Actor.ID))
		if collabv1.ValidUUID(actorID) {
			return RecipientResolution{
				Recipients: []string{actorID},
				Source:     RecipientSourceActorFallback,
			}
		}
	}
	return RecipientResolution{Reason: RecipientReasonMissing}
}

// ExtractRecipients returns resolved recipients for an informational
// status_changed event, including the human-actor fallback when no explicit
// recipient field exists. Delivery code must call ResolveRecipients with the
// classified notice type so pending/returned types never fall back to the
// initiator.
func ExtractRecipients(ev trace.EventEnvelope) []string {
	return ResolveRecipients(ev, TypeStatusChanged).Recipients
}

func collectAcceptanceRefs(value any, collect func(any)) {
	switch refs := value.(type) {
	case []any:
		for _, item := range refs {
			if m, ok := item.(map[string]any); ok {
				if v, ok := m["assignee"]; ok {
					collect(v)
				}
				if v, ok := m["assignee_id"]; ok {
					collect(v)
				}
			}
		}
	case []map[string]any:
		for _, m := range refs {
			if v, ok := m["assignee"]; ok {
				collect(v)
			}
			if v, ok := m["assignee_id"]; ok {
				collect(v)
			}
		}
	}
}

func collectRecipientValue(value any, add func(string), sawAgent, sawInvalid, sawValue *bool) {
	switch v := value.(type) {
	case nil:
		return
	case string:
		if strings.TrimSpace(v) != "" {
			*sawValue = true
		}
		add(v)
	case []string:
		for _, item := range v {
			collectRecipientValue(item, add, sawAgent, sawInvalid, sawValue)
		}
	case []any:
		for _, item := range v {
			collectRecipientValue(item, add, sawAgent, sawInvalid, sawValue)
		}
	case map[string]string:
		if isAgentReceiver(v["kind"]) || isAgentReceiver(v["type"]) {
			*sawAgent = true
			*sawValue = true
			return
		}
		matched := false
		for _, key := range []string{"id", "user_id", "user", "assignee"} {
			if raw, ok := v[key]; ok {
				matched = true
				collectRecipientValue(raw, add, sawAgent, sawInvalid, sawValue)
			}
		}
		if !matched && len(v) > 0 {
			*sawInvalid = true
			*sawValue = true
		}
	case map[string]any:
		if isAgentReceiver(stringField(v["kind"])) || isAgentReceiver(stringField(v["type"])) {
			*sawAgent = true
			*sawValue = true
			return
		}
		matched := false
		for _, key := range []string{"id", "user_id", "user", "assignee"} {
			if raw, ok := v[key]; ok {
				matched = true
				collectRecipientValue(raw, add, sawAgent, sawInvalid, sawValue)
			}
		}
		if !matched && len(v) > 0 {
			*sawInvalid = true
			*sawValue = true
		}
	case float64, int, int64, bool:
		*sawInvalid = true
		*sawValue = true
	}
}

func stringField(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func isAgentReceiver(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), "agent")
}

// RequiredPermission returns the business-object permission a recipient must
// still hold when a notice is delivered or viewed. notice.read is always
// checked separately on the notice scope.
func RequiredPermission(ev trace.EventEnvelope, typ NoticeType) collabv1.Permission {
	switch typ {
	case TypeSyncFailed:
		return collabv1.PermSyncRead
	case TypeAgentBlocked, TypeAgentFailed, TypeRoleUnmapped:
		return collabv1.PermEventRead
	}
	switch {
	case strings.HasPrefix(ev.Type, "handover."):
		return collabv1.PermHandoverRead
	case strings.HasPrefix(ev.Type, "gate.") || strings.HasPrefix(ev.Type, "delivery.gate."):
		return collabv1.PermGateRead
	case strings.HasPrefix(ev.Type, "acceptance.") || strings.HasPrefix(ev.Type, "delivery.acceptance."):
		return collabv1.PermAcceptanceRead
	case strings.HasPrefix(ev.Type, "demand."), strings.HasPrefix(ev.Type, "baseline."):
		return collabv1.PermRequirementRead
	case strings.HasPrefix(ev.Type, "review."):
		return collabv1.PermReviewRead
	default:
		if strings.HasPrefix(ev.StreamID, "requirement:") {
			return collabv1.PermRequirementRead
		}
		return collabv1.PermEventRead
	}
}

// BusinessObjectFor derives the primary business object referenced by an event.
func BusinessObjectFor(ev trace.EventEnvelope, typ NoticeType) BusinessObject {
	preferred := preferredObjectKeys(ev, typ)
	for _, key := range preferred {
		if id := payloadUUID(ev, key); id != "" {
			return BusinessObject{Kind: objectKindForField(key), ID: id}
		}
	}
	if obj, ok := subjectObject(ev); ok {
		return obj
	}
	for _, key := range defaultObjectKeys {
		if id := payloadUUID(ev, key); id != "" {
			return BusinessObject{Kind: objectKindForField(key), ID: id}
		}
	}
	if kind, id, err := trace.ParseStreamID(ev.StreamID); err == nil && kind != "" && kind != "failure" {
		return BusinessObject{Kind: kind, ID: id}
	}
	return BusinessObject{Kind: "event", ID: ev.EventID}
}

var defaultObjectKeys = []string{
	"requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id",
	"story_id", "epic_id", "iteration_id", "release_id", "task_id", "sync_id",
}

func preferredObjectKeys(ev trace.EventEnvelope, typ NoticeType) []string {
	switch {
	case strings.HasPrefix(ev.Type, "handover."):
		return []string{"handover_id", "requirement_id", "baseline_id"}
	case strings.HasPrefix(ev.Type, "gate.") || strings.HasPrefix(ev.Type, "delivery.gate."):
		return []string{"gate_id", "requirement_id", "baseline_id"}
	case strings.HasPrefix(ev.Type, "acceptance.") || strings.HasPrefix(ev.Type, "delivery.acceptance."):
		return []string{"acceptance_id", "requirement_id", "baseline_id", "story_id"}
	case typ == TypeSyncFailed:
		return []string{"sync_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id", "task_id"}
	case typ == TypeAgentBlocked || typ == TypeAgentFailed || typ == TypeRoleUnmapped:
		return []string{"task_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id"}
	default:
		return []string{"requirement_id", "baseline_id", "handover_id", "gate_id", "acceptance_id"}
	}
}

func payloadUUID(ev trace.EventEnvelope, key string) string {
	for _, source := range []map[string]any{ev.Payload, ev.Refs} {
		if source == nil {
			continue
		}
		if raw, ok := source[key]; ok {
			if s, ok := raw.(string); ok {
				id := strings.ToLower(strings.TrimSpace(s))
				if collabv1.ValidUUID(id) {
					return id
				}
			}
		}
	}
	return ""
}

func subjectObject(ev trace.EventEnvelope) (BusinessObject, bool) {
	for _, source := range []map[string]any{ev.Payload, ev.Refs} {
		if source == nil {
			continue
		}
		raw, ok := source["subject"]
		if !ok {
			continue
		}
		if m, ok := raw.(map[string]any); ok {
			kind := strings.ToLower(strings.TrimSpace(stringField(m["kind"])))
			id := strings.ToLower(strings.TrimSpace(stringField(m["id"])))
			if kind != "" && collabv1.ValidUUID(id) {
				return BusinessObject{Kind: kind, ID: id}, true
			}
		}
	}
	return BusinessObject{}, false
}

func objectKindForField(key string) string {
	return strings.TrimSuffix(key, "_id")
}

// JumpLinkFor returns the workspace-relative frontend jump link for a notice.
// T-14b resolves these under /{workspaceSlug}/collab.
func JumpLinkFor(ev trace.EventEnvelope, typ NoticeType, obj BusinessObject) string {
	if typ == TypeSyncFailed {
		return "/collab/sync?event=" + url.QueryEscape(ev.EventID)
	}
	if typ == TypeAgentBlocked || typ == TypeAgentFailed || typ == TypeRoleUnmapped {
		return "/collab/history?event=" + url.QueryEscape(ev.EventID)
	}
	switch obj.Kind {
	case "requirement":
		return "/collab/requirements/" + obj.ID
	case "handover":
		return "/collab/handovers/" + obj.ID
	case "gate":
		return "/collab/reviews/" + obj.ID
	case "acceptance":
		return "/collab/acceptances/" + obj.ID
	case "iteration":
		return "/collab/iterations/" + obj.ID
	case "release":
		return "/collab/releases/" + obj.ID
	case "story":
		return "/collab/stories/" + obj.ID
	case "epic":
		return "/collab/epics/" + obj.ID
	default:
		return "/collab/history?event=" + url.QueryEscape(ev.EventID)
	}
}
