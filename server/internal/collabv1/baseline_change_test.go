package collabv1

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type baselineHarness struct {
	*reqHarness
	baseStore   *MemoryBaselineStore
	changeStore *MemoryChangeStore
	events      *MemoryEventStore
	baseSvc     *BaselineService
	changeSvc   *ChangeService
}

func newBaselineHarness(t *testing.T) *baselineHarness {
	t.Helper()
	h := &baselineHarness{reqHarness: newReqHarness(t)}
	h.events = NewMemoryEventStore()
	h.baseStore = NewMemoryBaselineStore(h.reqStore, h.events)
	h.changeStore = NewMemoryChangeStore()
	h.reqSvc.Baselines = h.baseStore
	h.baseSvc = RegisterBaselineRoutes(h.rt, BaselineDeps{Requirements: h.reqStore, Baselines: h.baseStore, Reviews: h.revStore, Templates: h.store})
	h.changeSvc = RegisterChangeRoutes(h.rt, ChangeDeps{Requirements: h.reqStore, Baselines: h.baseStore, Changes: h.changeStore})
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	var tick atomic.Int64
	tick.Store(100)
	now := func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Second) }
	h.baseSvc.Now = now
	h.changeSvc.Now = now
	return h
}

func (h *baselineHarness) postJSON(t *testing.T, path, user string, payload any, ifMatch string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+path, user, jsonBody(payload), writeHeaders(h.nextKey("bl"), ifMatch))
	return decodeSuccess(t, rec, http.StatusCreated)
}

func (h *baselineHarness) createChange(t *testing.T, user, fromID, kind string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/changes", user, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "from_id": fromID, "kind": kind,
		"reason": "Customer request changed the delivery scope",
		"delta":  map[string]any{"scope_boundary": "Add export support"},
		"impact": map[string]any{"affected_acceptance_criteria": []any{"export works"}, "affected_duration": "2 days"},
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("chg-create")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *baselineHarness) advanceChange(t *testing.T, user, id string, rev float64) map[string]any {
	t.Helper()
	for _, state := range []string{"assessing", "pending_confirm"} {
		rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/changes/"+id, user,
			jsonBody(map[string]any{"state": state}), fmt.Sprint(int64(rev)))
		body := decodeSuccess(t, rec, http.StatusOK)
		rev = requirementData(t, body)["rev"].(float64)
	}
	return h.getChange(t, user, id)
}

func (h *baselineHarness) getChange(t *testing.T, user, id string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/changes/"+id, user, "", nil)
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func (h *baselineHarness) setupRequirement(t *testing.T, cfg TemplateConfig) map[string]any {
	t.Helper()
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Baseline workflow", cfg)
	return h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Audit export",
		"owner": h.memberA, "priority": "high",
		"values": map[string]any{"category": "feature", "goal": "Let auditors export", "expected_at": "2027-01-15"},
		"roles":  []any{map[string]any{"role": "reviewer", "users": []any{h.memberA}}},
	})
}

func (h *baselineHarness) passReview(t *testing.T, reqID, user string) {
	t.Helper()
	req := requirementData(t, h.getRequirement(t, user, reqID))
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", user,
		jsonBody(map[string]any{"result": "passed", "opinion": "Baseline scope and acceptance reviewed"}), fmt.Sprint(int64(req["rev"].(float64))))
	decodeSuccess(t, rec, http.StatusCreated)
}

func (h *baselineHarness) createAndConfirmBaseline(t *testing.T, reqID string) map[string]any {
	t.Helper()
	draft := requirementData(t, h.postJSON(t, "/baselines", h.memberA, map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed",
		"snapshot": map[string]any{
			"scope_boundary": "Audit export only", "acceptance_criteria": []any{"CSV export verified"},
			"priority": "high", "constraints": []any{"No schema rewrite"}, "related_roles": []any{"reviewer"},
			"dependency_risks": []any{"Event retention"}, "expected_time": "2027-01-15", "handover_target": "baseline_confirmed",
		},
		"acceptance_refs": []any{map[string]any{"kind": "final_acceptance", "criteria": "Export reviewed", "assignee": h.memberA}},
	}, ""))
	id := draft["id"].(string)
	h.passReview(t, reqID, h.memberA)
	rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA,
		jsonBody(map[string]any{"proof": map[string]any{"type": "file", "ref": "baseline-proof-1", "note": "Signed"}}),
		writeHeaders(h.nextKey("confirm"), "1"))
	confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	return confirmed
}

func TestBaselineChangeLifecycleMemory(t *testing.T) {
	h := newBaselineHarness(t)
	cfg := requirementConfig(t)
	cfg.States = append(cfg.States, StateDef{Code: "closed", Name: "Closed", EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
	cfg.Edges = append(cfg.Edges,
		EdgeDef{From: "baseline_confirmed", To: "closed", Label: "Close", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
		EdgeDef{From: "closed", To: "draft", Label: "Reopen", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
	)
	req := h.setupRequirement(t, cfg)
	reqID := req["id"].(string)

	// Domain boundary: architecture/development fields are rejected.
	rec := h.do(http.MethodPost, APIPrefix+"/baselines", h.memberA, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed",
		"snapshot": map[string]any{"architecture_design": "microservices"},
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("bad")})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Baseline gate: unconfirmed baseline blocks transition into baseline_confirmed.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "baseline_confirmed"}), fmt.Sprint(int64(req["rev"].(float64))))
	e := assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Message == "" {
		t.Fatal("baseline gate error must have a reason")
	}

	draft := requirementData(t, h.postJSON(t, "/baselines", h.memberA, map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed",
		"snapshot": map[string]any{
			"scope_boundary": "Audit export only", "acceptance_criteria": []any{"CSV verified"},
			"constraints": []any{"No schema rewrite"}, "related_roles": []any{"reviewer"},
			"dependency_risks": []any{"Event retention"},
		},
	}, ""))
	id := draft["id"].(string)
	if draft["state"] != "draft" {
		t.Fatalf("draft state = %v", draft["state"])
	}
	// Draft baseline does not satisfy the gate.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "baseline_confirmed"}), fmt.Sprint(int64(req["rev"].(float64))))
	assertError(t, rec, http.StatusConflict, CodeBaselineRequired)

	// Initial confirmation requires a passed review record and emits nothing on failure.
	rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA,
		jsonBody(map[string]any{"proof": map[string]any{"type": "file", "ref": "proof-1"}}),
		writeHeaders(h.nextKey("confirm-no-review"), "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
	if len(h.events.Events()) != 0 || requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != nil {
		t.Fatalf("failed confirmation emitted events or moved pointer")
	}
	h.passReview(t, reqID, h.memberA)

	// Confirm baseline.
	rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA,
		jsonBody(map[string]any{"proof": map[string]any{"type": "file", "ref": "proof-1"}}),
		writeHeaders(h.nextKey("confirm"), "1"))
	confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if confirmed["no"].(float64) != 1 || confirmed["baseline_id"] != id || confirmed["event_id"] == "" {
		t.Fatalf("confirmed baseline = %#v", confirmed)
	}
	if len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
		t.Fatalf("event/outbox after confirm = %d/%d", len(h.events.Events()), len(h.events.Outbox()))
	}
	ev := h.events.Events()[0]
	if ev.Type != "demand.baseline.confirmed" || ev.Source != "demand" || ev.Seq != 1 || ev.Payload["baseline_id"] != id {
		t.Fatalf("baseline event = %#v", ev)
	}
	req = requirementData(t, h.getRequirement(t, h.memberA, reqID))
	if req["current_baseline"] != id {
		t.Fatalf("requirement current_baseline = %v", req["current_baseline"])
	}

	// Confirmed baseline is immutable: second confirmation conflicts.
	rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA,
		jsonBody(map[string]any{"proof": map[string]any{"type": "file", "ref": "proof-2"}}),
		writeHeaders(h.nextKey("confirm2"), "1"))
	if rec.Code < 400 {
		t.Fatalf("reconfirm status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Gate passes after confirmation.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "baseline_confirmed"}), fmt.Sprint(int64(req["rev"].(float64))))
	moved := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	_ = moved

	// Change in draft/assessing does not move baseline or emit events.
	ch := h.createChange(t, h.memberA, id, "standard")
	chID := ch["id"].(string)
	if ch["state"] != "draft" || len(h.events.Events()) != 1 {
		t.Fatalf("change draft = %#v events=%d", ch, len(h.events.Events()))
	}
	// Impact assessment is recordable.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/changes/"+chID, h.memberA,
		jsonBody(map[string]any{"state": "assessing", "impact": map[string]any{"affected_epics": []any{"epic-1"}, "affected_iterations": []any{"iter-1"}}}), "1")
	assessed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if assessed["state"] != "assessing" || assessed["impact"] == nil {
		t.Fatalf("assessed change = %#v", assessed)
	}
	// Reject path has no effect.
	ch2 := h.createChange(t, h.memberA, id, "standard")
	ch2ID := ch2["id"].(string)
	h.advanceChange(t, h.memberA, ch2ID, 1)
	rec = h.do(http.MethodPost, APIPrefix+"/changes/"+ch2ID+"/decide", h.memberA,
		jsonBody(map[string]any{"result": "rejected", "proof": map[string]any{"type": "text", "ref": "Not needed"}}),
		writeHeaders(h.nextKey("reject"), "3"))
	rejected := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rejected["state"] != "rejected" || len(h.events.Events()) != 1 || requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != id {
		t.Fatalf("rejected change mutated state: %#v", rejected)
	}
	// Archive is soft and emits no event.
	ch3 := h.createChange(t, h.memberA, id, "standard")
	ch3ID := ch3["id"].(string)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/changes/"+ch3ID, h.adminA, "", "1")
	archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archived["archived"] != true || len(h.events.Events()) != 1 {
		t.Fatalf("archived change = %#v events=%d", archived, len(h.events.Events()))
	}
	if _, err := h.changeStore.GetByID(t.Context(), ch3ID); err != nil {
		t.Fatalf("archived change physically removed: %+v", err)
	}

	// Approve change creates a new baseline version, moves pointer, retains old version.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/changes/"+chID, h.memberA,
		jsonBody(map[string]any{"state": "pending_confirm"}), "2")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodPost, APIPrefix+"/changes/"+chID+"/decide", h.memberA,
		jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "change-proof"}}),
		writeHeaders(h.nextKey("approve"), "3"))
	approved := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	newID, _ := approved["baseline_id"].(string)
	if newID == "" || newID == id || approved["state"] != "confirmed" {
		t.Fatalf("approved change = %#v", approved)
	}
	if len(h.events.Events()) != 2 || len(h.events.Outbox()) != 2 {
		t.Fatalf("event/outbox after approve = %d/%d", len(h.events.Events()), len(h.events.Outbox()))
	}
	if requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != newID {
		t.Fatalf("pointer not moved to new baseline")
	}
	old, err := h.baseStore.GetByID(t.Context(), id)
	if err != nil || old.State != "superseded" {
		t.Fatalf("old baseline = %+v err=%v", old, err)
	}
	// Temporary insertion / hotfix also emit events and patch versions.
	for i, kind := range []string{"temporary_insertion", "production_hotfix"} {
		currentID := requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"].(string)
		c := h.createChange(t, h.memberA, currentID, kind)
		cid := c["id"].(string)
		h.advanceChange(t, h.memberA, cid, 1)
		rec := h.do(http.MethodPost, APIPrefix+"/changes/"+cid+"/decide", h.memberA,
			jsonBody(map[string]any{"result": "approve", "proof": map[string]any{"type": "pr", "ref": "123"}}),
			writeHeaders(h.nextKey("approve-"+kind), "3"))
		out := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if out["baseline_id"] == "" || out["baseline_id"] == currentID {
			t.Fatalf("%s did not create new baseline: %#v", kind, out)
		}
		if len(h.events.Events()) != 3+i {
			t.Fatalf("%s event count = %d", kind, len(h.events.Events()))
		}
		last := h.events.Events()[len(h.events.Events())-1]
		if last.Payload["change_kind"] != kind {
			t.Fatalf("%s event payload = %#v", kind, last.Payload)
		}
	}

	// Reopen requires permission and leaves an audit mark.
	fresh := requirementData(t, h.getRequirement(t, h.memberA, reqID))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "closed"}), fmt.Sprint(int64(fresh["rev"].(float64))))
	// State is baseline_confirmed; transition to done requires no extra fields.
	doneBody := decodeSuccess(t, rec, http.StatusOK)
	doneRev := requirementData(t, doneBody)["rev"].(float64)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "draft"}), fmt.Sprint(int64(doneRev)))
	reopened := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reopened["state"] != "draft" {
		t.Fatalf("reopened state = %v", reopened["state"])
	}
	foundReopen := false
	for _, a := range h.audit.Records() {
		if a.Action == "requirement.transition" && a.TargetID == reqID {
			if m, ok := a.Metadata["reopen"].(bool); ok && m {
				foundReopen = true
			}
		}
	}
	if !foundReopen {
		t.Fatalf("reopen audit marker missing: %#v", h.audit.Records())
	}
}
