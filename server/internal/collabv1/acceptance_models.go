package collabv1

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Acceptance resolution sources. They record how the human acceptor was
// resolved: explicit request designation, pinned template configuration, or
// the final overall acceptance fallback chain (requirement owner -> project
// lead -> requirement creator).
const (
	AcceptanceSourceDesignated         = "designated"
	AcceptanceSourceConfiguredRole     = "configured_role"
	AcceptanceSourceConfiguredAssignee = "configured_assignee"
	AcceptanceSourceRequirementOwner   = "requirement_owner"
	AcceptanceSourceProjectLead        = "project_lead"
	AcceptanceSourceRequirementCreator = "requirement_creator"
	AcceptanceDecisionSourceStage      = "stage"
	AcceptanceDecisionSourceFinal      = "final"
	AcceptanceDecisionSourceUserFinal  = "user_final"
	AcceptanceSubjectRequirement       = "requirement"
	AcceptanceViewAll                  = "all"
	AcceptanceViewPending              = "pending"
	AcceptanceViewToMe                 = "to_me"
	AcceptanceViewSubmitted            = "submitted"
	AcceptanceDefaultReturnTo          = AcceptanceReturnResubmit
	maxAcceptanceReasonBytes           = 4000
	maxAcceptanceCriteriaBytes         = 4000
)

// AcceptanceEvent and AcceptanceNotice reuse the immutable event/notice row
// shape. Events and notices commit in the same transaction as the acceptance
// mutation.
type AcceptanceEvent = HandoverEvent
type AcceptanceNotice = HandoverNotice

// AcceptanceSubjectRef identifies the subject object an acceptance record
// belongs to.
type AcceptanceSubjectRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// AcceptanceRecord is the persisted representation of one acceptance round.
// Stage acceptance, final overall acceptance and user final confirmation are
// separate rows distinguished by kind and key and are never stored on the
// stage-gate table. Returned/rejected rounds are retained; resubmission
// allocates the next round linked through previous_acceptance_id.
type AcceptanceRecord struct {
	ID                   string
	Scope                Scope
	Rev                  int64
	SubjectKind          string
	SubjectID            string
	Key                  string
	Name                 string
	Kind                 string
	Round                int
	TemplateID           string
	TemplateVersion      int64
	TemplateRev          int64
	Status               string
	Source               string
	Assignee             string
	Assignees            []string
	Roles                []string
	Criteria             string
	EvidenceRequired     bool
	Proof                Proof
	ReturnTo             string
	Reason               string
	DecidedBy            string
	DecidedAt            *time.Time
	BaselineID           string
	BaselineNo           int64
	PreviousAcceptanceID string
	// RequirementState is observed when the acceptance is requested; stores
	// revalidate it under the requirement row lock and do not persist it.
	RequirementState string
	CreatedByKind    string
	CreatedBy        string
	UpdatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func acceptanceIsPending(status string) bool {
	return status == AcceptanceResultPending
}

func acceptanceDecisionSource(kind string) string {
	switch kind {
	case AcceptanceKindStage:
		return AcceptanceDecisionSourceStage
	case AcceptanceKindFinal:
		return AcceptanceDecisionSourceFinal
	case AcceptanceKindUserFinal:
		return AcceptanceDecisionSourceUserFinal
	default:
		return ""
	}
}

func cloneAcceptanceRecord(rec AcceptanceRecord) AcceptanceRecord {
	rec.Assignees = append([]string(nil), rec.Assignees...)
	rec.Roles = append([]string(nil), rec.Roles...)
	if rec.DecidedAt != nil {
		t := *rec.DecidedAt
		rec.DecidedAt = &t
	}
	return rec
}

func acceptanceActionPermission(kind string) Permission {
	if kind == AcceptanceKindUserFinal {
		return PermAcceptanceUserConfirm
	}
	return PermAcceptanceDecide
}

func acceptanceAssigneeContains(rec AcceptanceRecord, actorID string) bool {
	actor := strings.ToLower(strings.TrimSpace(actorID))
	if actor == "" {
		return false
	}
	for _, user := range rec.Assignees {
		if strings.ToLower(strings.TrimSpace(user)) == actor {
			return true
		}
	}
	return false
}

// AcceptanceDeciderEligible reports whether actorID is a human assignee of the
// pending acceptance round.
func AcceptanceDeciderEligible(rec AcceptanceRecord, actorID string) bool {
	if !acceptanceIsPending(rec.Status) {
		return false
	}
	return acceptanceAssigneeContains(rec, actorID)
}

// ---- API views ----

// AcceptanceView is the API representation of an acceptance record.
type AcceptanceView struct {
	ID                   string               `json:"id"`
	Scope                Scope                `json:"scope"`
	Rev                  int64                `json:"rev"`
	Subject              AcceptanceSubjectRef `json:"subject"`
	Key                  string               `json:"key"`
	Name                 string               `json:"name"`
	Kind                 string               `json:"kind"`
	Round                int                  `json:"round"`
	TemplateID           string               `json:"template_id"`
	TemplateVersion      int64                `json:"template_version"`
	TemplateRev          int64                `json:"template_rev"`
	Status               string               `json:"status"`
	Result               string               `json:"result"`
	State                string               `json:"state"`
	Source               string               `json:"source"`
	FallbackSource       string               `json:"fallback_source"`
	DecisionSource       string               `json:"decision_source"`
	Assignee             string               `json:"assignee,omitempty"`
	Assignees            []string             `json:"assignees"`
	Roles                []string             `json:"roles"`
	Criteria             string               `json:"criteria"`
	EvidenceRequired     bool                 `json:"evidence_required"`
	Proof                *Proof               `json:"proof,omitempty"`
	Reason               string               `json:"reason,omitempty"`
	Opinion              string               `json:"opinion,omitempty"`
	ReturnTo             string               `json:"return_to"`
	ReturnedTo           string               `json:"returned_to,omitempty"`
	DecidedBy            string               `json:"decided_by,omitempty"`
	ActualAcceptor       string               `json:"actual_acceptor,omitempty"`
	DecidedAt            string               `json:"decided_at,omitempty"`
	BaselineID           string               `json:"baseline_id,omitempty"`
	BaselineNo           int64                `json:"baseline_no,omitempty"`
	PreviousAcceptanceID string               `json:"previous_acceptance_id,omitempty"`
	CreatedBy            string               `json:"created_by"`
	UpdatedBy            string               `json:"updated_by"`
	CreatedByKind        string               `json:"created_by_kind"`
	CreatedAt            string               `json:"created_at"`
	UpdatedAt            string               `json:"updated_at"`
}

// AcceptanceDecisionView is the response of POST /acceptances/{id}/decide. It
// repeats the decision outcome, actual human acceptor, round, resolution
// source and fallback source at the top level and carries the updated record.
type AcceptanceDecisionView struct {
	Acceptance           AcceptanceView       `json:"acceptance"`
	ID                   string               `json:"id"`
	Scope                Scope                `json:"scope"`
	Rev                  int64                `json:"rev"`
	AcceptanceID         string               `json:"acceptance_id"`
	Subject              AcceptanceSubjectRef `json:"subject"`
	Key                  string               `json:"key"`
	Name                 string               `json:"name"`
	Kind                 string               `json:"kind"`
	Round                int                  `json:"round"`
	Status               string               `json:"status"`
	Result               string               `json:"result"`
	ActualAcceptor       string               `json:"actual_acceptor"`
	DecidedBy            string               `json:"decided_by"`
	Source               string               `json:"source"`
	FallbackSource       string               `json:"fallback_source"`
	DecisionSource       string               `json:"decision_source"`
	Assignee             string               `json:"assignee,omitempty"`
	Assignees            []string             `json:"assignees"`
	EvidenceRequired     bool                 `json:"evidence_required"`
	ReturnTo             string               `json:"return_to"`
	ReturnedTo           string               `json:"returned_to,omitempty"`
	Reason               string               `json:"reason,omitempty"`
	Opinion              string               `json:"opinion,omitempty"`
	Proof                *Proof               `json:"proof,omitempty"`
	TemplateID           string               `json:"template_id"`
	TemplateVersion      int64                `json:"template_version"`
	TemplateRev          int64                `json:"template_rev"`
	BaselineID           string               `json:"baseline_id,omitempty"`
	BaselineNo           int64                `json:"baseline_no,omitempty"`
	PreviousAcceptanceID string               `json:"previous_acceptance_id,omitempty"`
	EventID              string               `json:"event_id"`
}

func acceptanceReturnedTo(rec AcceptanceRecord) string {
	if rec.Status == AcceptanceResultReturned || rec.Status == AcceptanceResultRejected {
		if rec.ReturnTo != "" {
			return rec.ReturnTo
		}
		return AcceptanceDefaultReturnTo
	}
	return ""
}

// View renders an acceptance record as its API representation.
func (r AcceptanceRecord) View() AcceptanceView {
	assignees := append([]string(nil), r.Assignees...)
	if assignees == nil {
		assignees = []string{}
	}
	roles := append([]string(nil), r.Roles...)
	if roles == nil {
		roles = []string{}
	}
	primary := r.Assignee
	if primary == "" && len(assignees) > 0 {
		primary = assignees[0]
	}
	view := AcceptanceView{
		ID:                   r.ID,
		Scope:                r.Scope,
		Rev:                  r.Rev,
		Subject:              AcceptanceSubjectRef{Kind: r.SubjectKind, ID: r.SubjectID},
		Key:                  r.Key,
		Name:                 r.Name,
		Kind:                 r.Kind,
		Round:                r.Round,
		TemplateID:           r.TemplateID,
		TemplateVersion:      r.TemplateVersion,
		TemplateRev:          r.TemplateRev,
		Status:               r.Status,
		Result:               r.Status,
		State:                r.Status,
		Source:               r.Source,
		FallbackSource:       r.Source,
		DecisionSource:       acceptanceDecisionSource(r.Kind),
		Assignee:             primary,
		Assignees:            assignees,
		Roles:                roles,
		Criteria:             r.Criteria,
		EvidenceRequired:     r.EvidenceRequired,
		Proof:                proofPointer(r.Proof),
		Reason:               r.Reason,
		Opinion:              r.Reason,
		ReturnTo:             r.ReturnTo,
		ReturnedTo:           acceptanceReturnedTo(r),
		DecidedBy:            r.DecidedBy,
		ActualAcceptor:       r.DecidedBy,
		BaselineID:           r.BaselineID,
		BaselineNo:           r.BaselineNo,
		PreviousAcceptanceID: r.PreviousAcceptanceID,
		CreatedBy:            r.CreatedBy,
		UpdatedBy:            r.UpdatedBy,
		CreatedByKind:        r.CreatedByKind,
		CreatedAt:            formatTime(r.CreatedAt),
		UpdatedAt:            formatTime(r.UpdatedAt),
	}
	if r.DecidedAt != nil {
		view.DecidedAt = formatTime(*r.DecidedAt)
	}
	return view
}

// ---- decision planning ----

// AcceptanceDecisionInput is one atomic human acceptance decision command.
type AcceptanceDecisionInput struct {
	TenantID     string
	SubjectID    string
	AcceptanceID string
	ExpectedRev  int64
	ActorID      string
	ActorKind    string
	Result       string
	Reason       string
	Proof        *Proof
	Now          time.Time
}

type acceptanceDecisionPlan struct {
	Status      string
	Reason      string
	Proof       Proof
	DecidedBy   string
	DecidedAt   *time.Time
	ReturnTo    string
	ReturnedTo  string
	EventType   string
	NoticeUsers []string
}

// planAcceptanceDecision validates one human decision against the acceptance
// record and computes the next state without mutating anything. It is shared
// by the HTTP service (pre-validation for audit) and both stores
// (authoritative under lock).
func planAcceptanceDecision(rec AcceptanceRecord, in AcceptanceDecisionInput) (acceptanceDecisionPlan, *Error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if !acceptanceIsPending(rec.Status) {
		return acceptanceDecisionPlan{}, ErrInvalidEdge(fmt.Sprintf("acceptance is already %s", rec.Status))
	}
	actor := strings.ToLower(strings.TrimSpace(in.ActorID))
	if actor == "" {
		return acceptanceDecisionPlan{}, ErrDenied("a human acceptance assignee is required")
	}
	if strings.EqualFold(strings.TrimSpace(in.ActorKind), "agent") {
		return acceptanceDecisionPlan{}, ErrHumanRequired("acceptance decisions require a human principal")
	}
	if !acceptanceAssigneeContains(rec, actor) {
		return acceptanceDecisionPlan{}, ErrDenied("only a designated acceptance assignee may decide")
	}
	result := strings.ToLower(strings.TrimSpace(in.Result))
	switch result {
	case AcceptanceResultPassed, AcceptanceResultReturned, AcceptanceResultRejected:
	default:
		return acceptanceDecisionPlan{}, ErrInvalidField("result", "result must be passed, returned or rejected")
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxAcceptanceReasonBytes {
		return acceptanceDecisionPlan{}, ErrInvalidField("reason", "reason must be at most 4000 characters")
	}
	if (result == AcceptanceResultReturned || result == AcceptanceResultRejected) && reason == "" {
		return acceptanceDecisionPlan{}, ErrInvalidField("reason", "reason is required for returned and rejected")
	}
	var proof Proof
	if in.Proof != nil {
		normalized := normalizeProof(in.Proof)
		if normalized.Type != "" || normalized.Ref != "" || normalized.Note != "" {
			if verr := validateProof(&normalized); verr != nil {
				return acceptanceDecisionPlan{}, verr
			}
			proof = normalized
		}
	}
	effectiveProof := proof
	if strings.TrimSpace(effectiveProof.Type) == "" && strings.TrimSpace(effectiveProof.Ref) == "" && strings.TrimSpace(effectiveProof.Note) == "" {
		effectiveProof = rec.Proof
	}
	if rec.EvidenceRequired && proofPointer(effectiveProof) == nil {
		return acceptanceDecisionPlan{}, ErrEvidenceRequired("evidence is required for this acceptance")
	}
	plan := acceptanceDecisionPlan{
		Status:    result,
		Reason:    reason,
		Proof:     proof,
		DecidedBy: actor,
		ReturnTo:  rec.ReturnTo,
	}
	if plan.ReturnTo == "" {
		plan.ReturnTo = AcceptanceDefaultReturnTo
	}
	if result == AcceptanceResultReturned || result == AcceptanceResultRejected {
		plan.ReturnedTo = plan.ReturnTo
	}
	decided := now
	plan.DecidedAt = &decided
	switch result {
	case AcceptanceResultPassed:
		plan.EventType = "acceptance.passed"
	case AcceptanceResultReturned:
		plan.EventType = "acceptance.returned"
	case AcceptanceResultRejected:
		plan.EventType = "acceptance.rejected"
	}
	if rec.CreatedByKind == "user" && ValidUUID(rec.CreatedBy) {
		plan.NoticeUsers = []string{strings.ToLower(strings.TrimSpace(rec.CreatedBy))}
	}
	return plan, nil
}

// ---- acceptance ordering rules ----

// enabledGateStages lists enabled stage gates in pinned template order.
func enabledGateStages(cfg TemplateConfig) []string {
	stages := make([]string, 0, len(cfg.Gates))
	for _, gate := range cfg.Gates {
		if !gateDefEnabled(gate) {
			continue
		}
		stage := strings.TrimSpace(gate.Stage)
		if stage == "" {
			continue
		}
		stages = append(stages, stage)
	}
	return stages
}

func latestGateRecordsByStage(records []GateRecord) map[string]GateRecord {
	out := make(map[string]GateRecord, len(records))
	for _, rec := range records {
		stage := strings.TrimSpace(rec.Stage)
		if stage == "" {
			continue
		}
		current, ok := out[stage]
		if !ok || rec.Round > current.Round ||
			(rec.Round == current.Round && rec.UpdatedAt.After(current.UpdatedAt)) {
			out[stage] = rec
		}
	}
	return out
}

func latestAcceptanceRecordsByKey(records []AcceptanceRecord) map[string]AcceptanceRecord {
	out := make(map[string]AcceptanceRecord, len(records))
	for _, rec := range records {
		key := strings.TrimSpace(rec.Key)
		if key == "" {
			continue
		}
		current, ok := out[key]
		if !ok || rec.Round > current.Round ||
			(rec.Round == current.Round && rec.UpdatedAt.After(current.UpdatedAt)) {
			out[key] = rec
		}
	}
	return out
}

func configuredFinalAcceptanceDefs(cfg TemplateConfig) []AcceptanceDef {
	out := make([]AcceptanceDef, 0, 1)
	for _, def := range cfg.Acceptances {
		if strings.TrimSpace(def.Kind) == AcceptanceKindFinal && strings.TrimSpace(def.Key) != "" {
			out = append(out, def)
		}
	}
	return out
}

// validateFinalAcceptanceOrder requires every enabled stage gate in the pinned
// template to have an effective passed/exempt latest round before a final
// overall acceptance round can be created or resubmitted. The first stage in
// template order that has not passed is named in the error.
func validateFinalAcceptanceOrder(cfg TemplateConfig, latestGates map[string]GateRecord) *Error {
	for _, stage := range enabledGateStages(cfg) {
		latest, ok := latestGates[stage]
		if !ok || (latest.Status != GateStatusPassed && latest.Status != GateStatusExempt) {
			return ErrInvalidEdge(fmt.Sprintf("stage gate %q has not passed; final acceptance requires all enabled stage gates passed or exempt in order", stage))
		}
	}
	return nil
}

// validateUserFinalAcceptanceOrder requires every configured final overall
// acceptance definition in the pinned template to have a passed latest round
// before user final confirmation can be created or decided.
func validateUserFinalAcceptanceOrder(cfg TemplateConfig, latestAcceptances map[string]AcceptanceRecord) *Error {
	for _, def := range configuredFinalAcceptanceDefs(cfg) {
		key := strings.TrimSpace(def.Key)
		latest, ok := latestAcceptances[key]
		if !ok || latest.Kind != AcceptanceKindFinal || latest.Status != AcceptanceResultPassed {
			return ErrInvalidEdge(fmt.Sprintf("final acceptance %q must pass before user final acceptance", key))
		}
	}
	return nil
}

func acceptanceKindValid(kind string) bool {
	switch strings.TrimSpace(kind) {
	case AcceptanceKindStage, AcceptanceKindFinal, AcceptanceKindUserFinal:
		return true
	default:
		return false
	}
}

// ---- default workflow template ----

// Default template identity and stage/acceptance keys. The default S1-S5 flow
// is configurable like any template: S1 product confirmation, S2 architecture
// confirmation, S3 development confirmation including unit tests, S4 test
// confirmation and S5 final overall acceptance. Unit tests are part of the S3
// evidence and are never a separate stage.
const (
	DefaultWorkflowTemplateType = "requirement"
	DefaultWorkflowTemplateName = "默认需求流程"

	DefaultStageProduct           = "S1"
	DefaultStageArch              = "S2"
	DefaultStageDevelop           = "S3"
	DefaultStageTest              = "S4"
	DefaultFinalAcceptanceKey     = "final_overall_acceptance"
	DefaultUserFinalAcceptanceKey = "user_final_confirmation"

	DefaultRoleProductManager = "product_manager"
	DefaultRoleTechManager    = "tech_manager"
	DefaultRoleDeveloper      = "developer"
	DefaultRoleTester         = "tester"
)

// DefaultWorkflowTemplateConfig returns the built-in S1-S5 workflow template
// configuration. The final overall acceptance has no fixed assignees so the
// resolution fallback chain (requirement owner -> project lead -> requirement
// creator) applies; the user final confirmation is a separate record that can
// only be confirmed by a human through acceptance.user_confirm.
func DefaultWorkflowTemplateConfig() TemplateConfig {
	enabled := true
	sod := true
	allFields := []string{
		"title", "goal", "scope", "acceptance_criteria", "constraints", "priority", "owner", "expected_at",
	}
	cfg := TemplateConfig{
		Fields: []FieldDef{
			{Key: "target", Label: "目标", Type: FieldTypeText},
			{Key: "scope_boundary", Label: "范围边界", Type: FieldTypeTextarea},
		},
		States: []StateDef{
			{Code: TemplateStateDraft, Name: "草稿", Initial: true, EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateClarifying, Name: "澄清中", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateReviewing, Name: "评审中", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateBaselineReview, Name: "待基线确认", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateBaselined, Name: "已确认基线", BaselineConfirmed: true, EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateHandingOver, Name: "交接中", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateInDevelopment, Name: "研发中", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateAccepting, Name: "验收中", EditableFields: allFields, VisibleFields: allFields},
			{Code: TemplateStateDone, Name: "内部完成", EditableFields: []string{}, VisibleFields: allFields},
			{Code: TemplateStateClosed, Name: "已关闭", Terminal: true, EditableFields: []string{}, VisibleFields: allFields},
		},
		Edges: []EdgeDef{
			{From: TemplateStateDraft, To: TemplateStateClarifying, Label: "开始澄清", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateClarifying, To: TemplateStateReviewing, Label: "提交评审", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateReviewing, To: TemplateStateBaselineReview, Label: "评审通过", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateBaselineReview, To: TemplateStateBaselined, Label: "确认基线", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateBaselined, To: TemplateStateHandingOver, Label: "交接研发", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateHandingOver, To: TemplateStateInDevelopment, Label: "开始研发", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateInDevelopment, To: TemplateStateAccepting, Label: "进入验收", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateAccepting, To: TemplateStateDone, Label: "内部完成", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
			{From: TemplateStateDone, To: TemplateStateClosed, Label: "关闭", RequiredFields: []string{"title"}, Defaults: map[string]any{}, EditableFields: allFields},
		},
		Gates: []GateDef{
			{
				Stage: DefaultStageProduct, Name: "产品确认", Enabled: &enabled,
				Roles: []string{DefaultRoleProductManager}, CountersignMode: GateModeAll,
				EvidenceRequired: true, AllowExempt: false, SeparationOfDuties: &sod,
				ReturnTo: GateReturnCurrent,
			},
			{
				Stage: DefaultStageArch, Name: "架构确认", Enabled: &enabled,
				Roles: []string{DefaultRoleTechManager}, CountersignMode: GateModeAll,
				EvidenceRequired: true, AllowExempt: false, SeparationOfDuties: &sod,
				ReturnTo: GateReturnCurrent,
			},
			{
				Stage: DefaultStageDevelop, Name: "开发确认（含单元测试）", Enabled: &enabled,
				Roles: []string{DefaultRoleDeveloper}, CountersignMode: GateModeAll,
				EvidenceRequired: true, AllowExempt: false, SeparationOfDuties: &sod,
				ReturnTo: GateReturnCurrent,
			},
			{
				Stage: DefaultStageTest, Name: "测试确认", Enabled: &enabled,
				Roles: []string{DefaultRoleTester}, CountersignMode: GateModeAll,
				EvidenceRequired: true, AllowExempt: false, SeparationOfDuties: &sod,
				ReturnTo: GateReturnCurrent,
			},
		},
		Acceptances: []AcceptanceDef{
			{
				Key: DefaultFinalAcceptanceKey, Name: "最终整体验收", Kind: AcceptanceKindFinal,
				Criteria: "整体验收标准全部满足且证据齐全。", EvidenceRequired: true,
				ReturnTo: DefaultStageDevelop,
			},
			{
				Key: DefaultUserFinalAcceptanceKey, Name: "用户最终验收", Kind: AcceptanceKindUserFinal,
				Criteria: "用户基于原始验收记录完成最终确认。", EvidenceRequired: false,
				ReturnTo: AcceptanceReturnResubmit,
			},
		},
		StoryStateLinkage: map[string]string{},
	}
	cfg.Normalize()
	return cfg
}

// SeedDefaultWorkflowTemplate creates and activates the default S1-S5 workflow
// template in the given scope when that exact scope has no active requirement
// template. When an active template already exists it is returned unchanged
// with created=false. The caller is expected to hold template administration
// rights for the scope.
func SeedDefaultWorkflowTemplate(ctx context.Context, store TemplateStore, scope Scope, actor string, now time.Time) (TemplateRecord, bool, *Error) {
	if store == nil {
		return TemplateRecord{}, false, ErrInternal()
	}
	if err := scope.Validate(); err != nil {
		return TemplateRecord{}, false, err
	}
	actor = strings.ToLower(strings.TrimSpace(actor))
	if !ValidUUID(actor) {
		return TemplateRecord{}, false, ErrInvalidField("actor", "actor must be a canonical UUID")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	return store.SeedDefaultWorkflowTemplate(ctx, scope, actor, now)
}

// ---- resolution helpers ----

func acceptanceCanonicalUUIDList(field string, raw []string) ([]string, *Error) {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for i, item := range raw {
		value := strings.TrimSpace(item)
		canonical := strings.ToLower(value)
		if value == "" || !ValidUUID(canonical) || value != canonical {
			return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", field, i), "value must be a canonical UUID")
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		out = append(out, canonical)
	}
	return out, nil
}

func acceptanceValidateRoles(raw []string) ([]string, *Error) {
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		role := strings.TrimSpace(item)
		if !configSlugRe.MatchString(role) {
			return nil, ErrInvalidField(fmt.Sprintf("roles[%d]", i), "role must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		out = append(out, role)
	}
	return dedupeStrings(out), nil
}
