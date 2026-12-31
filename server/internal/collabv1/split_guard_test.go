package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type splitIssueGuardStub struct {
	calls     int
	projectID string
	err       *Error
}

func (s *splitIssueGuardStub) AuthorizeIssueTarget(_ context.Context, _ Identity, _ SplitResolvedSource, projectID string) *Error {
	s.calls++
	s.projectID = projectID
	return s.err
}

func splitStringPtr(v string) *string { return &v }

func splitRequireGuardError(t *testing.T, err *Error, status int, code, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("guard returned nil, want %d %s", status, code)
	}
	if err.Status != status || err.Code != code {
		t.Fatalf("guard error = %d %s field=%q message=%q, want %d %s field=%q", err.Status, err.Code, err.Field, err.Message, status, code, field)
	}
	if field != "" && err.Field != field {
		t.Fatalf("error field = %q, want %q (%+v)", err.Field, field, err)
	}
}

func splitRequireDeniedAudit(t *testing.T, f *splitFixture, index int, action string, actorID, reason string) AuditRecord {
	t.Helper()
	records := f.audit.Records()
	if len(records) == 0 {
		t.Fatalf("no audit records; want denied record action=%s reason=%s", action, reason)
	}
	if index < 0 {
		index = len(records) + index
	}
	if index < 0 || index >= len(records) {
		t.Fatalf("audit index %d out of range (records=%d)", index, len(records))
	}
	rec := records[index]
	if rec.Result != "denied" {
		t.Fatalf("audit result = %q, want denied: %+v", rec.Result, rec)
	}
	if action != "" && rec.Action != action {
		t.Fatalf("audit action = %q, want %q: %+v", rec.Action, action, rec)
	}
	if actorID != "" && rec.ActorID != actorID {
		t.Fatalf("audit actor = %q, want %q: %+v", rec.ActorID, actorID, rec)
	}
	if reason != "" && rec.ReasonCode != reason {
		t.Fatalf("audit reason = %q, want %q: %+v", rec.ReasonCode, reason, rec)
	}
	if rec.RequestID == "" {
		t.Errorf("audit record missing request/trace id: %+v", rec)
	}
	return rec
}

func splitAssertNoLeak(t *testing.T, label, text string, identifiers ...string) {
	t.Helper()
	for _, id := range identifiers {
		if id != "" && strings.Contains(text, id) {
			t.Fatalf("%s leaked identifier %q: %s", label, id, text)
		}
	}
}

func TestSplitGuardAuthorizeWriteCounterexamples(t *testing.T) {
	t.Run("guest has no write access and denial is audited", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("guest write", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.guestA), SplitWriteInput{
			Source:    src,
			Steps:     []SplitStep{{Kind: SplitKindEpic}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.guestA, CodeDenied)
		if rec.TenantID != f.tenantA || rec.Metadata["operation"] != "create" {
			t.Fatalf("guest audit = %+v", rec)
		}
		// No target object is created or reported as authorized.
		if rec.TargetID != "" {
			t.Fatalf("guest denial audit carries target id: %+v", rec)
		}
	})

	t.Run("cross-tenant caller gets hidden 404 and desensitized audit", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("other tenant write", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		outsider := f.humanInTenant(f.tenantB, f.outsiderB)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, outsider, SplitWriteInput{
			Source:    src,
			Steps:     []SplitStep{{Kind: SplitKindEpic}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusNotFound, CodeNotFound, "")
		splitAssertNoLeak(t, "cross-tenant response", err.Message, f.tenantA, f.wsA1, f.projA, req.ID, src.ID)
		rec := splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.outsiderB, CodeNotFound)
		if rec.TenantID != f.tenantB || rec.TargetID != "" || rec.Metadata["cross_tenant"] != true {
			t.Fatalf("cross-tenant audit = %+v", rec)
		}
		serialized := fmt.Sprintf("%+v", rec)
		splitAssertNoLeak(t, "cross-tenant audit", serialized, f.tenantA, f.wsA1, f.projA, req.ID)
		for _, r := range f.audit.Records() {
			if r.TenantID == f.tenantA || r.WorkspaceID == f.wsA1 || r.ProjectID == f.projA {
				t.Fatalf("cross-tenant audit wrote foreign scope: %+v", r)
			}
		}

		// The options loader miss also hides the foreign source id.
		f.audit.Reset()
		_, optErr := f.svc.Options(f.ctx, outsider, SplitSourceRequirement, req.ID, Scope{})
		splitRequireGuardError(t, optErr, http.StatusNotFound, CodeNotFound, "")
		splitAssertNoLeak(t, "cross-tenant options", optErr.Message, f.tenantA, f.wsA1, f.projA, req.ID)
		miss := splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.outsiderB, CodeNotFound)
		if miss.TenantID != f.tenantB || miss.TargetID != "" {
			t.Fatalf("loader miss audit = %+v", miss)
		}
		splitAssertNoLeak(t, "loader miss audit", fmt.Sprintf("%+v", miss), f.tenantA, f.wsA1, f.projA, req.ID)
	})

	t.Run("cross-project hidden source has no write and reveals no object", func(t *testing.T) {
		f := newSplitFixture(t)
		privateScope := Scope{Kind: ScopeKindProject, TenantID: f.tenantA, WorkspaceID: f.wsA1, ProjectID: f.projPriv}
		req := f.seedRequirementScoped(privateScope, "private project requirement", f.template, TemplateStateInDevelopment, nil)
		f.passReview(req)
		f.confirmBaseline(req)
		fresh, getErr := f.reqs.GetByID(f.ctx, req.ID)
		if getErr != nil {
			t.Fatalf("reload requirement: %+v", getErr)
		}
		src := f.resolve(SplitSourceRequirement, fresh.ID)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:    src,
			Steps:     []SplitStep{{Kind: SplitKindEpic}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusNotFound, CodeNotFound, "")
		splitAssertNoLeak(t, "cross-project response", err.Message, f.projPriv, fresh.ID)
		rec := splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.memberA, CodeNotFound)
		if rec.TenantID != f.tenantA || rec.TargetID != "" || rec.ProjectID != "" {
			t.Fatalf("cross-project audit = %+v", rec)
		}
		splitAssertNoLeak(t, "cross-project audit", fmt.Sprintf("%+v", rec), f.projPriv, fresh.ID)

		f.audit.Reset()
		_, optErr := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, fresh.ID, Scope{})
		splitRequireGuardError(t, optErr, http.StatusNotFound, CodeNotFound, "")
		splitAssertNoLeak(t, "cross-project options", optErr.Message, f.projPriv, fresh.ID)
		miss := splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.memberA, CodeNotFound)
		if miss.TargetID != "" {
			t.Fatalf("options hidden audit = %+v", miss)
		}
		splitAssertNoLeak(t, "cross-project options audit", fmt.Sprintf("%+v", miss), f.projPriv, fresh.ID)
	})

	t.Run("cross-tenant requested scope is rejected without leaking", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("requested scope", nil)
		f.audit.Reset()
		_, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{Kind: ScopeKindTenant, TenantID: f.tenantB})
		splitRequireGuardError(t, err, http.StatusNotFound, CodeNotFound, "")
		splitAssertNoLeak(t, "requested scope error", err.Message, f.tenantB, req.ID)
		rec := splitRequireDeniedAudit(t, f, -1, "", f.memberA, CodeNotFound)
		if rec.TenantID != f.tenantA {
			t.Fatalf("requested scope audit tenant = %+v", rec)
		}
		splitAssertNoLeak(t, "requested scope audit", fmt.Sprintf("%+v", rec), f.tenantB)
	})

	t.Run("unmapped role blocks write with ROLE_UNMAPPED and audit", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("unmapped write", []RequirementRole{{Role: "backend", Users: []string{f.nonMemberA}}})
		src := f.resolve(SplitSourceRequirement, req.ID)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:    src,
			Steps:     []SplitStep{{Kind: SplitKindEpic}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusUnprocessableEntity, CodeRoleUnmapped, "roles.backend")
		rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, CodeRoleUnmapped)
		if rec.Metadata["blocker"] != SplitBlockerRoleUnmapped || rec.Metadata["field"] != "roles.backend" {
			t.Fatalf("unmapped role audit metadata = %+v", rec.Metadata)
		}
	})

	t.Run("forged agent credential cannot write even with explicit policy", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("agent write", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		scope := f.projAScope()
		f.policies.Add(Policy{ID: testUUID(t, 51101), TenantID: f.tenantA, Scope: scope, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: f.agentA, Effect: EffectAllow})
		f.policies.Add(Policy{ID: testUUID(t, 51102), TenantID: f.tenantA, Scope: scope, Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: f.agentA, Effect: EffectAllow})
		agent := f.agentIdentity(f.memberA, f.agentA, f.taskA)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, agent, SplitWriteInput{
			Source:    src,
			Steps:     []SplitStep{{Kind: SplitKindEpic}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeHumanRequired, "")
		rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), "", CodeHumanRequired)
		if rec.TenantID != f.tenantA || rec.Metadata["reason"] != "agent_credential" || rec.Metadata["operation"] != "create" {
			t.Fatalf("agent denial audit = %+v", rec)
		}
		if rec.Metadata["effective_user_id"] != f.memberA || rec.Metadata["agent_id"] != f.agentA {
			t.Fatalf("agent denial audit identity = %+v", rec.Metadata)
		}
	})

	t.Run("forged confirmer and non-initiator cannot mutate or confirm", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("forged confirmer", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		batchID := testUUID(t, 51103)
		// The draft is owned by leadA; memberA cannot mutate or confirm it.
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeDraftMutation(f.ctx, f.human(f.memberA), src, batchID, "user", f.leadA)
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		splitAssertNoLeak(t, "initiator mismatch error", err.Message, f.leadA)
		rec := splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.memberA, CodeDenied)
		if rec.Metadata["reason"] != "initiator_mismatch" {
			t.Fatalf("initiator mismatch audit = %+v", rec)
		}
		splitAssertNoLeak(t, "initiator mismatch audit", fmt.Sprintf("%+v", rec), f.leadA)

		// A claimed agent initiator kind is never accepted for a human caller.
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeDraftMutation(f.ctx, f.human(f.memberA), src, batchID, "agent", f.memberA)
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		rec = splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), f.memberA, CodeDenied)
		if rec.Metadata["reason"] != "initiator_mismatch" {
			t.Fatalf("agent initiator kind audit = %+v", rec)
		}

		// Confirmation by someone other than the recorded initiator is denied
		// before the eligibility/baseline preconditions run.
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, batchID, "user", f.leadA, SplitWriteInput{
			Source:               src,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline.ID,
			ExpectedSnapshotHash: src.SnapshotHash,
			Operation:            "confirm",
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		rec = splitRequireDeniedAudit(t, f, -1, "", f.memberA, CodeDenied)
		if rec.Metadata["reason"] != "initiator_mismatch" {
			t.Fatalf("forged confirmer audit = %+v", rec)
		}

		// Agent credential cannot confirm even when it claims the human
		// initiator's user id and holds explicit policies.
		scope := f.projAScope()
		f.policies.Add(Policy{ID: testUUID(t, 51104), TenantID: f.tenantA, Scope: scope, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: f.agentA, Effect: EffectAllow})
		f.policies.Add(Policy{ID: testUUID(t, 51105), TenantID: f.tenantA, Scope: scope, Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: f.agentA, Effect: EffectAllow})
		agent := f.agentIdentity(f.memberA, f.agentA, f.taskA)
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeConfirm(f.ctx, agent, src, batchID, "user", f.memberA, SplitWriteInput{
			Source:               src,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline.ID,
			ExpectedSnapshotHash: src.SnapshotHash,
			Operation:            "confirm",
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeHumanRequired, "")
		rec = splitRequireDeniedAudit(t, f, -1, string(PermRequirementRead), "", CodeHumanRequired)
		if rec.Metadata["reason"] != "agent_credential" {
			t.Fatalf("agent confirm audit = %+v", rec)
		}

		// The matching human initiator passes draft mutation and confirmation.
		if err := f.svc.Guard().AuthorizeDraftMutation(f.ctx, f.human(f.memberA), src, batchID, "user", f.memberA); err != nil {
			t.Fatalf("initiator draft mutation denied: %+v", err)
		}
		if err := f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, batchID, "user", f.memberA, SplitWriteInput{
			Source:               src,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline.ID,
			ExpectedSnapshotHash: src.SnapshotHash,
			Operation:            "confirm",
		}); err != nil {
			t.Fatalf("initiator confirm denied: %+v", err)
		}
	})
}

func TestSplitGuardWritePreconditionsAndFreshConfirm(t *testing.T) {
	t.Run("rev baseline and snapshot preconditions", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("preconditions", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		baseIn := func() SplitWriteInput {
			return SplitWriteInput{
				Source:            src,
				Steps:             []SplitStep{{Kind: SplitKindEpic}},
				ExpectedSourceRev: src.Rev,
				Operation:         "create",
			}
		}

		f.audit.Reset()
		in := baseIn()
		in.ExpectedSourceRev = src.Rev + 1
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), in)
		splitRequireGuardError(t, err, http.StatusConflict, CodeRevConflict, "")
		splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, CodeRevConflict)

		f.audit.Reset()
		in = baseIn()
		in.ExpectedBaselineID = testUUID(t, 52201)
		in.ExpectedSnapshotHash = src.SnapshotHash
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), in)
		splitRequireGuardError(t, err, http.StatusConflict, "BASELINE_CHANGED", "baseline_id")
		splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, "BASELINE_CHANGED")

		f.audit.Reset()
		in = baseIn()
		in.ExpectedBaselineID = baseline.ID
		in.ExpectedSnapshotHash = "stale-hash"
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), in)
		splitRequireGuardError(t, err, http.StatusConflict, "BASELINE_CHANGED", "snapshot_hash")
		splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, "BASELINE_CHANGED")

		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), baseIn()); err != nil {
			t.Fatalf("matching preconditions denied: %+v", err)
		}
	})

	t.Run("confirm revalidates fresh baseline and blockers", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("confirm fresh", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		batchID := testUUID(t, 52202)
		confirmIn := func(expectedBaseline, expectedHash string) SplitWriteInput {
			return SplitWriteInput{
				Source:               src,
				Steps:                []SplitStep{{Kind: SplitKindEpic}},
				ExpectedBaselineID:   expectedBaseline,
				ExpectedSnapshotHash: expectedHash,
				Operation:            "confirm",
			}
		}

		// Lock the source after the draft preview. The stale snapshot hash is
		// rejected and audited.
		f.updateRequirement(req.ID, func(r *RequirementRecord) { r.HandoverLockID = testUUID(t, 52203) })
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, batchID, "user", f.memberA, confirmIn(baseline.ID, src.SnapshotHash))
		splitRequireGuardError(t, err, http.StatusConflict, "BASELINE_CHANGED", "snapshot_hash")
		rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, "BASELINE_CHANGED")
		if rec.Metadata["operation"] != "confirm" {
			t.Fatalf("confirm stale audit = %+v", rec)
		}

		// With no stale preconditions the fresh evaluation still blocks.
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, batchID, "user", f.memberA, confirmIn("", ""))
		splitRequireGuardError(t, err, http.StatusConflict, "HANDOVER_PENDING", "handover")
		splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, "HANDOVER_PENDING")

		// A baseline swap after preview fails fresh baseline validation.
		f2 := newSplitFixture(t)
		req2, baseline2 := f2.eligibleRequirement("confirm baseline swap", nil)
		src2 := f2.resolve(SplitSourceRequirement, req2.ID)
		otherBaseline := testUUID(t, 52204)
		f2.updateRequirement(req2.ID, func(r *RequirementRecord) { r.CurrentBaseline = otherBaseline })
		f2.audit.Reset()
		err = f2.svc.Guard().AuthorizeConfirm(f2.ctx, f2.human(f2.memberA), src2, batchID, "user", f2.memberA, SplitWriteInput{
			Source:               src2,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline2.ID,
			ExpectedSnapshotHash: src2.SnapshotHash,
			Operation:            "confirm",
		})
		splitRequireGuardError(t, err, http.StatusConflict, "BASELINE_CHANGED", "baseline_id")
		splitRequireDeniedAudit(t, f2, -1, string(PermEpicCreate), f2.memberA, "BASELINE_CHANGED")
	})
}

func TestSplitGuardRequiredHandoverConfirmRevalidation(t *testing.T) {
	newReq := func(t *testing.T) (*splitFixture, RequirementRecord, BaselineRecord) {
		t.Helper()
		f := newSplitFixture(t)
		tpl := f.seedTemplate("confirm handover", splitTestHandoverTemplateConfig())
		req, baseline := f.eligibleOn(tpl, "confirm handover", nil)
		return f, req, baseline
	}
	cases := []struct {
		name string
		seed func(t *testing.T, f *splitFixture, req RequirementRecord, baseline BaselineRecord)
	}{
		{"missing record", func(t *testing.T, f *splitFixture, req RequirementRecord, baseline BaselineRecord) {}},
		{"rejected", func(t *testing.T, f *splitFixture, req RequirementRecord, baseline BaselineRecord) {
			f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusRejected, nil, HandoverRecipientRejected)
		}},
		{"partial acceptance", func(t *testing.T, f *splitFixture, req RequirementRecord, baseline BaselineRecord) {
			f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusPartiallyAccepted, nil, HandoverRecipientPending)
		}},
		{"old baseline acceptance", func(t *testing.T, f *splitFixture, req RequirementRecord, baseline BaselineRecord) {
			old := baseline.ConfirmedAt.Add(-time.Minute)
			f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &old, HandoverRecipientAccepted)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, req, baseline := newReq(t)
			tc.seed(t, f, req, baseline)
			src := f.resolve(SplitSourceRequirement, req.ID)
			resp, optErr := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
			if optErr != nil {
				t.Fatalf("options: %+v", optErr)
			}
			if resp.Allowed || !splitHasBlocker(resp.Blockers, SplitBlockerHandoverPending, "handover") {
				t.Fatalf("options allowed=%v blockers=%+v, want disabled HANDOVER_PENDING", resp.Allowed, resp.Blockers)
			}
			batchID := testUUID(t, 52300)
			f.audit.Reset()
			err := f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, batchID, "user", f.memberA, SplitWriteInput{
				Source:               src,
				Steps:                []SplitStep{{Kind: SplitKindEpic}},
				ExpectedBaselineID:   baseline.ID,
				ExpectedSnapshotHash: src.SnapshotHash,
				Operation:            "confirm",
			})
			splitRequireGuardError(t, err, http.StatusConflict, "HANDOVER_PENDING", "handover")
			rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, "HANDOVER_PENDING")
			if rec.Metadata["operation"] != "confirm" {
				t.Fatalf("handover confirm audit = %+v", rec)
			}
		})
	}

	t.Run("accepted handover passes confirm", func(t *testing.T) {
		f, req, baseline := newReq(t)
		acceptedAt := baseline.ConfirmedAt.Add(time.Minute)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &acceptedAt, HandoverRecipientAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, testUUID(t, 52301), "user", f.memberA, SplitWriteInput{
			Source:               src,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline.ID,
			ExpectedSnapshotHash: src.SnapshotHash,
			Operation:            "confirm",
		})
		if err != nil {
			t.Fatalf("accepted handover confirm denied: %+v", err)
		}
	})

	t.Run("handover-exempt confirm passes", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("exempt confirm", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
		err := f.svc.Guard().AuthorizeConfirm(f.ctx, f.human(f.memberA), src, testUUID(t, 52302), "user", f.memberA, SplitWriteInput{
			Source:               src,
			Steps:                []SplitStep{{Kind: SplitKindEpic}},
			ExpectedBaselineID:   baseline.ID,
			ExpectedSnapshotHash: src.SnapshotHash,
			Operation:            "confirm",
		})
		if err != nil {
			t.Fatalf("handover-exempt confirm denied: %+v", err)
		}
	})
}

func TestSplitGuardAgentsAndNodeActors(t *testing.T) {
	goodID := testUUID(t, 53001)
	privateID := testUUID(t, 53002)
	inactiveID := testUUID(t, 53003)
	bannedID := testUUID(t, 53004)
	nonCapableID := testUUID(t, 53005)
	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.BannedAgents = []string{bannedID}
		deps.IssueSupported = func() bool { return true }
	})
	f.addAgent(SplitAgentCandidate{ID: goodID, Name: "Good Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: privateID, Name: "Private Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "private", OwnerID: f.leadA, RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: inactiveID, Name: "Archived Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Archived: true, Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: bannedID, Name: "Banned Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: nonCapableID, Name: "Non Capable Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: false})

	req, _ := f.eligibleRequirement("agent selection", nil)
	src := f.resolve(SplitSourceRequirement, req.ID)

	t.Run("selected agent must be in the eligible directory", func(t *testing.T) {
		cases := []struct {
			name    string
			agentID string
		}{
			{"private agent not visible to caller", privateID},
			{"archived agent", inactiveID},
			{"banned agent", bannedID},
			{"agent lacking restricted task capability", nonCapableID},
			{"unknown agent", testUUID(t, 53006)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f.audit.Reset()
				err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
					Source:    src,
					Steps:     []SplitStep{{Kind: SplitKindEpic, AgentID: splitStringPtr(tc.agentID)}},
					Operation: "create",
				})
				splitRequireGuardError(t, err, http.StatusUnprocessableEntity, CodeRoleForbidden, "steps[0].agent_id")
				rec := splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, CodeRoleForbidden)
				if rec.Metadata["operation"] != "create" {
					t.Fatalf("agent selection audit = %+v", rec)
				}
			})
		}

		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source: src,
			Steps:  []SplitStep{{Kind: SplitKindEpic, AgentID: splitStringPtr(goodID)}},
		}); err != nil {
			t.Fatalf("eligible agent selection denied: %+v", err)
		}

		// The private agent's owner may select it.
		leadSrc := f.resolveAs(f.human(f.leadA), SplitSourceRequirement, req.ID)
		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.leadA), SplitWriteInput{
			Source: leadSrc,
			Steps:  []SplitStep{{Kind: SplitKindEpic, AgentID: splitStringPtr(privateID)}},
		}); err != nil {
			t.Fatalf("private agent owner selection denied: %+v", err)
		}
	})

	t.Run("node owner and followers must be eligible members or agents", func(t *testing.T) {
		validNode := func(owner SplitOwner, followers ...string) SplitNode {
			return SplitNode{
				LocalID: "n1",
				Kind:    SplitKindEpic,
				Fields: SplitNodeFields{
					Title:     "Epic node",
					Owner:     &owner,
					Followers: followers,
				},
			}
		}
		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source: src,
			Nodes:  []SplitNode{validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.memberA}, f.leadA)},
		}); err != nil {
			t.Fatalf("eligible user owner/followers denied: %+v", err)
		}
		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source: src,
			Nodes:  []SplitNode{validNode(SplitOwner{Type: SplitOwnerTypeAgent, ID: goodID})},
		}); err != nil {
			t.Fatalf("eligible agent owner denied: %+v", err)
		}

		deniedCases := []struct {
			name      string
			node      SplitNode
			wantField string
		}{
			{
				"non-member user owner",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.nonMemberA}),
				"nodes[0].fields.owner",
			},
			{
				"other tenant user owner",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.outsiderB}),
				"nodes[0].fields.owner",
			},
			{
				"restricted membership user owner",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.restrictedGuestA}),
				"nodes[0].fields.owner",
			},
			{
				"invalid user owner id",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: "not-a-uuid"}),
				"nodes[0].fields.owner",
			},
			{
				"ineligible agent owner",
				validNode(SplitOwner{Type: SplitOwnerTypeAgent, ID: inactiveID}),
				"nodes[0].fields.owner",
			},
			{
				"non-member follower",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.memberA}, f.nonMemberA),
				"nodes[0].fields.followers",
			},
			{
				"other tenant follower",
				validNode(SplitOwner{Type: SplitOwnerTypeUser, ID: f.memberA}, f.outsiderB),
				"nodes[0].fields.followers",
			},
		}
		for _, tc := range deniedCases {
			t.Run(tc.name, func(t *testing.T) {
				f.audit.Reset()
				err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
					Source:    src,
					Nodes:     []SplitNode{tc.node},
					Operation: "create",
				})
				splitRequireGuardError(t, err, http.StatusUnprocessableEntity, CodeRoleForbidden, tc.wantField)
				splitRequireDeniedAudit(t, f, -1, string(PermEpicCreate), f.memberA, CodeRoleForbidden)
			})
		}
	})
}

func TestSplitGuardIssueLayerAndStoryAppend(t *testing.T) {
	issueGuard := &splitIssueGuardStub{}
	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.IssueSupported = func() bool { return true }
		deps.IssueProjects = issueGuard
	})
	req, baseline := f.eligibleRequirement("issue layer", nil)
	epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
	story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
	reqSrc := f.resolve(SplitSourceRequirement, req.ID)

	t.Run("issue layer calls project guard and enforces permission", func(t *testing.T) {
		issueGuard.calls = 0
		issueGuard.err = nil
		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:         reqSrc,
			Steps:          []SplitStep{{Kind: SplitKindIssue}},
			IssueProjectID: f.projA,
			IssueSupported: true,
			Operation:      "create",
		}); err != nil {
			t.Fatalf("issue write denied: %+v", err)
		}
		if issueGuard.calls != 1 || issueGuard.projectID != f.projA {
			t.Fatalf("issue project guard calls=%d project=%q", issueGuard.calls, issueGuard.projectID)
		}

		issueGuard.err = ErrDenied("not a member of the target issue project")
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:         reqSrc,
			Steps:          []SplitStep{{Kind: SplitKindIssue}},
			IssueProjectID: f.projA2,
			IssueSupported: true,
			Operation:      "create",
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		splitRequireDeniedAudit(t, f, -1, string(PermStoryDispatch), f.memberA, CodeDenied)
		issueGuard.err = nil

		f.audit.Reset()
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.guestA), SplitWriteInput{
			Source:         reqSrc,
			Steps:          []SplitStep{{Kind: SplitKindIssue}},
			IssueProjectID: f.projA,
			IssueSupported: true,
		})
		splitRequireGuardError(t, err, http.StatusForbidden, CodeDenied, "")
		splitRequireDeniedAudit(t, f, -1, string(PermStoryDispatch), f.guestA, CodeDenied)
	})

	t.Run("issue layers unavailable without port", func(t *testing.T) {
		fNoIssue := newSplitFixture(t)
		reqNo, _ := fNoIssue.eligibleRequirement("no issue port", nil)
		srcNo := fNoIssue.resolve(SplitSourceRequirement, reqNo.ID)
		fNoIssue.audit.Reset()
		err := fNoIssue.svc.Guard().AuthorizeWrite(fNoIssue.ctx, fNoIssue.human(fNoIssue.memberA), SplitWriteInput{
			Source:    srcNo,
			Steps:     []SplitStep{{Kind: SplitKindIssue}},
			Operation: "create",
		})
		splitRequireGuardError(t, err, http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "steps[0].kind")
		splitRequireDeniedAudit(t, fNoIssue, -1, string(PermStoryDispatch), fNoIssue.memberA, "PORT_UNAVAILABLE")
	})

	t.Run("existing_primary_id requires linked story, sub_issue step and issue port", func(t *testing.T) {
		issueID := f.seedIssue(f.projA, "Existing Primary")
		if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, f.adminA, f.nextNow()); err != nil {
			t.Fatalf("apply story links: %+v", err)
		}
		linked := f.resolve(SplitSourceStory, story.ID)
		if linked.ExistingPrimaryID != issueID {
			t.Fatalf("story primary link = %q, want %s", linked.ExistingPrimaryID, issueID)
		}

		// Requirement sources cannot use existing_primary_id.
		f.audit.Reset()
		err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            reqSrc,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
			IssueSupported:    true,
		})
		splitRequireGuardError(t, err, http.StatusBadRequest, CodeInvalidField, "existing_primary_id")
		splitRequireDeniedAudit(t, f, -1, string(PermStoryDispatch), f.memberA, CodeInvalidField)

		// Existing primary id requires a single sub_issue step.
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            linked,
			Steps:             []SplitStep{{Kind: SplitKindIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
			IssueSupported:    true,
		})
		splitRequireGuardError(t, err, http.StatusBadRequest, CodeInvalidField, "existing_primary_id")
		splitRequireDeniedAudit(t, f, -1, string(PermStoryDispatch), f.memberA, CodeInvalidField)

		f.audit.Reset()
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            linked,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}, {Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
			IssueSupported:    true,
		})
		splitRequireGuardError(t, err, http.StatusBadRequest, CodeInvalidField, "existing_primary_id")

		// Matching primary link succeeds.
		issueGuard.calls = 0
		if err := f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            linked,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
			IssueProjectID:    f.projA,
			IssueSupported:    true,
			Operation:         "append",
		}); err != nil {
			t.Fatalf("matching existing primary append denied: %+v", err)
		}
		if issueGuard.calls != 1 {
			t.Fatalf("issue guard calls = %d, want 1", issueGuard.calls)
		}

		// A stale or mismatched primary id is rejected as ALREADY_LINKED.
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            linked,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(testUUID(t, 54002)),
			IssueSupported:    true,
		})
		splitRequireGuardError(t, err, http.StatusConflict, "ALREADY_LINKED", "existing_primary_id")
		splitRequireDeniedAudit(t, f, -1, string(PermStoryDispatch), f.memberA, "ALREADY_LINKED")

		// An unlinked story cannot claim an existing primary id.
		unlinkedStory := f.seedStory(epic, baseline.ID, "Unlinked Story", TemplateStateInDevelopment, nil)
		unlinkedSrc := f.resolve(SplitSourceStory, unlinkedStory.ID)
		f.audit.Reset()
		err = f.svc.Guard().AuthorizeWrite(f.ctx, f.human(f.memberA), SplitWriteInput{
			Source:            unlinkedSrc,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
			IssueSupported:    true,
		})
		splitRequireGuardError(t, err, http.StatusConflict, "ALREADY_LINKED", "existing_primary_id")
	})

	t.Run("no issue port rejects existing_primary_id append with PORT_UNAVAILABLE", func(t *testing.T) {
		fNoIssue := newSplitFixture(t)
		reqNo, baselineNo := fNoIssue.eligibleRequirement("no issue append", nil)
		epicNo := fNoIssue.seedEpic(reqNo, baselineNo.ID, "Epic", TemplateStateInDevelopment)
		storyNo := fNoIssue.seedStory(epicNo, baselineNo.ID, "Story", TemplateStateInDevelopment, nil)
		issueID := fNoIssue.seedIssue(fNoIssue.projA, "Existing Primary")
		if _, err := fNoIssue.stories.ApplyLinks(fNoIssue.ctx, fNoIssue.tenantA, storyNo.ID, storyNo.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, fNoIssue.adminA, fNoIssue.nextNow()); err != nil {
			t.Fatalf("apply story links: %+v", err)
		}
		srcNo := fNoIssue.resolve(SplitSourceStory, storyNo.ID)
		fNoIssue.audit.Reset()
		err := fNoIssue.svc.Guard().AuthorizeWrite(fNoIssue.ctx, fNoIssue.human(fNoIssue.memberA), SplitWriteInput{
			Source:            srcNo,
			Steps:             []SplitStep{{Kind: SplitKindSubIssue}},
			ExistingPrimaryID: splitStringPtr(issueID),
		})
		splitRequireGuardError(t, err, http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "steps[0].kind")
		splitRequireDeniedAudit(t, fNoIssue, -1, string(PermStoryDispatch), fNoIssue.memberA, "PORT_UNAVAILABLE")
	})
}
