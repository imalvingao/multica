package collabv1

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestHandoverCompletionEmitsSingleRequirementTransitionEvent(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
	id, rev := h.createApprovedRequirement(t, h.memberA, "Handover event item", roles)

	events := currentRequirementEvents(t, h)
	if len(events) != 3 {
		t.Fatalf("events after create+review+approve = %d, want 3", len(events))
	}

	// Creating the handover locks the requirement without changing state, so
	// only handover.* events are emitted; no duplicate requirement transition.
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"hand off","receivers":[{"kind":"user","id":"`+h.memberA+`"},{"kind":"user","id":"`+h.leadA+`"}]}`, rev)
	locked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	handoverID, _ := locked["handover_id"].(string)
	if handoverID == "" || locked["state"] != "approved" || locked["handover_locked"] != true {
		t.Fatalf("handover transition response = %#v", locked)
	}
	if got := len(currentRequirementEvents(t, h)); got != 3 {
		t.Fatalf("handover creation emitted requirement event: count = %d", got)
	}
	if handoverEvents := eventsFor(t, h.handoverStore, h.tenantA, id); len(handoverEvents) == 0 || handoverEvents[len(handoverEvents)-1].Type != "handover.created" {
		t.Errorf("handover created event missing: %#v", handoverEvents)
	}

	// Partial acceptance does not change requirement state or emit a
	// requirement transition.
	rec = h.decideHandover(t, h.memberA, handoverID, "accept", "looks good", "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != HandoverStatusPartiallyAccepted {
		t.Fatalf("partial decision = %#v", partial)
	}
	if got := len(currentRequirementEvents(t, h)); got != 3 {
		t.Fatalf("partial accept emitted requirement event: count = %d", got)
	}

	// If the lifecycle event append fails, completion rolls back the
	// requirement state, lock release, note, and handover decision.
	notesBefore, _ := h.noteStore.ListByRequirement(t.Context(), h.tenantA, id, true)
	h.events.Err = errors.New("event store unavailable")
	rec = h.decideHandover(t, h.leadA, handoverID, "accept", "received", "2")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	h.events.Err = nil
	stillLocked := requirementData(t, h.getRequirement(t, h.memberA, id))
	if stillLocked["state"] != "approved" || stillLocked["handover_locked"] != true {
		t.Errorf("failed completion mutated requirement = %#v", stillLocked)
	}
	detailRec := h.do(http.MethodGet, APIPrefix+"/handovers/"+handoverID, h.leadA, "", nil)
	detail := requirementData(t, decodeSuccess(t, detailRec, http.StatusOK))
	if detail["status"] != HandoverStatusPartiallyAccepted {
		t.Errorf("failed completion mutated handover = %#v", detail)
	}
	if notesAfter, _ := h.noteStore.ListByRequirement(t.Context(), h.tenantA, id, true); len(notesAfter) != len(notesBefore) {
		t.Errorf("failed completion left orphan note: before=%d after=%d", len(notesBefore), len(notesAfter))
	}
	if got := len(currentRequirementEvents(t, h)); got != 3 {
		t.Fatalf("failed completion emitted requirement event: count = %d", got)
	}

	// Final acceptance emits exactly one requirement transitioned event with the
	// handover and note references.
	rec = h.decideHandover(t, h.leadA, handoverID, "accept", "received", "2")
	accepted := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if accepted["status"] != HandoverStatusAccepted {
		t.Fatalf("final decision = %#v", accepted)
	}
	events = currentRequirementEvents(t, h)
	if len(events) != 4 {
		t.Fatalf("events after final accept = %d, want 4", len(events))
	}
	completed := events[3]
	if completed.Type != RequirementEventTransitioned || completed.Action != RequirementActionTransitioned {
		t.Errorf("completed event type/action = %q/%q", completed.Type, completed.Action)
	}
	if completed.FromState != "approved" || completed.ToState != "closed" {
		t.Errorf("completed states = %s -> %s", completed.FromState, completed.ToState)
	}
	if completed.HandoverID != handoverID {
		t.Errorf("completed handover_id = %q, want %s", completed.HandoverID, handoverID)
	}
	if completed.NoteID == "" {
		t.Errorf("completed event missing note_id")
	}
	if completed.Reopen {
		t.Errorf("handover completion marked reopen")
	}
	if completed.Actor.Type != "user" || completed.Actor.ID.String() != h.leadA {
		t.Errorf("completed actor = %+v, want %s", completed.Actor, h.leadA)
	}
	if !containsEventField(completed.ChangedFields, "state") {
		t.Errorf("completed changed_fields = %#v, want state", completed.ChangedFields)
	}
	payload := RequirementEventPayload(completed)
	if payload["handover_id"] != handoverID || payload["note_id"] != completed.NoteID {
		t.Errorf("completed payload refs = %#v", payload)
	}
	refs := RequirementEventRefs(completed)
	if refs["requirement_id"] != id || refs["handover_id"] != handoverID || refs["note_id"] != completed.NoteID {
		t.Errorf("completed refs = %#v", refs)
	}
	if got := strings.Join(RequirementEventPayload(completed)["changed_fields"].([]string), ","); !strings.Contains(got, "state") {
		t.Errorf("payload changed_fields = %q", got)
	}
}
