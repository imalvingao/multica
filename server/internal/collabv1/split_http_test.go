package collabv1

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
)

func splitOptionsPath(kind, id string, extra url.Values) string {
	q := url.Values{}
	if kind != "" {
		q.Set("kind", kind)
	}
	if id != "" {
		q.Set("id", id)
	}
	for k, values := range extra {
		for _, v := range values {
			q.Add(k, v)
		}
	}
	path := APIPrefix + "/split/options"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path
}

func TestSplitHTTPOptionsSuccessEnvelope(t *testing.T) {
	f := newSplitFixture(t)
	req, baseline := f.eligibleRequirement("Add project filter", nil)
	agentID := testUUID(t, 4001)
	f.addAgent(SplitAgentCandidate{
		ID: agentID, Name: "Epic builder", TenantID: f.tenantA, WorkspaceID: f.wsA1,
		ScopeType: "workspace", ScopeID: f.wsA1, LifecycleStatus: "active",
		Visibility: "workspace", RestrictedCapable: true,
	})
	epicDefault := agentID
	f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 3, SplitPolicyConfig{
		Enabled: true,
		Agents:  SplitPolicyAgents{Epic: &epicDefault},
	})

	rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(f.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	if body["trace_id"] == "" {
		t.Fatalf("missing trace_id: %s", rec.Body.String())
	}
	if _, ok := body["allowed_actions"]; !ok {
		t.Fatalf("response missing allowed_actions key: %s", rec.Body.String())
	}
	var data SplitOptionsResponse
	raw, err := json.Marshal(body["data"])
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode options: %v body=%s", err, raw)
	}
	if !data.Allowed || len(data.Blockers) != 0 {
		t.Fatalf("allowed=%v blockers=%+v", data.Allowed, data.Blockers)
	}
	if data.SourceRev != req.Rev || data.BaselineID != baseline.ID {
		t.Fatalf("header mismatch: %+v", data)
	}
	if len(data.SnapshotHash) != 64 || data.PolicyRev != 3 {
		t.Fatalf("hash/policy mismatch: %+v", data)
	}
	if len(data.Steps) != 3 {
		t.Fatalf("steps = %+v, want 3", data.Steps)
	}
	if data.Steps[0].Kind != SplitKindEpic || data.Steps[0].DefaultAgentID == nil || *data.Steps[0].DefaultAgentID != agentID {
		t.Fatalf("epic step = %+v, want default %s", data.Steps[0], agentID)
	}
	if data.Steps[2].Kind != SplitKindIssue || data.Steps[2].ManualAllowed {
		t.Fatalf("issue step = %+v, want manual disabled without issue port", data.Steps[2])
	}
	if data.Prefill["title"] != "Add project filter" {
		t.Fatalf("prefill = %+v", data.Prefill)
	}
	if data.Existing == nil || data.Blockers == nil {
		t.Fatalf("arrays must not be null: %s", rec.Body.String())
	}
}

func splitDecodeOptionsData(t *testing.T, rec *httptest.ResponseRecorder) SplitOptionsResponse {
	t.Helper()
	body := decodeSuccess(t, rec, http.StatusOK)
	raw, err := json.Marshal(body["data"])
	if err != nil {
		t.Fatalf("marshal options data: %v", err)
	}
	var data SplitOptionsResponse
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode options data: %v body=%s", err, raw)
	}
	return data
}

func TestSplitHTTPOptionsExistingHopAuthorization(t *testing.T) {
	t.Run("requirement reader without epic read gets no epic", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("epic hop", nil)
		epic := f.seedEpic(req, baseline.ID, "Restricted Epic", TemplateStateInDevelopment)
		f.policies.Add(Policy{
			ID: testUUID(t, 4701), TenantID: f.tenantA, Scope: f.projAScope(),
			Action: PermEpicRead, SubjectKind: SubjectUser, SubjectID: f.memberA, Effect: EffectDeny,
		})
		f.audit.Reset()
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(f.memberA), "", nil)
		data := splitDecodeOptionsData(t, rec)
		if !data.Allowed {
			t.Fatalf("eligible source options allowed=false blockers=%+v", data.Blockers)
		}
		if len(data.Existing) != 0 {
			t.Fatalf("restricted epic leaked into existing: %+v", data.Existing)
		}
		splitAssertNoLeak(t, "restricted epic options", rec.Body.String(), epic.ID, "Restricted Epic")
		audits := splitFindAudits(f.audit.Records(), f.memberA, string(PermEpicRead), CodeNotFound)
		if len(audits) == 0 {
			t.Fatalf("missing epic.read denial audit: %+v", f.audit.Records())
		}
		for _, audit := range audits {
			if splitAuditContains(audit, epic.ID) || splitAuditContains(audit, "Restricted Epic") {
				t.Fatalf("epic denial audit leaked target: %+v", audit)
			}
		}
	})

	t.Run("requirement reader with epic read gets authorized epic", func(t *testing.T) {
		f := newSplitFixture(t)
		req, baseline := f.eligibleRequirement("epic control", nil)
		epic := f.seedEpic(req, baseline.ID, "Visible Epic", TemplateStateInDevelopment)
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(f.memberA), "", nil)
		data := splitDecodeOptionsData(t, rec)
		if len(data.Existing) != 1 || data.Existing[0].ID != epic.ID || data.Existing[0].Title != "Visible Epic" {
			t.Fatalf("authorized epic existing = %+v, want %s", data.Existing, epic.ID)
		}
		if denials := splitFindAudits(f.audit.Records(), f.memberA, string(PermEpicRead), CodeNotFound); len(denials) != 0 {
			t.Fatalf("authorized epic control wrote denials: %+v", denials)
		}
	})

	newStoryFixture := func(t *testing.T) (*splitFixture, StoryRecord) {
		t.Helper()
		f := newSplitFixtureWith(t, func(deps *SplitDeps) {
			deps.IssueSupported = func() bool { return true }
		})
		req, baseline := f.eligibleRequirement("story hop", nil)
		epic := f.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
		story := f.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
		return f, story
	}

	t.Run("story reader without linked project access gets no issue", func(t *testing.T) {
		f, story := newStoryFixture(t)
		issueID := f.seedIssue(f.projPriv, "Restricted Project Issue")
		if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, f.adminA, f.nextNow()); err != nil {
			t.Fatalf("apply links: %+v", err)
		}
		f.audit.Reset()
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceStory, story.ID, nil), humanP(f.memberA), "", nil)
		data := splitDecodeOptionsData(t, rec)
		if !data.Allowed {
			t.Fatalf("readable story options allowed=false blockers=%+v", data.Blockers)
		}
		if len(data.Existing) != 0 {
			t.Fatalf("hidden project issue leaked into existing: %+v", data.Existing)
		}
		if len(data.Steps) != 1 || data.Steps[0].Kind != SplitKindIssue || !data.Steps[0].ManualAllowed {
			t.Fatalf("hidden primary issue steps = %+v, want issue without sub_issue hint", data.Steps)
		}
		splitAssertNoLeak(t, "hidden issue options", rec.Body.String(), issueID, "Restricted Project Issue", f.projPriv)
		audits := splitFindAudits(f.audit.Records(), f.memberA, string(PermStoryRead), CodeNotFound)
		if len(audits) == 0 {
			t.Fatalf("missing story.read denial audit: %+v", f.audit.Records())
		}
		for _, audit := range audits {
			if splitAuditContains(audit, issueID) || splitAuditContains(audit, "Restricted Project Issue") {
				t.Fatalf("issue denial audit leaked target: %+v", audit)
			}
		}
	})

	t.Run("story reader with linked project access gets authorized issue", func(t *testing.T) {
		f, story := newStoryFixture(t)
		issueID := f.seedIssue(f.projA, "Visible Project Issue")
		if _, err := f.stories.ApplyLinks(f.ctx, f.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: issueID, Primary: true}, f.adminA, f.nextNow()); err != nil {
			t.Fatalf("apply links: %+v", err)
		}
		f.audit.Reset()
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceStory, story.ID, nil), humanP(f.memberA), "", nil)
		data := splitDecodeOptionsData(t, rec)
		if len(data.Existing) != 1 || data.Existing[0].ID != issueID || data.Existing[0].Title != "Visible Project Issue" {
			t.Fatalf("authorized issue existing = %+v, want %s", data.Existing, issueID)
		}
		if len(data.Steps) != 1 || data.Steps[0].Kind != SplitKindSubIssue || !data.Steps[0].ManualAllowed {
			t.Fatalf("authorized primary issue steps = %+v, want sub_issue", data.Steps)
		}
		if denials := splitFindAudits(f.audit.Records(), f.memberA, string(PermStoryRead), CodeNotFound); len(denials) != 0 {
			t.Fatalf("authorized issue control wrote denials: %+v", denials)
		}
	})
}

func TestSplitHTTPOptionsGuestsAndPAT(t *testing.T) {
	f := newSplitFixture(t)
	req, baseline := f.eligibleRequirement("Guest visible requirement", nil)

	principals := []struct {
		name string
		p    *middleware.Principal
	}{
		{name: "guest", p: humanP(f.guestA)},
		{name: "member PAT", p: patP(f.memberA)},
	}
	for _, tc := range principals {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), tc.p, "", nil)
			body := decodeSuccess(t, rec, http.StatusOK)
			dataEnv, ok := body["data"].(map[string]any)
			if !ok {
				t.Fatalf("missing data object: %s", rec.Body.String())
			}
			if dataEnv["allowed"] != true {
				t.Fatalf("allowed = %v, want true; body=%s", dataEnv["allowed"], rec.Body.String())
			}
			if dataEnv["baseline_id"] != baseline.ID {
				t.Fatalf("baseline_id = %v, want %s", dataEnv["baseline_id"], baseline.ID)
			}
		})
	}
}

func TestSplitHTTPOptionsRequestValidation(t *testing.T) {
	f := newSplitFixture(t)
	req, _ := f.eligibleRequirement("Validation requirement", nil)

	t.Run("unauthenticated", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), nil, "", nil)
		assertError(t, rec, http.StatusUnauthorized, CodeUnauthenticated)
	})

	t.Run("missing kind", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath("", req.ID, nil), humanP(f.memberA), "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "kind" {
			t.Fatalf("field = %q, want kind", e.Field)
		}
	})

	t.Run("missing id", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, "", nil), humanP(f.memberA), "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "id" {
			t.Fatalf("field = %q, want id", e.Field)
		}
	})

	t.Run("invalid kind", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath("widget", req.ID, nil), humanP(f.memberA), "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "kind" {
			t.Fatalf("field = %q, want kind", e.Field)
		}
	})

	t.Run("invalid uuid", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, "not-a-uuid", nil), humanP(f.memberA), "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "id" {
			t.Fatalf("field = %q, want id", e.Field)
		}
	})

	t.Run("invalid scope query", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, url.Values{
			"scope_kind": {"galaxy"},
			"tenant_id":  {f.tenantA},
		}), humanP(f.memberA), "", nil)
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	})

	t.Run("cross-tenant requested scope", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, url.Values{
			"scope_kind":   {"project"},
			"tenant_id":    {f.tenantB},
			"workspace_id": {f.wsB1},
			"project_id":   {f.projB},
		}), humanP(f.memberA), "", nil)
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), req.ID) || strings.Contains(rec.Body.String(), req.Title) || strings.Contains(rec.Body.String(), f.projB) {
			t.Fatalf("cross-tenant denial leaked source info: %s", rec.Body.String())
		}
		if e.TraceID == "" {
			t.Fatalf("missing trace id")
		}
		audits := splitFindAudits(f.audit.Records(), f.memberA, "", CodeNotFound)
		if len(audits) == 0 {
			t.Fatalf("expected a denial audit for cross-tenant requested scope: %+v", f.audit.Records())
		}
		for _, a := range audits {
			if splitAuditContains(a, req.ID) || splitAuditContains(a, f.tenantB) || splitAuditContains(a, f.projB) {
				t.Fatalf("audit leaked foreign identifiers: %+v", a)
			}
		}
	})
}

func TestSplitHTTPOptionsHiddenAndBlocked(t *testing.T) {
	f := newSplitFixture(t)
	req, _ := f.eligibleRequirement("Hidden requirement", nil)

	t.Run("cross-tenant hidden", func(t *testing.T) {
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(f.outsiderB), "", nil)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), req.ID) || strings.Contains(rec.Body.String(), req.Title) || strings.Contains(rec.Body.String(), f.tenantA) {
			t.Fatalf("cross-tenant 404 leaked source info: %s", rec.Body.String())
		}
		audits := splitFindAudits(f.audit.Records(), f.outsiderB, "", CodeNotFound)
		if len(audits) == 0 {
			t.Fatalf("expected cross-tenant loader miss audit: %+v", f.audit.Records())
		}
		for _, a := range audits {
			if splitAuditContains(a, req.ID) || splitAuditContains(a, f.tenantA) {
				t.Fatalf("audit leaked foreign identifiers: %+v", a)
			}
		}
	})

	t.Run("cross-project hidden", func(t *testing.T) {
		f.audit.Reset()
		otherA := testUUID(t, 4901)
		f.dir.AddMembership(MembershipRecord{TenantID: f.tenantA, UserID: otherA, Role: "member"})
		f.dir.AddWorkspaceMember(f.wsA1, otherA, "member")
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(otherA), "", nil)
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), req.ID) || strings.Contains(rec.Body.String(), req.Title) {
			t.Fatalf("hidden object 404 leaked source info: %s", rec.Body.String())
		}
		if e.Code != CodeNotFound {
			t.Fatalf("code = %q", e.Code)
		}
		if len(splitFindAudits(f.audit.Records(), otherA, "", CodeNotFound)) == 0 {
			t.Fatalf("expected hidden denial audit: %+v", f.audit.Records())
		}
	})

	t.Run("blocked but readable", func(t *testing.T) {
		draft := f.seedRequirement("Draft requirement", f.template, TemplateStateDraft, nil)
		rec := f.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, draft.ID, nil), humanP(f.memberA), "", nil)
		body := decodeSuccess(t, rec, http.StatusOK)
		dataEnv, ok := body["data"].(map[string]any)
		if !ok {
			t.Fatalf("missing data object: %s", rec.Body.String())
		}
		if dataEnv["allowed"] != false {
			t.Fatalf("allowed = %v, want false; body=%s", dataEnv["allowed"], rec.Body.String())
		}
		blockers, ok := dataEnv["blockers"].([]any)
		if !ok || len(blockers) == 0 {
			t.Fatalf("expected blockers: %s", rec.Body.String())
		}
	})

	t.Run("unknown route", func(t *testing.T) {
		rec := f.do(http.MethodGet, APIPrefix+"/split/unknown", humanP(f.memberA), "", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
	})
}
