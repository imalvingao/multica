package notice

// EventMapping documents how a process event type maps to notice categories,
// target business objects and recipients. It is the single source for the
// event-to-notice table in docs/collab-notice-v1.md and is exercised by
// fixture tests so producer payload conventions stay aligned with delivery.
type EventMapping struct {
	NoticeTypes        []NoticeType
	EventTypes         []string
	InCoverageManifest bool
	Producer           string
	Classification     string
	CategoryValues     []string
	StateValues        []string
	PendingMarkers     []string
	TargetIDKeys       []string
	RecipientKeys      []string
	MissingBehavior    string
}

const (
	missingRecipientBehavior = "skip delivery; audit missing_recipient, agent_only_recipients, invalid_recipients or empty_recipients"
	noFallbackBehavior       = "explicit recipients required; human actor fallback is not used"
)

// EventMappingCatalog covers every event type Classify recognizes and every
// notice type exposed by the API. Entries flagged InCoverageManifest are part
// of the trace EventCoverageManifest; remaining entries are compatibility or
// producer-specific aliases owned by the named emitter surface.
var EventMappingCatalog = []EventMapping{
	{
		NoticeTypes: []NoticeType{
			TypeReviewPending, TypeBaselinePending, TypeHandoverPending,
			TypeAcceptancePending, TypeReturned, TypeStatusChanged,
		},
		EventTypes:         []string{"demand.requirement.transitioned"},
		InCoverageManifest: true,
		Producer:           "requirement lifecycle and review/baseline emitter",
		Classification: "payload.to_state_category|state_category|notice_type|notice_hint selects a supported category; " +
			"payload.returned|is_returned or payload.action|result|decision return markers yield returned; " +
			"payload.pending|is_pending without a category hint yields status_changed; " +
			"otherwise payload.to_state|to|state|new_state|target_state falls back to default state-code mapping; " +
			"missing category and state yield status_changed",
		CategoryValues:  []string{"review_pending", "baseline_pending", "handover_pending", "acceptance_pending", "returned", "status_changed"},
		StateValues:     []string{"reviewing", "to_baseline_confirm", "handing_over", "accepting", "returned"},
		TargetIDKeys:    []string{"requirement_id", "baseline_id"},
		RecipientKeys:   []string{"recipient_ids", "recipients", "reviewer_ids", "assignee_ids", "acceptors", "owner_ids"},
		MissingBehavior: missingRecipientBehavior + "; pending/returned never fall back to the initiator",
	},
	{
		NoticeTypes:        []NoticeType{TypeReviewPending},
		EventTypes:         []string{"review.requested", "demand.review.requested", "review.pending", "review.created"},
		InCoverageManifest: false,
		Producer:           "review/baseline compatibility alias",
		Classification:     "fixed event type -> review_pending",
		TargetIDKeys:       []string{"requirement_id", "review_id"},
		RecipientKeys:      []string{"recipient_ids", "reviewer_ids", "reviewers"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeReturned},
		EventTypes:         []string{"review.returned", "review.rejected"},
		InCoverageManifest: false,
		Producer:           "review/baseline compatibility alias",
		Classification:     "fixed event type -> returned",
		TargetIDKeys:       []string{"requirement_id", "review_id"},
		RecipientKeys:      []string{"recipient_ids", "requester_ids", "owner_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeStatusChanged},
		EventTypes:         []string{"review.passed", "review.approved", "review.completed"},
		InCoverageManifest: false,
		Producer:           "review/baseline compatibility alias",
		Classification:     "fixed event type -> status_changed",
		TargetIDKeys:       []string{"requirement_id", "review_id"},
		RecipientKeys:      []string{"recipient_ids", "owner_ids"},
		MissingBehavior:    missingRecipientBehavior + "; human actor fallback applies when no explicit recipient field exists",
	},
	{
		NoticeTypes:        []NoticeType{TypeStatusChanged},
		EventTypes:         []string{"demand.baseline.confirmed"},
		InCoverageManifest: true,
		Producer:           "review/baseline emitter",
		Classification:     "fixed event type -> status_changed",
		TargetIDKeys:       []string{"requirement_id", "baseline_id"},
		RecipientKeys:      []string{"recipient_ids", "owner_ids", "requester_ids"},
		MissingBehavior:    missingRecipientBehavior + "; human actor fallback applies when no explicit recipient field exists",
	},
	{
		NoticeTypes:        []NoticeType{TypeBaselinePending},
		EventTypes:         []string{"baseline.requested", "demand.baseline.requested", "baseline.pending", "baseline.created"},
		InCoverageManifest: false,
		Producer:           "review/baseline compatibility alias",
		Classification:     "fixed event type -> baseline_pending",
		TargetIDKeys:       []string{"requirement_id", "baseline_id"},
		RecipientKeys:      []string{"recipient_ids", "assignee_ids", "owner_ids", "approver_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeHandoverPending},
		EventTypes:         []string{"handover.created", "handover.requested", "handover.pending", "handover.reminded", "handover.remind"},
		InCoverageManifest: false,
		Producer:           "handover emitter",
		Classification:     "fixed event type -> handover_pending",
		TargetIDKeys:       []string{"handover_id", "requirement_id"},
		RecipientKeys:      []string{"recipient_ids", "receivers", "remaining_receivers"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeHandoverPending, TypeReturned, TypeStatusChanged},
		EventTypes:         []string{"handover.decided"},
		InCoverageManifest: true,
		Producer:           "handover emitter",
		Classification: "payload.returned|is_returned or payload.action|result|decision|status return markers yield returned; " +
			"explicit category hint or payload.pending|is_pending or action remind/reminded/pending/requested/request yields handover_pending; " +
			"missing or other decision yields status_changed",
		CategoryValues:  []string{"handover_pending", "returned", "status_changed"},
		PendingMarkers:  []string{"pending", "is_pending", "remind", "reminded", "requested", "request"},
		TargetIDKeys:    []string{"handover_id", "requirement_id"},
		RecipientKeys:   []string{"recipient_ids", "receivers", "remaining_receivers"},
		MissingBehavior: noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeStatusChanged},
		EventTypes:         []string{"handover.accepted"},
		InCoverageManifest: true,
		Producer:           "handover emitter",
		Classification:     "fixed event type -> status_changed",
		TargetIDKeys:       []string{"handover_id", "requirement_id"},
		RecipientKeys:      []string{"recipient_ids", "receivers", "requester_ids", "owner_ids"},
		MissingBehavior:    missingRecipientBehavior + "; human actor fallback applies when no explicit recipient field exists",
	},
	{
		NoticeTypes:        []NoticeType{TypeReturned},
		EventTypes:         []string{"handover.rejected", "handover.returned", "handover.revoked"},
		InCoverageManifest: false,
		Producer:           "handover compatibility alias",
		Classification:     "fixed event type -> returned",
		TargetIDKeys:       []string{"handover_id", "requirement_id"},
		RecipientKeys:      []string{"recipient_ids", "receivers", "requester_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeGatePending},
		EventTypes:         []string{"gate.created", "gate.requested", "gate.pending", "gate.started"},
		InCoverageManifest: false,
		Producer:           "gate emitter",
		Classification:     "fixed event type -> gate_pending",
		TargetIDKeys:       []string{"gate_id", "requirement_id"},
		RecipientKeys:      []string{"recipient_ids", "checker_ids", "checkers", "reviewer_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeGatePending, TypeReturned, TypeStatusChanged},
		EventTypes:         []string{"gate.voted"},
		InCoverageManifest: true,
		Producer:           "gate emitter",
		Classification: "payload.returned|is_returned or payload.result|action|decision|vote|status|state return markers yield returned; " +
			"explicit category hint or payload.pending|is_pending or result pending/waiting/requested/created yields gate_pending; " +
			"missing or other result yields status_changed",
		CategoryValues:  []string{"gate_pending", "returned", "status_changed"},
		PendingMarkers:  []string{"pending", "is_pending", "waiting", "requested", "created"},
		TargetIDKeys:    []string{"gate_id", "requirement_id"},
		RecipientKeys:   []string{"recipient_ids", "checker_ids", "checkers", "reviewer_ids"},
		MissingBehavior: noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeGatePending, TypeReturned, TypeStatusChanged},
		EventTypes:         []string{"delivery.gate.changed"},
		InCoverageManifest: true,
		Producer:           "gate emitter",
		Classification: "payload.returned|is_returned or payload.result|action|decision|vote|status|state return markers yield returned; " +
			"explicit category hint or payload.pending|is_pending or status pending/waiting/requested/created yields gate_pending; " +
			"missing or other status yields status_changed",
		CategoryValues:  []string{"gate_pending", "returned", "status_changed"},
		PendingMarkers:  []string{"pending", "is_pending", "waiting", "requested", "created"},
		TargetIDKeys:    []string{"gate_id", "requirement_id"},
		RecipientKeys:   []string{"recipient_ids", "checker_ids", "checkers", "reviewer_ids"},
		MissingBehavior: noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeReturned},
		EventTypes:         []string{"gate.rejected", "gate.returned", "gate.revoked"},
		InCoverageManifest: false,
		Producer:           "gate compatibility alias",
		Classification:     "fixed event type -> returned",
		TargetIDKeys:       []string{"gate_id", "requirement_id"},
		RecipientKeys:      []string{"recipient_ids", "submitter_ids", "requester_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeAcceptancePending},
		EventTypes:         []string{"acceptance.created", "acceptance.requested", "acceptance.pending"},
		InCoverageManifest: false,
		Producer:           "acceptance emitter",
		Classification:     "fixed event type -> acceptance_pending",
		TargetIDKeys:       []string{"acceptance_id", "requirement_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "acceptance_assignee_ids", "assignee_ids", "acceptors"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeAcceptancePending, TypeReturned, TypeStatusChanged},
		EventTypes:         []string{"acceptance.decided"},
		InCoverageManifest: false,
		Producer:           "acceptance emitter",
		Classification: "payload.returned|is_returned or payload.result|action|decision|status|state return markers yield returned; " +
			"explicit category hint or payload.pending|is_pending or result pending/waiting/requested/created yields acceptance_pending; " +
			"missing or other result yields status_changed",
		CategoryValues:  []string{"acceptance_pending", "returned", "status_changed"},
		PendingMarkers:  []string{"pending", "is_pending", "waiting", "requested", "created"},
		TargetIDKeys:    []string{"acceptance_id", "requirement_id", "story_id"},
		RecipientKeys:   []string{"recipient_ids", "acceptance_assignee_ids", "assignee_ids", "acceptors"},
		MissingBehavior: noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeAcceptancePending, TypeReturned, TypeStatusChanged},
		EventTypes:         []string{"delivery.acceptance.changed"},
		InCoverageManifest: true,
		Producer:           "acceptance emitter",
		Classification: "payload.returned|is_returned or payload.result|action|decision|status|state return markers yield returned; " +
			"explicit category hint or payload.pending|is_pending or status pending/waiting/requested/created yields acceptance_pending; " +
			"missing or other status yields status_changed",
		CategoryValues:  []string{"acceptance_pending", "returned", "status_changed"},
		PendingMarkers:  []string{"pending", "is_pending", "waiting", "requested", "created"},
		TargetIDKeys:    []string{"acceptance_id", "requirement_id", "story_id"},
		RecipientKeys:   []string{"recipient_ids", "acceptance_assignee_ids", "assignee_ids", "acceptors"},
		MissingBehavior: noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeReturned},
		EventTypes:         []string{"acceptance.rejected", "acceptance.returned"},
		InCoverageManifest: false,
		Producer:           "acceptance compatibility alias",
		Classification:     "fixed event type -> returned",
		TargetIDKeys:       []string{"acceptance_id", "requirement_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "submitter_ids", "requester_ids"},
		MissingBehavior:    noFallbackBehavior + " (" + missingRecipientBehavior + ")",
	},
	{
		NoticeTypes:        []NoticeType{TypeSyncFailed},
		EventTypes:         []string{"sync.failed"},
		InCoverageManifest: true,
		Producer:           "sync emitter via trace failure port",
		Classification:     "fixed failure event type or payload.failure_kind=sync_failed -> sync_failed",
		TargetIDKeys:       []string{"sync_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id", "task_id"},
		RecipientKeys:      []string{"recipient_ids", "target_user_ids", "manager_user_id", "owner_ids"},
		MissingBehavior:    missingRecipientBehavior + "; system actor never falls back",
	},
	{
		NoticeTypes:        []NoticeType{TypeRoleUnmapped},
		EventTypes:         []string{"blocking.role_unmapped"},
		InCoverageManifest: true,
		Producer:           "role resolution emitter via trace failure port",
		Classification:     "fixed failure event type or payload.failure_kind=role_unmapped -> role_unmapped",
		TargetIDKeys:       []string{"task_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "target_user_ids", "owner_ids", "manager_user_id"},
		MissingBehavior:    missingRecipientBehavior + "; system actor never falls back",
	},
	{
		NoticeTypes:        []NoticeType{TypeAgentBlocked},
		EventTypes:         []string{"agent.blocked"},
		InCoverageManifest: true,
		Producer:           "agent execution trace failure port",
		Classification:     "fixed failure event type or payload.failure_kind=agent_blocked -> agent_blocked",
		TargetIDKeys:       []string{"task_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "target_user_ids", "owner_ids", "assignee_ids"},
		MissingBehavior:    missingRecipientBehavior + "; system actor never falls back",
	},
	{
		NoticeTypes:        []NoticeType{TypeAgentFailed},
		EventTypes:         []string{"agent.failed"},
		InCoverageManifest: true,
		Producer:           "agent execution trace failure port",
		Classification:     "fixed failure event type or payload.failure_kind=agent_failed -> agent_failed",
		TargetIDKeys:       []string{"task_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "iteration_id", "release_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "target_user_ids", "owner_ids", "assignee_ids"},
		MissingBehavior:    missingRecipientBehavior + "; system actor never falls back",
	},
	{
		NoticeTypes:        []NoticeType{TypeSyncFailed, TypeRoleUnmapped, TypeAgentBlocked, TypeAgentFailed},
		EventTypes:         []string{"*"},
		InCoverageManifest: false,
		Producer:           "trace failure port compatibility payload",
		Classification:     "payload.failure_kind selects the failure notice type for non-standard event names",
		TargetIDKeys:       []string{"task_id", "sync_id", "requirement_id", "handover_id", "gate_id", "acceptance_id", "baseline_id", "story_id"},
		RecipientKeys:      []string{"recipient_ids", "target_user_ids", "owner_ids", "manager_user_id"},
		MissingBehavior:    missingRecipientBehavior + "; system actor never falls back",
	},
}
