package collabv1

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func (f *splitFixture) resolveAs(ident Identity, kind, id string) *SplitResolvedSource {
	f.t.Helper()
	src, err := f.svc.Resolver().Resolve(f.ctx, ident, kind, id)
	if err != nil {
		f.t.Fatalf("resolve %s %s: %+v", kind, id, err)
	}
	return src
}

func (f *splitFixture) resolve(kind, id string) *SplitResolvedSource {
	f.t.Helper()
	return f.resolveAs(f.human(f.memberA), kind, id)
}

func (f *splitFixture) eligibleOn(tpl TemplateRecord, title string, roles []RequirementRole) (RequirementRecord, BaselineRecord) {
	f.t.Helper()
	req := f.seedRequirement(title, tpl, TemplateStateInDevelopment, roles)
	f.passReview(req)
	baseline := f.confirmBaseline(req)
	fresh, err := f.reqs.GetByID(f.ctx, req.ID)
	if err != nil {
		f.t.Fatalf("reload requirement: %+v", err)
	}
	return fresh, baseline
}

func TestSplitEligibilityEligibleRequirementAndPrefill(t *testing.T) {
	f := newSplitFixture(t)
	req, baseline := f.eligibleRequirement("Add project filter", []RequirementRole{
		{Role: "reviewer", Users: []string{f.memberA}},
	})
	f.addAgent(SplitAgentCandidate{ID: testUUID(t, 3001), Name: "Builder", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", ScopeID: f.wsA1, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})

	src := f.resolve(SplitSourceRequirement, req.ID)
	splitRequireEligible(t, src)
	if src.BaselineID != baseline.ID || src.BaselineNo != 1 {
		t.Fatalf("baseline = %s/%d, want %s/1", src.BaselineID, src.BaselineNo, baseline.ID)
	}
	if src.PolicyRev != SplitDefaultPolicyRev {
		t.Fatalf("policy rev = %d, want %d", src.PolicyRev, SplitDefaultPolicyRev)
	}
	if src.Rev != req.Rev || src.State != TemplateStateInDevelopment || src.Title != req.Title {
		t.Fatalf("source header mismatch: %+v", src)
	}
	if src.Prefill.Title != "Add project filter" || src.Prefill.Description == "" || src.Prefill.Priority != "high" {
		t.Fatalf("prefill = %+v", src.Prefill)
	}
	if len(src.Prefill.Criteria) != 1 || src.Prefill.Criteria[0] != "Filtering works on every list view" {
		t.Fatalf("prefill criteria = %+v", src.Prefill.Criteria)
	}
	if src.Prefill.Owner == nil || src.Prefill.Owner.Type != SplitOwnerTypeUser || src.Prefill.Owner.ID != f.memberA {
		t.Fatalf("prefill owner = %+v", src.Prefill.Owner)
	}
	if len(src.Prefill.Followers) != 1 || src.Prefill.Followers[0] != f.leadA {
		t.Fatalf("prefill followers = %+v", src.Prefill.Followers)
	}
	if src.Ancestors[SplitSourceRequirement] != req.ID {
		t.Fatalf("ancestors = %+v", src.Ancestors)
	}
	if len(src.SnapshotHash) != 64 {
		t.Fatalf("snapshot hash length = %d, want 64", len(src.SnapshotHash))
	}
	again := f.resolve(SplitSourceRequirement, req.ID)
	if again.SnapshotHash != src.SnapshotHash {
		t.Fatalf("snapshot hash is not deterministic: %s vs %s", src.SnapshotHash, again.SnapshotHash)
	}

	resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if err != nil {
		t.Fatalf("options: %+v", err)
	}
	if !resp.Allowed || len(resp.Blockers) != 0 {
		t.Fatalf("options allowed=%v blockers=%+v", resp.Allowed, resp.Blockers)
	}
	if resp.BaselineID != baseline.ID || resp.SourceRev != req.Rev || resp.PolicyRev != SplitDefaultPolicyRev {
		t.Fatalf("options header = %+v", resp)
	}
	if resp.SnapshotHash != src.SnapshotHash {
		t.Fatalf("options snapshot = %s, want %s", resp.SnapshotHash, src.SnapshotHash)
	}
	if len(resp.Steps) != 3 {
		t.Fatalf("steps = %+v", resp.Steps)
	}
	wantKinds := []string{SplitKindEpic, SplitKindStory, SplitKindIssue}
	wantManual := []bool{true, true, false}
	for i, step := range resp.Steps {
		if step.Kind != wantKinds[i] || step.ManualAllowed != wantManual[i] || step.DefaultAgentID != nil {
			t.Fatalf("step[%d] = %+v, want kind=%s manual=%v default=nil", i, step, wantKinds[i], wantManual[i])
		}
	}
	if resp.Prefill["title"] != "Add project filter" {
		t.Fatalf("prefill map = %+v", resp.Prefill)
	}
	if len(resp.Existing) != 0 {
		t.Fatalf("existing = %+v, want empty", resp.Existing)
	}
	raw, _ := json.Marshal(resp)
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("marshal options: %v", err)
	}
	if decoded["existing"] == nil || decoded["blockers"] == nil {
		t.Fatalf("options JSON arrays must not be null: %s", raw)
	}
}

func TestSplitEligibilityRequirementGates(t *testing.T) {
	t.Run("archived requirement", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("archived", nil)
		f.updateRequirement(req.ID, func(r *RequirementRecord) {
			at := f.now
			r.ArchivedAt = &at
		})
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerArchived, "source")
	})

	t.Run("pinned template missing", func(t *testing.T) {
		f := newSplitFixture(t)
		missing := TemplateRecord{ID: testUUID(t, 31001)}
		req := f.seedRequirement("missing template", missing, TemplateStateInDevelopment, nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerTemplateNotAllowed, "template")
		if src.Template != nil {
			t.Fatalf("missing template snapshot = %+v, want nil", src.Template)
		}
	})

	t.Run("pinned template draft", func(t *testing.T) {
		f := newSplitFixture(t)
		draft := TemplateRecord{Scope: f.projAScope(), Type: "requirement", Name: "draft template"}
		draft.ApplyTemplateConfig(splitTestTemplateConfig())
		created, err := f.templates.Create(f.ctx, draft, f.adminA, f.now)
		if err != nil {
			t.Fatalf("create draft template: %+v", err)
		}
		if created.State != TemplateVersionDraft {
			t.Fatalf("template state = %s, want draft", created.State)
		}
		req, _ := f.eligibleOn(created, "draft template req", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerTemplateNotAllowed, "template")
	})

	t.Run("pinned template archived", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("archived template req", nil)
		archived, err := f.templates.UpdateState(f.ctx, f.tenantA, f.template.ID, f.template.Rev, TemplateVersionActive, TemplateVersionArchived, f.adminA, f.nextNow())
		if err != nil {
			t.Fatalf("archive template: %+v", err)
		}
		f.template = archived
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerTemplateNotAllowed, "template")
	})

	t.Run("template without baseline-confirmed state", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("no baseline", splitTestNoBaselineConfig())
		req, _ := f.eligibleOn(tpl, "no baseline req", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerTemplateNotAllowed, "template")
		splitRequireBlocker(t, src, SplitBlockerNotRDAllowed, "state")
	})

	t.Run("state before baseline", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("draft state", f.template, "draft", nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerNotRDAllowed, "state")
	})

	t.Run("unknown state name never guessed", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("研发中", f.template, "研发中", nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerNotRDAllowed, "state")
	})

	t.Run("state at baseline-confirmed passes for handover-exempt template", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("baselined", f.template, TemplateStateBaselined, nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
	})

	t.Run("no review", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("no review", f.template, TemplateStateInDevelopment, nil)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
	})

	t.Run("latest review returned overrides earlier pass", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("returned", f.template, TemplateStateInDevelopment, nil)
		f.passReview(req)
		f.seedReview(req, ReviewResultReturned, "Needs more detail", f.leadA, f.nextNow())
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
	})

	t.Run("latest review passed after returned", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("repassed", f.template, TemplateStateInDevelopment, nil)
		f.seedReview(req, ReviewResultReturned, "Needs more detail", f.leadA, f.nextNow())
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
	})

	t.Run("passed review requires opinion and reviewer", func(t *testing.T) {
		fx := newSplitFixture(t)
		for _, tc := range []struct {
			name     string
			opinion  string
			reviewer string
		}{
			{"blank opinion", "   ", fx.leadA},
			{"blank reviewer", "Approved", "  "},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newSplitFixture(t)
				req := f.seedRequirement("incomplete review", f.template, TemplateStateInDevelopment, nil)
				f.seedReview(req, ReviewResultPassed, tc.opinion, tc.reviewer, f.nextNow())
				f.confirmBaseline(req)
				src := f.resolve(SplitSourceRequirement, req.ID)
				splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
			})
		}
	})

	t.Run("no confirmed baseline", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("no baseline", f.template, TemplateStateInDevelopment, nil)
		f.passReview(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerBaselineRequired, "baseline")
		if src.Baseline != nil {
			t.Fatalf("baseline snapshot = %+v, want nil", src.Baseline)
		}
	})

	t.Run("unconfirmed baseline pointer", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("draft baseline", f.template, TemplateStateInDevelopment, nil)
		f.passReview(req)
		created, err := f.baselines.Create(f.ctx, BaselineRecord{Scope: req.Scope, RequirementID: req.ID, Title: req.Title}, f.adminA, f.nextNow())
		if err != nil {
			t.Fatalf("create draft baseline: %+v", err)
		}
		f.updateRequirement(req.ID, func(r *RequirementRecord) { r.CurrentBaseline = created.ID })
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerBaselineRequired, "baseline")
	})

	t.Run("missing review and baseline report both", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("gates pending", f.template, TemplateStateInDevelopment, nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
		splitRequireBlocker(t, src, SplitBlockerBaselineRequired, "baseline")
	})

	t.Run("handover lock", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("locked", nil)
		f.updateRequirement(req.ID, func(r *RequirementRecord) { r.HandoverLockID = testUUID(t, 31002) })
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("active handover records", func(t *testing.T) {
		for _, status := range []string{HandoverStatusPending, HandoverStatusPartiallyAccepted} {
			t.Run(status, func(t *testing.T) {
				f := newSplitFixture(t)
				req, _ := f.eligibleRequirement("active handover", nil)
				f.seedHandover(req, status)
				src := f.resolve(SplitSourceRequirement, req.ID)
				splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
			})
		}
	})

	t.Run("closed handover does not block", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("accepted handover", nil)
		f.seedHandover(req, HandoverStatusAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
	})

	t.Run("template handover edge blocks baseline state", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("handover workflow", splitTestHandoverTemplateConfig())
		req := f.seedRequirement("handover pending", tpl, TemplateStateBaselined, nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("template handing_over state blocks", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("handover workflow 2", splitTestHandoverTemplateConfig())
		req := f.seedRequirement("handing over", tpl, TemplateStateHandingOver, nil)
		f.passReview(req)
		f.confirmBaseline(req)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("template handover workflow reaches in_development after acceptance", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("handover workflow 3", splitTestHandoverTemplateConfig())
		req, baseline := f.eligibleOn(tpl, "handover done", nil)
		acceptedAt := f.nextNow()
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &acceptedAt, HandoverRecipientAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
		if src.BaselineID != baseline.ID {
			t.Fatalf("baseline = %s, want %s", src.BaselineID, baseline.ID)
		}
	})

	t.Run("handover-exempt template still checks review and baseline", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("exempt gates", f.template, TemplateStateInDevelopment, nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
		splitRequireBlocker(t, src, SplitBlockerBaselineRequired, "baseline")
		if splitHasBlocker(src.Blockers, SplitBlockerHandoverPending, "") {
			t.Fatalf("handover-exempt template must not emit handover blocker: %+v", src.Blockers)
		}
	})
}

func TestSplitEligibilityRequiredHandoverEvidence(t *testing.T) {
	newHandoverReq := func(t *testing.T) (*splitFixture, RequirementRecord, BaselineRecord) {
		t.Helper()
		f := newSplitFixture(t)
		tpl := f.seedTemplate("required handover", splitTestHandoverTemplateConfig())
		req := f.seedRequirement("required handover", tpl, TemplateStateInDevelopment, nil)
		f.passReview(req)
		baseline := f.confirmBaseline(req)
		fresh, err := f.reqs.GetByID(f.ctx, req.ID)
		if err != nil {
			t.Fatalf("reload requirement: %+v", err)
		}
		return f, fresh, baseline
	}

	t.Run("missing handover record blocks", func(t *testing.T) {
		f, req, _ := newHandoverReq(t)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
		resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
		if err != nil {
			t.Fatalf("options: %+v", err)
		}
		if resp.Allowed || !splitHasBlocker(resp.Blockers, SplitBlockerHandoverPending, "handover") {
			t.Fatalf("options allowed=%v blockers=%+v, want disabled HANDOVER_PENDING", resp.Allowed, resp.Blockers)
		}
	})

	t.Run("rejected handover blocks", func(t *testing.T) {
		f, req, _ := newHandoverReq(t)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusRejected, nil, HandoverRecipientRejected)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("partially accepted handover blocks", func(t *testing.T) {
		f, req, _ := newHandoverReq(t)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusPartiallyAccepted, nil, HandoverRecipientPending)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("accepted handover before current baseline blocks", func(t *testing.T) {
		f, req, baseline := newHandoverReq(t)
		if baseline.ConfirmedAt == nil {
			t.Fatal("confirmed baseline missing timestamp")
		}
		oldAcceptance := baseline.ConfirmedAt.Add(-time.Minute)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &oldAcceptance, HandoverRecipientAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("accepted handover for another edge does not satisfy", func(t *testing.T) {
		f, req, baseline := newHandoverReq(t)
		acceptedAt := baseline.ConfirmedAt.Add(time.Minute)
		f.seedHandoverDecision(req, TemplateStateHandingOver, TemplateStateInDevelopment, HandoverStatusAccepted, &acceptedAt, HandoverRecipientAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("accepted status with pending recipient blocks", func(t *testing.T) {
		f, req, baseline := newHandoverReq(t)
		acceptedAt := baseline.ConfirmedAt.Add(time.Minute)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &acceptedAt, HandoverRecipientPending)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireBlocker(t, src, SplitBlockerHandoverPending, "handover")
	})

	t.Run("accepted handover after current baseline passes", func(t *testing.T) {
		f, req, baseline := newHandoverReq(t)
		acceptedAt := baseline.ConfirmedAt.Add(time.Minute)
		f.seedHandoverDecision(req, TemplateStateBaselined, TemplateStateHandingOver, HandoverStatusAccepted, &acceptedAt, HandoverRecipientAccepted)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
		resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
		if err != nil {
			t.Fatalf("options: %+v", err)
		}
		if !resp.Allowed || len(resp.Blockers) != 0 {
			t.Fatalf("options allowed=%v blockers=%+v, want allowed", resp.Allowed, resp.Blockers)
		}
	})

	t.Run("handover-exempt template remains positive", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("handover exempt", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		splitRequireEligible(t, src)
		if splitHasBlocker(src.Blockers, SplitBlockerHandoverPending, "") {
			t.Fatalf("handover-exempt template has handover blocker: %+v", src.Blockers)
		}
	})
}

func TestSplitExistingHiddenWithoutPermissionPort(t *testing.T) {
	f := newSplitFixture(t)
	req, baseline := f.eligibleRequirement("port missing", nil)
	epic := f.seedEpic(req, baseline.ID, "Secret Epic", TemplateStateInDevelopment)
	story := f.seedStory(epic, baseline.ID, "Secret Story", TemplateStateInDevelopment, nil)
	issueID := f.seedIssue(f.projA, "Secret Issue")
	if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, f.adminA, f.nextNow()); err != nil {
		t.Fatalf("apply links: %+v", err)
	}

	savedAuthz := f.svc.Resolver().Authz
	f.svc.Resolver().Authz = nil
	reqSrc := f.resolve(SplitSourceRequirement, req.ID)
	if len(reqSrc.Existing) != 0 {
		t.Fatalf("requirement existing without authz = %+v, want hidden", reqSrc.Existing)
	}
	epicSrc := f.resolve(SplitSourceEpic, epic.ID)
	if len(epicSrc.Existing) != 0 {
		t.Fatalf("epic existing without authz = %+v, want hidden", epicSrc.Existing)
	}
	storySrc := f.resolve(SplitSourceStory, story.ID)
	if len(storySrc.Existing) != 0 || storySrc.ExistingPrimaryID != "" {
		t.Fatalf("story existing without authz = %+v primary=%q, want hidden", storySrc.Existing, storySrc.ExistingPrimaryID)
	}

	f.svc.Resolver().Authz = savedAuthz
	f.svc.Resolver().Issues = nil
	storySrc = f.resolve(SplitSourceStory, story.ID)
	if len(storySrc.Existing) != 0 || storySrc.ExistingPrimaryID != "" {
		t.Fatalf("story existing without issue lookup = %+v primary=%q, want hidden", storySrc.Existing, storySrc.ExistingPrimaryID)
	}
}

func TestSplitEligibilityRoles(t *testing.T) {
	baseRoles := func(f *splitFixture, users ...string) []RequirementRole {
		return []RequirementRole{{Role: "backend", Users: users}}
	}
	cases := []struct {
		name       string
		users      func(f *splitFixture) []string
		wantBloker bool
		field      string
	}{
		{"mapped active member", func(f *splitFixture) []string { return []string{f.memberA} }, false, ""},
		{"mapped second active member", func(f *splitFixture) []string { return []string{f.leadA} }, false, ""},
		{"empty role users", func(f *splitFixture) []string { return nil }, true, "roles.backend"},
		{"non-member user", func(f *splitFixture) []string { return []string{f.nonMemberA} }, true, "roles.backend"},
		{"other tenant member", func(f *splitFixture) []string { return []string{f.outsiderB} }, true, "roles.backend"},
		{"restricted guest cannot read requirement", func(f *splitFixture) []string { return []string{f.restrictedGuestA} }, true, "roles.backend"},
		{"suspended tenant user", func(f *splitFixture) []string { return []string{f.suspUser} }, true, "roles.backend"},
		{"invalid UUID ignored, valid member wins", func(f *splitFixture) []string { return []string{"not-a-uuid", f.memberA} }, false, ""},
		{"only invalid UUID", func(f *splitFixture) []string { return []string{"not-a-uuid"} }, true, "roles.backend"},
		{"mapped guest with read permission", func(f *splitFixture) []string { return []string{f.guestA} }, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSplitFixture(t)
			req, _ := f.eligibleRequirement("role gate", baseRoles(f, tc.users(f)...))
			src := f.resolve(SplitSourceRequirement, req.ID)
			if tc.wantBloker {
				splitRequireBlocker(t, src, SplitBlockerRoleUnmapped, tc.field)
				err := SplitBlockersToError(src.Blockers)
				if err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != CodeRoleUnmapped {
					t.Fatalf("mapped error = %+v, want 422 ROLE_UNMAPPED", err)
				}
			} else {
				splitRequireEligible(t, src)
			}
		})
	}
}

func TestSplitEligibilityEpicAndStoryAncestors(t *testing.T) {
	t.Run("eligible epic and existing stories", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("epic source", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic One", TemplateStateInDevelopment)
		other := f.seedEpic(req, baseline.ID, "Epic Archived", TemplateStateInDevelopment)
		f.archiveEpic(other.ID)

		src := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireEligible(t, src)
		if src.Ancestors[SplitSourceEpic] != epic.ID || src.Ancestors[SplitSourceRequirement] != req.ID {
			t.Fatalf("ancestors = %+v", src.Ancestors)
		}
		if src.Prefill.Title != "Epic One" || src.Prefill.Description == "" {
			t.Fatalf("epic prefill = %+v", src.Prefill)
		}
		if len(src.Existing) != 0 {
			t.Fatalf("epic existing stories = %+v, want empty", src.Existing)
		}
		// The requirement source lists only unarchived epics.
		reqSrc := f.resolve(SplitSourceRequirement, req.ID)
		if len(reqSrc.Existing) != 1 || reqSrc.Existing[0].Kind != SplitKindEpic || reqSrc.Existing[0].ID != epic.ID || reqSrc.Existing[0].Title != "Epic One" {
			t.Fatalf("requirement existing = %+v", reqSrc.Existing)
		}
		// An epic source lists its unarchived stories and exposes epic solutions.
		story := f.seedStory(epic, baseline.ID, "Story One", TemplateStateInDevelopment, nil)
		hidden := f.seedStory(epic, baseline.ID, "Story Archived", TemplateStateInDevelopment, nil)
		f.archiveStory(hidden.ID)
		solInactive := f.seedSolution(epic, "spec", "1", false, false)
		solArchived := f.seedSolution(epic, "spec", "3", true, true)
		solActive := f.seedSolution(epic, "spec", "2", true, false)
		_ = solInactive
		_ = solArchived
		epicSrc := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireEligible(t, epicSrc)
		if len(epicSrc.Existing) != 1 || epicSrc.Existing[0].Kind != SplitKindStory || epicSrc.Existing[0].ID != story.ID {
			t.Fatalf("epic existing stories = %+v", epicSrc.Existing)
		}
		if len(epicSrc.SolutionRefs) != 1 || epicSrc.SolutionRefs[0] != solActive.ID {
			t.Fatalf("epic solution refs = %+v, want [%s]", epicSrc.SolutionRefs, solActive.ID)
		}
		if len(epicSrc.Prefill.SolutionRefs) != 1 || epicSrc.Prefill.SolutionRefs[0] != solActive.ID {
			t.Fatalf("epic prefill solution refs = %+v", epicSrc.Prefill.SolutionRefs)
		}

		storySrc := f.resolve(SplitSourceStory, story.ID)
		splitRequireEligible(t, storySrc)
		if storySrc.Ancestors[SplitSourceStory] != story.ID || storySrc.Ancestors[SplitSourceEpic] != epic.ID || storySrc.Ancestors[SplitSourceRequirement] != req.ID {
			t.Fatalf("story ancestors = %+v", storySrc.Ancestors)
		}
		if storySrc.Prefill.Title != "Story One" || storySrc.Prefill.Description != "Story description" {
			t.Fatalf("story prefill = %+v", storySrc.Prefill)
		}
		if len(storySrc.Prefill.Criteria) != 1 || storySrc.Prefill.Followers[0] != f.leadA {
			t.Fatalf("story prefill details = %+v", storySrc.Prefill)
		}
	})

	t.Run("archived epic and story", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("archived ancestors", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		f.archiveEpic(epic.ID)
		epicSrc := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireBlocker(t, epicSrc, SplitBlockerArchived, "source")
		storySrc := f.resolve(SplitSourceStory, story.ID)
		splitRequireBlocker(t, storySrc, SplitBlockerArchived, "epic")
		if len(storySrc.Blockers) != 1 {
			t.Fatalf("story blockers = %+v, want only archived epic", storySrc.Blockers)
		}
		otherBaseline, _ := f.eligibleRequirement("archived story", nil)
		otherEpic := f.seedEpic(otherBaseline, baseline.ID, "Other Epic", TemplateStateInDevelopment)
		archivedStory := f.seedStory(otherEpic, baseline.ID, "Archived Story", TemplateStateInDevelopment, nil)
		f.archiveStory(archivedStory.ID)
		archivedSrc := f.resolve(SplitSourceStory, archivedStory.ID)
		splitRequireBlocker(t, archivedSrc, SplitBlockerArchived, "source")
	})

	t.Run("ancestor requirement gates apply to epic and story", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.seedRequirement("pending ancestor", f.template, TemplateStateInDevelopment, nil)
		epic := f.seedEpic(req, "", "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, "", "Story", TemplateStateInDevelopment, nil)
		for _, tc := range []struct {
			kind string
			id   string
		}{
			{SplitSourceEpic, epic.ID},
			{SplitSourceStory, story.ID},
		} {
			src := f.resolve(tc.kind, tc.id)
			splitRequireBlocker(t, src, SplitBlockerGatePending, "review")
			splitRequireBlocker(t, src, SplitBlockerBaselineRequired, "baseline")
		}
	})

	t.Run("baseline mismatch on epic and story", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("baseline mismatch", nil)
		otherBase, _ := f.eligibleRequirement("other baseline", nil)
		epic := f.seedEpic(req, testUUID(t, 32001), "Stale Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, testUUID(t, 32002), "Stale Story", TemplateStateInDevelopment, nil)
		epicSrc := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireBlocker(t, epicSrc, SplitBlockerBaselineChanged, "baseline")
		storySrc := f.resolve(SplitSourceStory, story.ID)
		splitRequireBlocker(t, storySrc, SplitBlockerBaselineChanged, "baseline")
		if storySrc.Blockers[0].Code != SplitBlockerBaselineChanged {
			t.Fatalf("story blockers = %+v", storySrc.Blockers)
		}
		_ = baseline
		_ = otherBase
	})
}

func TestSplitEligibilitySolutionRequirement(t *testing.T) {
	requiredCfg := func() TemplateConfig {
		cfg := splitTestTemplateConfig()
		cfg.Fields = []FieldDef{{Key: "Solution", Label: "Solution", Type: "text", Required: true}}
		return cfg
	}

	t.Run("optional solution template allows missing solutions", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("optional solution", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		splitRequireEligible(t, f.resolve(SplitSourceEpic, epic.ID))
		splitRequireEligible(t, f.resolve(SplitSourceStory, story.ID))
	})

	t.Run("epic requires active solution when template demands", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("solution required epic", requiredCfg())
		req, baseline := f.eligibleOn(tpl, "solution required", nil)
		// The requirement layer itself is not blocked; creating an epic is the
		// documented remedy for adding a solution at the next layer.
		splitRequireEligible(t, f.resolve(SplitSourceRequirement, req.ID))

		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		src := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireBlocker(t, src, SplitBlockerSolutionRequired, "solution_refs")
		err := SplitBlockersToError(src.Blockers)
		if err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != "SOLUTION_REQUIRED" {
			t.Fatalf("solution error = %+v, want 422 SOLUTION_REQUIRED", err)
		}

		f.seedSolution(epic, "spec", "1", false, false)
		f.seedSolution(epic, "spec", "2", true, true)
		splitRequireBlocker(t, f.resolve(SplitSourceEpic, epic.ID), SplitBlockerSolutionRequired, "solution_refs")

		active := f.seedSolution(epic, "spec", "3", true, false)
		fresh := f.resolve(SplitSourceEpic, epic.ID)
		splitRequireEligible(t, fresh)
		if len(fresh.SolutionRefs) != 1 || fresh.SolutionRefs[0] != active.ID {
			t.Fatalf("solution refs = %+v, want [%s]", fresh.SolutionRefs, active.ID)
		}
		if len(fresh.Prefill.SolutionRefs) != 1 || fresh.Prefill.SolutionRefs[0] != active.ID {
			t.Fatalf("prefill solution refs = %+v", fresh.Prefill.SolutionRefs)
		}
	})

	t.Run("story requires active referenced solution when template demands", func(t *testing.T) {
		f := newSplitFixture(t)
		tpl := f.seedTemplate("solution required story", requiredCfg())
		req, baseline := f.eligibleOn(tpl, "story solution required", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		inactive := f.seedSolution(epic, "spec", "2", false, false)
		archived := f.seedSolution(epic, "spec", "3", true, true)
		active := f.seedSolution(epic, "spec", "1", true, false)

		missing := f.seedStory(epic, baseline.ID, "No Ref", TemplateStateInDevelopment, nil)
		splitRequireBlocker(t, f.resolve(SplitSourceStory, missing.ID), SplitBlockerSolutionRequired, "solution_refs")

		stale := f.seedStory(epic, baseline.ID, "Stale Refs", TemplateStateInDevelopment, []string{inactive.ID, archived.ID, testUUID(t, 35001)})
		splitRequireBlocker(t, f.resolve(SplitSourceStory, stale.ID), SplitBlockerSolutionRequired, "solution_refs")

		good := f.seedStory(epic, baseline.ID, "Has Ref", TemplateStateInDevelopment, []string{active.ID, inactive.ID})
		src := f.resolve(SplitSourceStory, good.ID)
		splitRequireEligible(t, src)
		if len(src.Prefill.SolutionRefs) != 2 {
			t.Fatalf("story prefill solution refs = %+v", src.Prefill.SolutionRefs)
		}
		// The epic layer is also gated by the required solution.
		splitRequireEligible(t, f.resolve(SplitSourceEpic, epic.ID))
	})
}

func TestSplitEligibilityStoryLinksAndOptionsSteps(t *testing.T) {
	t.Run("story primary link populates existing and steps", func(t *testing.T) {
		f := newSplitFixtureWith(t, func(deps *SplitDeps) {
			deps.IssueSupported = func() bool { return true }
		})
		req, baseline := f.eligibleRequirement("linked story", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		issueID := f.seedIssue(f.projA, "Linked Issue")
		if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, f.adminA, f.nextNow()); err != nil {
			t.Fatalf("apply links: %+v", err)
		}

		src := f.resolve(SplitSourceStory, story.ID)
		splitRequireEligible(t, src)
		if src.ExistingPrimaryID != issueID {
			t.Fatalf("existing primary = %q, want %s", src.ExistingPrimaryID, issueID)
		}
		if len(src.Existing) != 1 || src.Existing[0].Kind != SplitKindIssue || src.Existing[0].ID != issueID || src.Existing[0].Title != "Linked Issue" {
			t.Fatalf("story existing = %+v", src.Existing)
		}

		resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceStory, story.ID, Scope{})
		if err != nil {
			t.Fatalf("options: %+v", err)
		}
		if len(resp.Steps) != 1 || resp.Steps[0].Kind != SplitKindSubIssue || !resp.Steps[0].ManualAllowed {
			t.Fatalf("story primary steps = %+v, want single manual sub_issue", resp.Steps)
		}
		if len(resp.Existing) != 1 || resp.Existing[0].ID != issueID {
			t.Fatalf("options existing = %+v", resp.Existing)
		}
	})

	t.Run("story without primary link only offers issue", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("unlinked story", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceStory, story.ID, Scope{})
		if err != nil {
			t.Fatalf("options: %+v", err)
		}
		if len(resp.Steps) != 1 || resp.Steps[0].Kind != SplitKindIssue || resp.Steps[0].ManualAllowed {
			t.Fatalf("story steps = %+v, want single manual-disabled issue", resp.Steps)
		}
	})

	t.Run("issue lookup miss hides linked issue and primary hint", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("untitled issue", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		issueID := testUUID(t, 36002)
		if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: false}, f.adminA, f.nextNow()); err != nil {
			t.Fatalf("apply links: %+v", err)
		}
		src := f.resolve(SplitSourceStory, story.ID)
		splitRequireEligible(t, src)
		if src.ExistingPrimaryID != "" {
			t.Fatalf("existing primary = %q, want empty", src.ExistingPrimaryID)
		}
		if len(src.Existing) != 0 {
			t.Fatalf("story existing = %+v, want hidden", src.Existing)
		}
		resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceStory, story.ID, Scope{})
		if err != nil {
			t.Fatalf("options: %+v", err)
		}
		if len(resp.Existing) != 0 {
			t.Fatalf("options existing = %+v, want empty", resp.Existing)
		}
		if len(resp.Steps) != 1 || resp.Steps[0].Kind != SplitKindIssue {
			t.Fatalf("story steps = %+v, want issue without primary hint", resp.Steps)
		}
	})
}

func TestSplitEligibilitySnapshotHashChanges(t *testing.T) {
	t.Run("policy change invalidates snapshot", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("policy snapshot", nil)
		before := f.resolve(SplitSourceRequirement, req.ID)
		agentID := testUUID(t, 37001)
		cfg := DefaultSplitPolicyConfig()
		cfg.Agents.Epic = &agentID
		f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 4, cfg)
		after := f.resolve(SplitSourceRequirement, req.ID)
		if after.PolicyRev != 4 {
			t.Fatalf("policy rev = %d, want 4", after.PolicyRev)
		}
		if after.SnapshotHash == before.SnapshotHash {
			t.Fatalf("snapshot hash did not change after policy update: %s", before.SnapshotHash)
		}
	})

	t.Run("requirement change invalidates snapshot", func(t *testing.T) {
		f := newSplitFixture(t)
		req, _ := f.eligibleRequirement("requirement snapshot", nil)
		before := f.resolve(SplitSourceRequirement, req.ID)
		f.updateRequirement(req.ID, func(r *RequirementRecord) {
			r.Title = "Requirement renamed"
			r.Values["description"] = "Updated description"
		})
		after := f.resolve(SplitSourceRequirement, req.ID)
		if after.SnapshotHash == before.SnapshotHash {
			t.Fatalf("snapshot hash did not change after requirement update: %s", before.SnapshotHash)
		}
	})

	t.Run("baseline snapshot change invalidates hash", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("baseline snapshot", nil)
		before := f.resolve(SplitSourceRequirement, req.ID)
		f.baselines.mu.Lock()
		rec := f.baselines.records[baseline.ID]
		rec.Snapshot = map[string]any{"title": req.Title, "target": "changed"}
		rec.Rev++
		f.baselines.records[baseline.ID] = rec.clone()
		f.baselines.mu.Unlock()
		after := f.resolve(SplitSourceRequirement, req.ID)
		if after.SnapshotHash == before.SnapshotHash {
			t.Fatalf("snapshot hash did not change after baseline update: %s", before.SnapshotHash)
		}
	})

	t.Run("epic solution change invalidates hash", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("solution snapshot", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		before := f.resolve(SplitSourceEpic, epic.ID)
		f.seedSolution(epic, "spec", "1", true, false)
		after := f.resolve(SplitSourceEpic, epic.ID)
		if len(after.SolutionRefs) != 1 || after.SnapshotHash == before.SnapshotHash {
			t.Fatalf("epic snapshot did not change after solution add: before=%s after=%s refs=%+v", before.SnapshotHash, after.SnapshotHash, after.SolutionRefs)
		}
	})

	t.Run("revalidate detects baseline and snapshot drift", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("revalidate", nil)
		src := f.resolve(SplitSourceRequirement, req.ID)
		ident := f.human(f.memberA)
		if _, err := f.svc.Resolver().RevalidateForWrite(f.ctx, ident, SplitSourceRequirement, req.ID, baseline.ID, src.SnapshotHash); err != nil {
			t.Fatalf("fresh revalidate: %+v", err)
		}
		if _, err := f.svc.Resolver().RevalidateForWrite(f.ctx, ident, SplitSourceRequirement, req.ID, testUUID(t, 37002), src.SnapshotHash); err == nil || err.Status != http.StatusConflict || err.Code != "BASELINE_CHANGED" || err.Field != "baseline_id" {
			t.Fatalf("baseline drift error = %+v", err)
		}
		if _, err := f.svc.Resolver().RevalidateForWrite(f.ctx, ident, SplitSourceRequirement, req.ID, baseline.ID, "stale-hash"); err == nil || err.Status != http.StatusConflict || err.Code != "BASELINE_CHANGED" || err.Field != "snapshot_hash" {
			t.Fatalf("snapshot drift error = %+v", err)
		}
		f.updateRequirement(req.ID, func(r *RequirementRecord) { r.HandoverLockID = testUUID(t, 37003) })
		if _, err := f.svc.Resolver().RevalidateForWrite(f.ctx, ident, SplitSourceRequirement, req.ID, baseline.ID, src.SnapshotHash); err == nil || err.Code != "BASELINE_CHANGED" {
			// The snapshot differs first because the requirement changed; a
			// caller using the fresh snapshot still sees HANDOVER_PENDING.
			t.Fatalf("changed source revalidate error = %+v, want BASELINE_CHANGED", err)
		}
		fresh, ferr := f.svc.Resolver().Resolve(f.ctx, ident, SplitSourceRequirement, req.ID)
		if ferr != nil {
			t.Fatalf("resolve fresh: %+v", ferr)
		}
		if _, err := f.svc.Resolver().RevalidateForWrite(f.ctx, ident, SplitSourceRequirement, req.ID, baseline.ID, fresh.SnapshotHash); err == nil || err.Code != "HANDOVER_PENDING" {
			t.Fatalf("fresh snapshot blocked revalidate error = %+v, want HANDOVER_PENDING", err)
		}
	})
}

func TestSplitResolveDefaultAgentPrecedence(t *testing.T) {
	eligible := []SplitAgentCandidate{
		{ID: "agent-a", Name: "A"},
		{ID: "agent-b", Name: "B"},
		{ID: "agent-c", Name: "C"},
	}
	id := func(s string) *string { return &s }
	cfg := DefaultSplitPolicyConfig()
	cfg.Agents.Epic = id("agent-a")
	cfg.Agents.Story = id("agent-missing")
	cfg.Agents.Issue = id("agent-b")
	defaults := map[string]string{
		SplitKindEpic:  "agent-b",
		SplitKindStory: "agent-c",
		SplitKindIssue: "agent-missing",
	}
	cases := []struct {
		name string
		kind string
		want string
	}{
		{"policy wins when eligible", SplitKindEpic, "agent-a"},
		{"workspace default when policy ineligible", SplitKindStory, "agent-c"},
		{"policy wins over workspace default for issue", SplitKindIssue, "agent-b"},
		{"unknown layer falls back to nil", "other", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitResolveDefaultAgent(tc.kind, cfg, eligible, defaults)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("default = %q, want nil", *got)
				}
				return
			}
			if got == nil || *got != tc.want {
				t.Fatalf("default = %v, want %s", got, tc.want)
			}
		})
	}

	noEligible := SplitPolicyConfig{Agents: SplitPolicyAgents{Epic: id("agent-a")}}
	if got := splitResolveDefaultAgent(SplitKindEpic, noEligible, nil, map[string]string{SplitKindEpic: "agent-a"}); got != nil {
		t.Fatalf("default with no eligible agents = %q, want nil", *got)
	}
	empty := DefaultSplitPolicyConfig()
	if got := splitResolveDefaultAgent(SplitKindEpic, empty, eligible, map[string]string{SplitKindEpic: " "}); got != nil {
		t.Fatalf("default with blank workspace default = %q, want nil", *got)
	}
	// Returned pointer must be independent of policy storage.
	got := splitResolveDefaultAgent(SplitKindEpic, cfg, eligible, defaults)
	if got == nil || got == cfg.Agents.Epic || *got != "agent-a" {
		t.Fatalf("default pointer is not an independent copy: %v", got)
	}
}

func TestSplitOptionsDefaultAgentSelection(t *testing.T) {
	policyEpic := testUUID(t, 38001)
	policyStoryBanned := testUUID(t, 38002)
	policyIssue := testUUID(t, 38003)
	defaultEpic := testUUID(t, 38004)
	defaultStory := testUUID(t, 38005)
	defaultIssueIneligible := testUUID(t, 38006)

	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.IssueSupported = func() bool { return true }
		deps.BannedAgents = []string{policyStoryBanned}
		deps.WorkspaceDefaultAgents = map[string]string{
			SplitKindEpic:  defaultEpic,
			SplitKindStory: defaultStory,
			SplitKindIssue: defaultIssueIneligible,
		}
	})
	for _, candidate := range []SplitAgentCandidate{
		{ID: policyEpic, Name: "Policy Epic", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true},
		{ID: policyStoryBanned, Name: "Banned Story", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true},
		{ID: policyIssue, Name: "Policy Issue", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true},
		{ID: defaultEpic, Name: "Default Epic", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true},
		{ID: defaultStory, Name: "Default Story", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true},
		{ID: defaultIssueIneligible, Name: "Private Issue", LifecycleStatus: "active", Visibility: "private", OwnerID: f.leadA, RestrictedCapable: true},
	} {
		candidate.TenantID = f.tenantA
		candidate.WorkspaceID = f.wsA1
		candidate.ScopeType = "workspace"
		candidate.ScopeID = f.wsA1
		f.addAgent(candidate)
	}
	cfg := DefaultSplitPolicyConfig()
	cfg.Agents.Epic = &policyEpic
	cfg.Agents.Story = &policyStoryBanned
	cfg.Agents.Issue = &policyIssue
	f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 5, cfg)

	req, _ := f.eligibleRequirement("default agents", nil)
	resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if err != nil {
		t.Fatalf("options: %+v", err)
	}
	if !resp.Allowed || resp.PolicyRev != 5 {
		t.Fatalf("options allowed=%v policy_rev=%d blockers=%+v", resp.Allowed, resp.PolicyRev, resp.Blockers)
	}
	if len(resp.Steps) != 3 {
		t.Fatalf("steps = %+v", resp.Steps)
	}
	epicStep, storyStep, issueStep := resp.Steps[0], resp.Steps[1], resp.Steps[2]
	if epicStep.Kind != SplitKindEpic || epicStep.DefaultAgentID == nil || *epicStep.DefaultAgentID != policyEpic || !epicStep.ManualAllowed {
		t.Fatalf("epic step = %+v, want policy default %s", epicStep, policyEpic)
	}
	if storyStep.Kind != SplitKindStory || storyStep.DefaultAgentID == nil || *storyStep.DefaultAgentID != defaultStory || !storyStep.ManualAllowed {
		t.Fatalf("story step = %+v, want workspace fallback %s", storyStep, defaultStory)
	}
	if issueStep.Kind != SplitKindIssue || issueStep.DefaultAgentID == nil || *issueStep.DefaultAgentID != policyIssue || !issueStep.ManualAllowed {
		t.Fatalf("issue step = %+v, want policy default %s", issueStep, policyIssue)
	}

	// Without a policy override and with an ineligible workspace default the
	// layer remains manual.
	cfg2 := DefaultSplitPolicyConfig()
	f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 6, cfg2)
	// Only workspace defaults remain; issue default is private for leadA, not
	// the caller memberA.
	resp, err = f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if err != nil {
		t.Fatalf("options fallback: %+v", err)
	}
	if resp.Steps[0].DefaultAgentID == nil || *resp.Steps[0].DefaultAgentID != defaultEpic {
		t.Fatalf("epic workspace fallback = %+v", resp.Steps[0])
	}
	if resp.Steps[1].DefaultAgentID == nil || *resp.Steps[1].DefaultAgentID != defaultStory {
		t.Fatalf("story workspace fallback = %+v", resp.Steps[1])
	}
	if resp.Steps[2].DefaultAgentID != nil {
		t.Fatalf("issue default = %q, want nil for inaccessible workspace default", *resp.Steps[2].DefaultAgentID)
	}
}
