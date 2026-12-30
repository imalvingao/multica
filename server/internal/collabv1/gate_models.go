package collabv1

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Stage gate states. A gate row represents one round/attempt for a requirement
// stage: a returned or rejected round is retained and a resubmission creates
// the next round with a newly frozen roster snapshot.
const (
	GateStatusPending         = "pending"
	GateStatusPartiallyPassed = "partially_passed"
	GateStatusPassed          = "passed"
	GateStatusReturned        = "returned"
	GateStatusRejected        = "rejected"
	GateStatusExempt          = "exempt"
	GateStatusPaused          = "paused"
	GateStatusSuperseded      = "superseded"

	GateSourceVotes  = "votes"
	GateSourceExempt = "exempt"

	GateSODOverrideBasis = "stage_gate.separation_of_duties=false"

	GateSubjectRequirement = "requirement"

	GateViewAll       = "all"
	GateViewPending   = "pending"
	GateViewToMe      = "to_me"
	GateViewSubmitted = "submitted"

	GateExemptBasisTemplate = "template_allow_exempt"

	maxGateReasonBytes = 4000
	maxGateBasisBytes  = 2000
)

// GateEvent and GateNotice share the persisted event/notice row shape used by
// the handover slice; events are immutable and written in the same transaction
// as the gate mutation.
type GateEvent = HandoverEvent
type GateNotice = HandoverNotice

// GateSubjectRef identifies the subject object a stage gate record belongs to.
type GateSubjectRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// GateConfigSnapshot is the frozen stage gate configuration copied from the
// requirement's pinned template version when the gate is submitted. Later
// template edits never change an existing gate record's rules or roster.
type GateConfigSnapshot struct {
	Stage              string   `json:"stage"`
	Name               string   `json:"name"`
	Enabled            bool     `json:"enabled"`
	Roles              []string `json:"roles"`
	CountersignMode    string   `json:"countersign_mode"`
	EvidenceRequired   bool     `json:"evidence_required"`
	AllowExempt        bool     `json:"allow_exempt"`
	SeparationOfDuties bool     `json:"separation_of_duties"`
	HandoverRequired   bool     `json:"handover_required"`
	ReturnTo           string   `json:"return_to"`
	StageOrder         []string `json:"stage_order"`
}

// GateRosterRole is one frozen role resolution result.
type GateRosterRole struct {
	Role      string   `json:"role"`
	Users     []string `json:"users"`
	Source    string   `json:"source"`
	Mode      string   `json:"mode"`
	PolicyRev int64    `json:"policy_rev,omitempty"`
}

// GateRoster is the frozen checker roster for one gate round.
type GateRoster struct {
	Roles []GateRosterRole `json:"roles"`
	Users []string         `json:"users"`
}

// GateVoteRecord is one persisted checker decision for a gate round.
type GateVoteRecord struct {
	ID                 string
	GateID             string
	UserID             string
	Role               string
	Round              int
	Result             string
	Reason             string
	Proof              Proof
	SeparationOfDuties bool
	SODOverride        bool
	SODOverrideBasis   string
	Rev                int64
	CreatedBy          string
	UpdatedBy          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// GateRecord is the persisted representation of one stage gate round.
type GateRecord struct {
	ID              string
	Scope           Scope
	Rev             int64
	SubjectKind     string
	SubjectID       string
	Stage           string
	Round           int
	TemplateID      string
	TemplateVersion int64
	TemplateRev     int64
	Status          string
	Source          string
	Basis           string
	CreatedByKind   string
	SubmittedByUser string
	ActualExecutor  string
	// RequirementState is the requirement state observed when the gate was
	// requested; stores revalidate it under the requirement row lock and do
	// not persist it on the gate row.
	RequirementState string
	// ReopenFromID and ReopenFromRev bind an explicit POST /gates/{id}/reopen
	// request to the paused round that was requested. Stores verify, under the
	// requirement row lock, that this is still the latest round for the stage,
	// remains paused, and has the expected revision before allocating a new one.
	ReopenFromID        string
	ReopenFromRev       int64
	Snapshot            GateConfigSnapshot
	Roster              GateRoster
	Proof               Proof
	ReturnTo            string
	ReturnedStage       string
	NextExecutableStage string
	OutcomeReason       string
	DecidedBy           string
	DecidedAt           *time.Time
	PreviousGateID      string
	CreatedBy           string
	UpdatedBy           string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	Votes               []GateVoteRecord
}

func gateIsActive(status string) bool {
	return status == GateStatusPending || status == GateStatusPartiallyPassed
}

func cloneGateRecord(rec GateRecord) GateRecord {
	snapshot := rec.Snapshot
	snapshot.Roles = append([]string(nil), rec.Snapshot.Roles...)
	snapshot.StageOrder = append([]string(nil), rec.Snapshot.StageOrder...)
	rec.Snapshot = snapshot
	roster := rec.Roster
	roster.Users = append([]string(nil), rec.Roster.Users...)
	roster.Roles = make([]GateRosterRole, 0, len(rec.Roster.Roles))
	for _, role := range rec.Roster.Roles {
		cp := role
		cp.Users = append([]string(nil), role.Users...)
		roster.Roles = append(roster.Roles, cp)
	}
	rec.Roster = roster
	if rec.DecidedAt != nil {
		t := *rec.DecidedAt
		rec.DecidedAt = &t
	}
	votes := make([]GateVoteRecord, len(rec.Votes))
	copy(votes, rec.Votes)
	rec.Votes = votes
	return rec
}

func normalizeGateRoster(roster GateRoster) GateRoster {
	out := GateRoster{Roles: make([]GateRosterRole, 0, len(roster.Roles)), Users: []string{}}
	seenUsers := map[string]bool{}
	for _, role := range roster.Roles {
		cp := GateRosterRole{
			Role:      strings.ToLower(strings.TrimSpace(role.Role)),
			Users:     []string{},
			Source:    strings.TrimSpace(role.Source),
			Mode:      strings.ToLower(strings.TrimSpace(role.Mode)),
			PolicyRev: role.PolicyRev,
		}
		seenRoleUsers := map[string]bool{}
		for _, raw := range role.Users {
			user := strings.ToLower(strings.TrimSpace(raw))
			if user == "" || seenRoleUsers[user] {
				continue
			}
			seenRoleUsers[user] = true
			cp.Users = append(cp.Users, user)
			if !seenUsers[user] {
				seenUsers[user] = true
				out.Users = append(out.Users, user)
			}
		}
		if len(cp.Users) > 0 {
			out.Roles = append(out.Roles, cp)
		}
	}
	return out
}

func gateVoteRole(roster GateRoster, userID string) string {
	user := strings.ToLower(strings.TrimSpace(userID))
	roles := make([]string, 0, 2)
	for _, role := range roster.Roles {
		for _, u := range role.Users {
			if strings.ToLower(strings.TrimSpace(u)) == user {
				roles = append(roles, role.Role)
				break
			}
		}
	}
	return strings.Join(roles, ",")
}

func gateCheckerVoted(votes []GateVoteRecord, userID string) bool {
	user := strings.ToLower(strings.TrimSpace(userID))
	for _, vote := range votes {
		if strings.ToLower(strings.TrimSpace(vote.UserID)) == user {
			return true
		}
	}
	return false
}

func gateCheckerPassed(votes []GateVoteRecord, userID string) bool {
	user := strings.ToLower(strings.TrimSpace(userID))
	for _, vote := range votes {
		if strings.ToLower(strings.TrimSpace(vote.UserID)) == user && vote.Result == GateVotePass {
			return true
		}
	}
	return false
}

func gateRoleNextUnvoted(role GateRosterRole, votes []GateVoteRecord) string {
	for _, user := range role.Users {
		if !gateCheckerVoted(votes, user) {
			return strings.ToLower(strings.TrimSpace(user))
		}
	}
	return ""
}

// gateRoleGroupSatisfied applies countersign_mode inside one role group.
func gateRoleGroupSatisfied(role GateRosterRole, mode string, votes []GateVoteRecord) bool {
	if len(role.Users) == 0 {
		return false
	}
	switch mode {
	case GateModeAny:
		for _, user := range role.Users {
			if gateCheckerPassed(votes, user) {
				return true
			}
		}
		return false
	case GateModeSequential:
		for _, user := range role.Users {
			if !gateCheckerPassed(votes, user) {
				return false
			}
		}
		return true
	default: // all
		for _, user := range role.Users {
			if !gateCheckerPassed(votes, user) {
				return false
			}
		}
		return true
	}
}

// gateCountersignSatisfied requires every configured role group to be
// satisfied according to countersign_mode within each group.
func gateCountersignSatisfied(roster GateRoster, mode string, votes []GateVoteRecord) bool {
	if len(roster.Roles) == 0 {
		return false
	}
	for _, role := range roster.Roles {
		if !gateRoleGroupSatisfied(role, mode, votes) {
			return false
		}
	}
	return true
}

// gateExecutorID returns the recorded actual human executor used for
// separation of duties. Human submissions persist their submitter in
// actual_executor_user_id; pure agent submissions without a recorded executor
// and manual reopens preserving an empty executor have no SoD executor subject.
// CreatedBy is attribution only and must not be inferred as the executor: on a
// reopened round it identifies the reopening operator, not the executor.
func gateExecutorID(rec GateRecord) string {
	if exec := strings.ToLower(strings.TrimSpace(rec.ActualExecutor)); ValidUUID(exec) {
		return exec
	}
	return ""
}

func gateSODConflictError() *Error {
	return ErrInvalidEdge("检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任")
}

func gateRoleContains(role GateRosterRole, userID string) bool {
	user := strings.ToLower(strings.TrimSpace(userID))
	for _, u := range role.Users {
		if strings.ToLower(strings.TrimSpace(u)) == user {
			return true
		}
	}
	return false
}

// gateCheckerSequentialReady reports whether actor is the next expected voter
// in every sequential role group they belong to.
func gateCheckerSequentialReady(roster GateRoster, mode, actor string, votes []GateVoteRecord) bool {
	if mode != GateModeSequential {
		return true
	}
	actor = strings.ToLower(strings.TrimSpace(actor))
	member := false
	for _, role := range roster.Roles {
		if !gateRoleContains(role, actor) {
			continue
		}
		member = true
		if gateRoleNextUnvoted(role, votes) != actor {
			return false
		}
	}
	return member
}

// gateRosterSatisfiable checks at submit time that the required countersign
// can actually be completed under separation of duties. A role group whose
// only eligible checker is the executor (or an all/sequential group that
// includes the executor) is rejected instead of silently producing a stuck
// pending gate.
func gateRosterSatisfiable(snapshot GateConfigSnapshot, roster GateRoster, executor string) *Error {
	if snapshot.SeparationOfDuties {
		execID := strings.ToLower(strings.TrimSpace(executor))
		if execID != "" {
			for _, role := range roster.Roles {
				eligible := 0
				containsExec := false
				for _, raw := range role.Users {
					u := strings.ToLower(strings.TrimSpace(raw))
					if u == "" {
						continue
					}
					if u == execID {
						containsExec = true
						continue
					}
					eligible++
				}
				switch snapshot.CountersignMode {
				case GateModeAny:
					if eligible == 0 {
						return gateSODConflictError()
					}
				default: // all, sequential
					if containsExec || eligible == 0 {
						return gateSODConflictError()
					}
				}
			}
		}
	}
	// Joint sequential ordering is independent of separation of duties: even
	// when self-approval is permitted, a cycle across role groups cannot start.
	if snapshot.CountersignMode == GateModeSequential {
		indegree := map[string]int{}
		adj := map[string][]string{}
		for _, role := range roster.Roles {
			for _, raw := range role.Users {
				u := strings.ToLower(strings.TrimSpace(raw))
				if u != "" {
					if _, ok := indegree[u]; !ok {
						indegree[u] = 0
					}
				}
			}
			for i := 0; i+1 < len(role.Users); i++ {
				a := strings.ToLower(strings.TrimSpace(role.Users[i]))
				b := strings.ToLower(strings.TrimSpace(role.Users[i+1]))
				if a == "" || b == "" || a == b {
					continue
				}
				adj[a] = append(adj[a], b)
				indegree[b]++
			}
		}
		queue := make([]string, 0, len(indegree))
		for u, deg := range indegree {
			if deg == 0 {
				queue = append(queue, u)
			}
		}
		processed := 0
		for len(queue) > 0 {
			u := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			processed++
			for _, next := range adj[u] {
				indegree[next]--
				if indegree[next] == 0 {
					queue = append(queue, next)
				}
			}
		}
		if processed < len(indegree) {
			return ErrInvalidEdge("stage gate sequential role order is not jointly satisfiable")
		}
	}
	return nil
}

func gateSnapshotFromConfig(gate GateDef, cfg TemplateConfig) GateConfigSnapshot {
	stageOrder := make([]string, 0, len(cfg.Gates))
	for _, g := range cfg.Gates {
		enabled := g.Enabled == nil || *g.Enabled
		if !enabled {
			continue
		}
		stage := strings.TrimSpace(g.Stage)
		if stage != "" {
			stageOrder = append(stageOrder, stage)
		}
	}
	mode := strings.TrimSpace(gate.CountersignMode)
	if mode == "" {
		mode = GateModeAll
	}
	returnTo := strings.TrimSpace(gate.ReturnTo)
	if returnTo == "" {
		returnTo = GateReturnCurrent
	}
	enabled := gate.Enabled == nil || *gate.Enabled
	sod := gate.SeparationOfDuties == nil || *gate.SeparationOfDuties
	return GateConfigSnapshot{
		Stage:              strings.TrimSpace(gate.Stage),
		Name:               strings.TrimSpace(gate.Name),
		Enabled:            enabled,
		Roles:              dedupeStrings(gate.Roles),
		CountersignMode:    mode,
		EvidenceRequired:   gate.EvidenceRequired,
		AllowExempt:        gate.AllowExempt,
		SeparationOfDuties: sod,
		HandoverRequired:   gate.HandoverRequired,
		ReturnTo:           returnTo,
		StageOrder:         stageOrder,
	}
}

// gateNextExecutableStage derives the next executable stage key for a gate
// state from the frozen stage order. Stages are the template's enabled gate
// stages in template order; "previous" returns the preceding enabled stage, or
// the current stage when none exists.
func gateNextExecutableStage(snapshot GateConfigSnapshot, status, returnTo string) string {
	current := snapshot.Stage
	idx := -1
	for i, stage := range snapshot.StageOrder {
		if stage == current {
			idx = i
			break
		}
	}
	switch status {
	case GateStatusPassed, GateStatusExempt:
		if idx >= 0 && idx+1 < len(snapshot.StageOrder) {
			return snapshot.StageOrder[idx+1]
		}
		return ""
	case GateStatusReturned:
		if returnTo == GateReturnPrevious && idx > 0 {
			return snapshot.StageOrder[idx-1]
		}
		return current
	case GateStatusRejected:
		return current
	default:
		return current
	}
}

// gateSupersededStages lists stages whose effective passed/exempt rounds are
// invalidated when a gate returns to an earlier enabled stage. The returning
// current stage is handled as returned, and stages before the return target
// remain effective.
func gateSupersededStages(snapshot GateConfigSnapshot, returnedStage, currentStage string) []string {
	if returnedStage == "" || returnedStage == currentStage {
		return nil
	}
	start := -1
	for i, stage := range snapshot.StageOrder {
		if stage == returnedStage {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	out := make([]string, 0, len(snapshot.StageOrder)-start)
	for _, stage := range snapshot.StageOrder[start:] {
		if stage != currentStage {
			out = append(out, stage)
		}
	}
	return out
}

// gateValidateSubmitOrder enforces the pinned stage order and allocates the
// next round for a stage when its latest round is returned, rejected, paused
// or superseded. Earlier enabled stages must have an effective passed/exempt
// latest round. A paused latest round can only be advanced through an explicit
// reopen bound to that exact round ID, revision, and paused state.
func gateValidateSubmitOrder(snapshot GateConfigSnapshot, stage string, byStage map[string]GateRecord, reopenFromID string, reopenFromRev int64) (int, string, *Error) {
	stage = strings.TrimSpace(stage)
	if !snapshot.Enabled || stage == "" || stage != strings.TrimSpace(snapshot.Stage) {
		return 0, "", ErrInvalidEdge(fmt.Sprintf("stage gate %q is not enabled in the pinned template", stage))
	}
	found := false
	for _, candidate := range snapshot.StageOrder {
		if candidate == stage {
			found = true
			break
		}
		latest, ok := byStage[candidate]
		if !ok || (latest.Status != GateStatusPassed && latest.Status != GateStatusExempt) {
			return 0, "", ErrInvalidEdge(fmt.Sprintf("prior stage gate %q has not passed; 前序阶段尚未通过", candidate))
		}
	}
	if !found {
		return 0, "", ErrInvalidEdge(fmt.Sprintf("stage gate %q is not in the pinned stage order", stage))
	}
	latest, ok := byStage[stage]
	reopenFromID = strings.TrimSpace(reopenFromID)
	if reopenFromID != "" {
		if !ok || latest.ID != reopenFromID {
			return 0, "", ErrInvalidEdge("stage gate to reopen is no longer the latest round")
		}
		if latest.Status != GateStatusPaused {
			return 0, "", ErrInvalidEdge("only the latest paused stage gate can be reopened as a new round")
		}
		if reopenFromRev <= 0 || latest.Rev != reopenFromRev {
			return 0, "", ErrRevConflict("")
		}
		return latest.Round + 1, latest.ID, nil
	}
	if !ok {
		return 1, "", nil
	}
	if gateIsActive(latest.Status) {
		return 0, "", ErrInvalidEdge("stage gate already has an in-flight check")
	}
	if latest.Status == GateStatusPassed || latest.Status == GateStatusExempt {
		return 0, "", ErrInvalidEdge("stage gate has already passed")
	}
	if latest.Status == GateStatusPaused {
		return 0, "", ErrInvalidEdge("stage gate is paused after checker eligibility changed; reopen a new round")
	}
	return latest.Round + 1, latest.ID, nil
}

func findGateDef(cfg TemplateConfig, stage string) *GateDef {
	target := strings.TrimSpace(stage)
	for i := range cfg.Gates {
		if strings.TrimSpace(cfg.Gates[i].Stage) == target {
			cp := cfg.Gates[i]
			return &cp
		}
	}
	return nil
}

func gateDefEnabled(g GateDef) bool {
	return g.Enabled == nil || *g.Enabled
}

// ---- API views ----

// GateView is the API representation of a stage gate record.
type GateView struct {
	ID                  string             `json:"id"`
	Scope               Scope              `json:"scope"`
	Rev                 int64              `json:"rev"`
	Subject             GateSubjectRef     `json:"subject"`
	Stage               string             `json:"stage"`
	Name                string             `json:"name"`
	Round               int                `json:"round"`
	TemplateID          string             `json:"template_id"`
	TemplateVersion     int64              `json:"template_version"`
	TemplateRev         int64              `json:"template_rev"`
	Status              string             `json:"status"`
	Source              string             `json:"source"`
	Basis               string             `json:"basis,omitempty"`
	Exempt              bool               `json:"exempt"`
	Config              GateConfigSnapshot `json:"config"`
	Roster              []GateRosterRole   `json:"roster"`
	Checkers            []string           `json:"checkers"`
	Votes               []GateVoteView     `json:"votes"`
	Proof               *Proof             `json:"proof,omitempty"`
	SubmittedBy         string             `json:"submitted_by"`
	SubmittedByKind     string             `json:"submitted_by_kind"`
	SubmittedByUser     string             `json:"submitted_by_user,omitempty"`
	ActualExecutor      string             `json:"actual_executor_user_id,omitempty"`
	ReturnTo            string             `json:"return_to,omitempty"`
	ReturnedStage       string             `json:"returned_stage,omitempty"`
	NextExecutableStage string             `json:"next_executable_stage"`
	OutcomeReason       string             `json:"outcome_reason,omitempty"`
	PreviousGateID      string             `json:"previous_gate_id,omitempty"`
	DecidedBy           string             `json:"decided_by,omitempty"`
	DecidedAt           string             `json:"decided_at,omitempty"`
	CreatedBy           string             `json:"created_by"`
	UpdatedBy           string             `json:"updated_by"`
	CreatedAt           string             `json:"created_at"`
	UpdatedAt           string             `json:"updated_at"`
}

// GateVoteView exposes one checker vote. ActualChecker is the human principal
// who cast the vote; it is recorded verbatim even when an explicit
// separation-of-duties override allowed the same person as the executor.
type GateVoteView struct {
	ID                 string `json:"id"`
	GateID             string `json:"gate_id"`
	UserID             string `json:"user_id"`
	ActualChecker      string `json:"actual_checker"`
	Role               string `json:"role,omitempty"`
	Round              int    `json:"round"`
	Result             string `json:"result"`
	Reason             string `json:"reason,omitempty"`
	Proof              *Proof `json:"proof,omitempty"`
	SeparationOfDuties bool   `json:"separation_of_duties"`
	SODOverride        bool   `json:"separation_of_duties_override"`
	SODOverrideBasis   string `json:"separation_of_duties_override_basis,omitempty"`
	VotedAt            string `json:"voted_at"`
}

// GateDecisionView is the response of POST /gates/{id}/vote. It repeats the
// contract-required result, actual human actor, round, source, and next
// executable stage at the top level and carries the updated gate record.
type GateDecisionView struct {
	Gate                GateView     `json:"gate"`
	ID                  string       `json:"id"`
	Scope               Scope        `json:"scope"`
	Rev                 int64        `json:"rev"`
	GateID              string       `json:"gate_id"`
	Stage               string       `json:"stage"`
	Round               int          `json:"round"`
	Result              string       `json:"result"`
	Status              string       `json:"status"`
	ActualChecker       string       `json:"actual_checker"`
	Source              string       `json:"source"`
	NextExecutableStage string       `json:"next_executable_stage"`
	ReturnTo            string       `json:"return_to,omitempty"`
	ReturnedStage       string       `json:"returned_stage,omitempty"`
	Reason              string       `json:"reason,omitempty"`
	Proof               *Proof       `json:"proof,omitempty"`
	SeparationOfDuties  bool         `json:"separation_of_duties"`
	SODOverride         bool         `json:"separation_of_duties_override"`
	Vote                GateVoteView `json:"vote"`
	SupersededGateIDs   []string     `json:"superseded_gate_ids,omitempty"`
	EventID             string       `json:"event_id"`
}

func proofPointer(p Proof) *Proof {
	if strings.TrimSpace(p.Type) == "" && strings.TrimSpace(p.Ref) == "" && strings.TrimSpace(p.Note) == "" {
		return nil
	}
	cp := p
	return &cp
}

func gateVoteView(v GateVoteRecord) GateVoteView {
	return GateVoteView{
		ID:                 v.ID,
		GateID:             v.GateID,
		UserID:             v.UserID,
		ActualChecker:      v.UserID,
		Role:               v.Role,
		Round:              v.Round,
		Result:             v.Result,
		Reason:             v.Reason,
		Proof:              proofPointer(v.Proof),
		SeparationOfDuties: v.SeparationOfDuties,
		SODOverride:        v.SODOverride,
		SODOverrideBasis:   v.SODOverrideBasis,
		VotedAt:            formatTime(v.CreatedAt),
	}
}

// View renders a gate record as its API representation.
func (r GateRecord) View() GateView {
	roles := make([]GateRosterRole, 0, len(r.Roster.Roles))
	for _, role := range r.Roster.Roles {
		cp := role
		cp.Users = append([]string(nil), role.Users...)
		roles = append(roles, cp)
	}
	checkers := append([]string(nil), r.Roster.Users...)
	if checkers == nil {
		checkers = []string{}
	}
	votes := make([]GateVoteView, 0, len(r.Votes))
	for _, v := range r.Votes {
		votes = append(votes, gateVoteView(v))
	}
	snapshot := r.Snapshot
	snapshot.Roles = append([]string(nil), r.Snapshot.Roles...)
	snapshot.StageOrder = append([]string(nil), r.Snapshot.StageOrder...)
	view := GateView{
		ID:                  r.ID,
		Scope:               r.Scope,
		Rev:                 r.Rev,
		Subject:             GateSubjectRef{Kind: r.SubjectKind, ID: r.SubjectID},
		Stage:               r.Stage,
		Name:                snapshot.Name,
		Round:               r.Round,
		TemplateID:          r.TemplateID,
		TemplateVersion:     r.TemplateVersion,
		TemplateRev:         r.TemplateRev,
		Status:              r.Status,
		Source:              r.Source,
		Basis:               r.Basis,
		Exempt:              r.Status == GateStatusExempt || r.Source == GateSourceExempt,
		Config:              snapshot,
		Roster:              roles,
		Checkers:            checkers,
		Votes:               votes,
		Proof:               proofPointer(r.Proof),
		SubmittedBy:         r.CreatedBy,
		SubmittedByKind:     r.CreatedByKind,
		SubmittedByUser:     r.SubmittedByUser,
		ActualExecutor:      r.ActualExecutor,
		ReturnTo:            r.ReturnTo,
		ReturnedStage:       r.ReturnedStage,
		NextExecutableStage: r.NextExecutableStage,
		OutcomeReason:       r.OutcomeReason,
		PreviousGateID:      r.PreviousGateID,
		DecidedBy:           r.DecidedBy,
		CreatedBy:           r.CreatedBy,
		UpdatedBy:           r.UpdatedBy,
		CreatedAt:           formatTime(r.CreatedAt),
		UpdatedAt:           formatTime(r.UpdatedAt),
	}
	if r.DecidedAt != nil {
		view.DecidedAt = formatTime(*r.DecidedAt)
	}
	return view
}

// GateCheckerEligible reports whether actorID may cast a vote on an active
// gate record under the frozen roster, role-group countersign ordering rules,
// and separation of duties.
func GateCheckerEligible(rec GateRecord, actorID string) bool {
	if !gateIsActive(rec.Status) {
		return false
	}
	actor := strings.ToLower(strings.TrimSpace(actorID))
	if actor == "" {
		return false
	}
	if rec.Snapshot.SeparationOfDuties && actor == gateExecutorID(rec) {
		return false
	}
	inRoster := false
	for _, role := range rec.Roster.Roles {
		if gateRoleContains(role, actor) {
			inRoster = true
			break
		}
	}
	if !inRoster || gateCheckerVoted(rec.Votes, actor) {
		return false
	}
	if !gateCheckerSequentialReady(rec.Roster, rec.Snapshot.CountersignMode, actor, rec.Votes) {
		return false
	}
	return true
}

// ---- vote planning ----

// GateVoteInput is one atomic checker decision command.
type GateVoteInput struct {
	TenantID    string
	SubjectID   string
	GateID      string
	ExpectedRev int64
	ActorID     string
	ActorKind   string
	Result      string
	Reason      string
	ReturnTo    string
	Proof       *Proof
	Now         time.Time
}

type gateVotePlan struct {
	Vote              GateVoteRecord
	SupersededGateIDs []string
	Status            string
	ReturnTo          string
	ReturnedStage     string
	OutcomeReason     string
	DecidedBy         string
	DecidedAt         *time.Time
	EventType         string
	NoticeUsers       []string
}

// planGateVote validates one vote against the frozen gate snapshot and roster
// and computes the next gate state without mutating anything. It is shared by
// the HTTP service (pre-validation) and both stores (authoritative under lock).
func planGateVote(rec GateRecord, in GateVoteInput) (gateVotePlan, *Error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if !gateIsActive(rec.Status) {
		return gateVotePlan{}, ErrInvalidEdge(fmt.Sprintf("stage gate is already %s", rec.Status))
	}
	actor := strings.ToLower(strings.TrimSpace(in.ActorID))
	if actor == "" {
		return gateVotePlan{}, ErrDenied("a human checker is required")
	}
	if strings.EqualFold(strings.TrimSpace(in.ActorKind), "agent") {
		return gateVotePlan{}, ErrHumanRequired("stage gate checks require a human principal")
	}
	result := strings.ToLower(strings.TrimSpace(in.Result))
	switch result {
	case GateVotePass, GateVoteReturn, GateVoteReject:
	default:
		return gateVotePlan{}, ErrInvalidField("result", "result must be pass, return or reject")
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxGateReasonBytes {
		return gateVotePlan{}, ErrInvalidField("reason", "reason must be at most 4000 characters")
	}
	if (result == GateVoteReturn || result == GateVoteReject) && reason == "" {
		return gateVotePlan{}, ErrInvalidField("reason", "reason is required for return and reject")
	}
	var proof Proof
	if in.Proof != nil {
		normalized := normalizeProof(in.Proof)
		if normalized.Type != "" || normalized.Ref != "" || normalized.Note != "" {
			if verr := validateProof(&normalized); verr != nil {
				return gateVotePlan{}, verr
			}
		}
		proof = normalized
	}

	inRoster := false
	for _, role := range rec.Roster.Roles {
		if gateRoleContains(role, actor) {
			inRoster = true
			break
		}
	}
	if !inRoster {
		return gateVotePlan{}, ErrDenied("only a checker in the frozen stage gate roster may vote")
	}
	if gateCheckerVoted(rec.Votes, actor) {
		return gateVotePlan{}, ErrInvalidEdge("checker has already voted in this round")
	}
	if !gateCheckerSequentialReady(rec.Roster, rec.Snapshot.CountersignMode, actor, rec.Votes) {
		return gateVotePlan{}, ErrDenied("checkers must vote in the frozen sequential order")
	}

	sameAsExecutor := gateExecutorID(rec) != "" && actor == gateExecutorID(rec)
	if sameAsExecutor && rec.Snapshot.SeparationOfDuties {
		return gateVotePlan{}, ErrDenied("separation of duties prohibits the executor from checking their own stage gate")
	}
	sodOverride := sameAsExecutor && !rec.Snapshot.SeparationOfDuties
	if sodOverride && reason == "" {
		return gateVotePlan{}, ErrInvalidField("reason", "reason is required when separation_of_duties override is used")
	}

	returnTo := ""
	if result == GateVoteReturn {
		raw := strings.ToLower(strings.TrimSpace(in.ReturnTo))
		if raw == "" {
			raw = rec.Snapshot.ReturnTo
		}
		if raw == "" {
			raw = GateReturnCurrent
		}
		if raw != GateReturnCurrent && raw != GateReturnPrevious {
			return gateVotePlan{}, ErrInvalidField("return_to", "return_to must be current or previous")
		}
		if raw == GateReturnPrevious && rec.Snapshot.ReturnTo != GateReturnPrevious {
			return gateVotePlan{}, ErrInvalidEdge("return_to=previous is not allowed by the stage gate configuration")
		}
		returnTo = raw
	} else if raw := strings.ToLower(strings.TrimSpace(in.ReturnTo)); raw != "" && raw != GateReturnCurrent && raw != GateReturnPrevious {
		return gateVotePlan{}, ErrInvalidField("return_to", "return_to must be current or previous")
	}

	vote := GateVoteRecord{
		ID:                 uuid.NewString(),
		GateID:             rec.ID,
		UserID:             actor,
		Role:               gateVoteRole(rec.Roster, actor),
		Round:              rec.Round,
		Result:             result,
		Reason:             reason,
		Proof:              proof,
		SeparationOfDuties: rec.Snapshot.SeparationOfDuties,
		SODOverride:        sodOverride,
		Rev:                1,
		CreatedBy:          actor,
		UpdatedBy:          actor,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if sodOverride {
		vote.SODOverrideBasis = GateSODOverrideBasis
	}
	votes := append(append([]GateVoteRecord(nil), rec.Votes...), vote)
	plan := gateVotePlan{Vote: vote, Status: rec.Status, ReturnTo: rec.ReturnTo, ReturnedStage: rec.ReturnedStage}
	switch result {
	case GateVoteReturn:
		plan.Status = GateStatusReturned
		plan.ReturnTo = returnTo
		plan.ReturnedStage = gateNextExecutableStage(rec.Snapshot, GateStatusReturned, returnTo)
		plan.OutcomeReason = reason
		plan.DecidedBy = actor
		decided := now
		plan.DecidedAt = &decided
		plan.EventType = "gate.returned"
	case GateVoteReject:
		plan.Status = GateStatusRejected
		plan.OutcomeReason = reason
		plan.DecidedBy = actor
		decided := now
		plan.DecidedAt = &decided
		plan.EventType = "gate.rejected"
	case GateVotePass:
		passed := gateCountersignSatisfied(rec.Roster, rec.Snapshot.CountersignMode, votes)
		if passed {
			plan.Status = GateStatusPassed
			plan.DecidedBy = actor
			decided := now
			plan.DecidedAt = &decided
			plan.EventType = "gate.passed"
		} else {
			plan.Status = GateStatusPartiallyPassed
			plan.EventType = "gate.partially_passed"
		}
	}
	if plan.DecidedBy != "" {
		if ValidUUID(rec.SubmittedByUser) {
			plan.NoticeUsers = []string{rec.SubmittedByUser}
		}
	}
	return plan, nil
}
