package collabv1

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func currentRequirementEvents(t *testing.T, h *reqHarness) []RequirementEvent {
	t.Helper()
	return h.events.Events()
}

func TestRequirementLifecycleEmitsProcessEvents(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Original title",
		"owner":    h.memberA,
		"priority": "low",
		"values":   map[string]any{"category": "feature"},
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
	})
	id := created["id"].(string)

	events := currentRequirementEvents(t, h)
	if len(events) != 1 {
		t.Fatalf("after create events = %d, want 1", len(events))
	}
	createEvent := events[0]
	if createEvent.Type != RequirementEventUpdated || createEvent.Action != RequirementActionCreated {
		t.Errorf("create event type/action = %q/%q", createEvent.Type, createEvent.Action)
	}
	if createEvent.Requirement.ID != id || createEvent.FromState != "" || createEvent.ToState != "draft" {
		t.Errorf("create event identity = %+v", createEvent)
	}
	if got := strings.Join(createEvent.ChangedFields, ","); got != "owner,priority,title,values.category,values.due,values.estimate,values.is_urgent" {
		t.Errorf("create changed_fields = %q", got)
	}
	if createEvent.Actor.Type != "user" || createEvent.Actor.ID.String() != h.memberA {
		t.Errorf("create actor = %+v", createEvent.Actor)
	}
	if createEvent.OccurredAt.IsZero() {
		t.Errorf("create occurred_at is zero")
	}
	createPayload := RequirementEventPayload(createEvent)
	if createPayload["action"] != RequirementActionCreated || createPayload["rev"] != int64(1) {
		t.Errorf("create payload = %#v", createPayload)
	}
	if createPayload["from_state"] != "" || createPayload["to_state"] != "draft" || createPayload["state"] != "draft" {
		t.Errorf("create payload states = %#v", createPayload)
	}
	if _, hasOwner := createPayload["owner"]; hasOwner {
		t.Errorf("create payload must not expose top-level recipient key owner: %#v", createPayload)
	}
	snapshot, _ := createPayload["requirement"].(map[string]any)
	if snapshot["id"] != id || snapshot["owner"] != h.memberA || snapshot["title"] != "Original title" {
		t.Errorf("create payload requirement snapshot = %#v", snapshot)
	}
	refs := RequirementEventRefs(createEvent)
	if refs["requirement_id"] != id || len(refs) != 1 {
		t.Errorf("create refs = %#v", refs)
	}

	// PATCH emits an updated event with the changed field paths.
	rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA,
		`{"title":"Renamed title","owner":null,"priority":"urgent","values":{"category":"feature","estimate":8,"tags":["backend"]}}`, "1")
	patchedBody := decodeSuccess(t, rec, http.StatusOK)
	patched := requirementData(t, patchedBody)
	if patched["rev"] != float64(2) || patched["title"] != "Renamed title" {
		t.Fatalf("patched requirement = %#v", patched)
	}
	events = currentRequirementEvents(t, h)
	if len(events) != 2 {
		t.Fatalf("after patch events = %d, want 2", len(events))
	}
	updateEvent := events[1]
	if updateEvent.Type != RequirementEventUpdated || updateEvent.Action != RequirementActionUpdated {
		t.Errorf("update event type/action = %q/%q", updateEvent.Type, updateEvent.Action)
	}
	if got := strings.Join(updateEvent.ChangedFields, ","); got != "title,owner,priority,values.category,values.estimate,values.tags" {
		t.Errorf("update changed_fields = %q", got)
	}
	if updateEvent.Requirement.Rev != 2 || updateEvent.FromState != "draft" || updateEvent.ToState != "draft" {
		t.Errorf("update event record = %+v", updateEvent)
	}
	if updateEvent.TraceID == "" || updateEvent.TraceID != rec.Header().Get(HeaderTraceID) {
		t.Errorf("update trace id = %q, response header = %q", updateEvent.TraceID, rec.Header().Get(HeaderTraceID))
	}
	updatePayload := RequirementEventPayload(updateEvent)
	if updatePayload["action"] != RequirementActionUpdated || updatePayload["title"] != "Renamed title" {
		t.Errorf("update payload = %#v", updatePayload)
	}
	if updatePayload["rev"] != int64(2) {
		t.Errorf("update payload rev = %#v", updatePayload["rev"])
	}

	// An illegal transition emits no event and leaves the requirement intact.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"baseline_confirmed"}`, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if got := len(currentRequirementEvents(t, h)); got != 2 {
		t.Fatalf("illegal transition emitted event, count = %d", got)
	}
	afterRejected := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterRejected["state"] != "draft" || afterRejected["rev"] != float64(2) {
		t.Errorf("illegal transition mutated requirement = %#v", afterRejected)
	}

	// A legal transition emits demand.requirement.transitioned.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"in_progress"}`, "2")
	transitionBody := decodeSuccess(t, rec, http.StatusOK)
	transitioned := requirementData(t, transitionBody)
	events = currentRequirementEvents(t, h)
	if len(events) != 3 {
		t.Fatalf("after transition events = %d, want 3", len(events))
	}
	transitionEvent := events[2]
	if transitionEvent.Type != RequirementEventTransitioned || transitionEvent.Action != RequirementActionTransitioned {
		t.Errorf("transition event type/action = %q/%q", transitionEvent.Type, transitionEvent.Action)
	}
	if transitionEvent.Requirement.ID != id || transitionEvent.FromState != "draft" || transitionEvent.ToState != transitioned["state"] {
		t.Errorf("transition event states = %+v", transitionEvent)
	}
	if transitionEvent.Reopen {
		t.Errorf("forward transition marked reopen")
	}
	if transitionEvent.NoteID != "" || transitionEvent.HandoverID != "" {
		t.Errorf("plain transition note/handover = %q/%q", transitionEvent.NoteID, transitionEvent.HandoverID)
	}
	if transitionEvent.Actor.ID.String() != h.memberA || transitionEvent.Actor.Type != "user" {
		t.Errorf("transition actor = %+v", transitionEvent.Actor)
	}
	if !containsEventField(transitionEvent.ChangedFields, "state") {
		t.Errorf("transition changed_fields = %#v, want state", transitionEvent.ChangedFields)
	}
	transitionPayload := RequirementEventPayload(transitionEvent)
	if transitionPayload["from_state"] != "draft" || transitionPayload["to_state"] != "in_progress" ||
		transitionPayload["reopen"] != false || transitionPayload["state_category"] != "status_changed" {
		t.Errorf("transition payload = %#v", transitionPayload)
	}

	// Archiving emits an updated event with action archived.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "3")
	decodeSuccess(t, rec, http.StatusOK)
	events = currentRequirementEvents(t, h)
	if len(events) != 4 {
		t.Fatalf("after archive events = %d, want 4", len(events))
	}
	archiveEvent := events[3]
	if archiveEvent.Type != RequirementEventUpdated || archiveEvent.Action != RequirementActionArchived {
		t.Errorf("archive event type/action = %q/%q", archiveEvent.Type, archiveEvent.Action)
	}
	if !reflect.DeepEqual(archiveEvent.ChangedFields, []string{"archived"}) {
		t.Errorf("archive changed_fields = %#v", archiveEvent.ChangedFields)
	}
	if !archiveEvent.Requirement.Archived() {
		t.Errorf("archive event record not archived")
	}
}

func TestRequirementTransitionCommentAndReopenEvents(t *testing.T) {
	h := newReqHarness(t)
	cfg := requirementConfig(t)
	for i := range cfg.States {
		if cfg.States[i].Code == "done" {
			cfg.States[i].Code = "closed"
			cfg.States[i].Name = "Closed"
			cfg.States[i].Terminal = false
		}
	}
	for i := range cfg.Edges {
		if cfg.Edges[i].From == "draft" && cfg.Edges[i].To == "in_progress" {
			cfg.Edges[i].CommentRequired = true
		}
		if cfg.Edges[i].From == "done" {
			cfg.Edges[i].From = "closed"
		}
		if cfg.Edges[i].To == "done" {
			cfg.Edges[i].To = "closed"
			cfg.Edges[i].HandoverRequired = false
			cfg.Edges[i].ReceiverScope = nil
			cfg.Edges[i].CommentRequired = true
		}
	}
	cfg.Edges = append(cfg.Edges, EdgeDef{
		From: "closed", To: "in_progress", Label: "Reopen",
		RequiredFields: []string{}, Defaults: map[string]any{},
		EditableFields: []string{"title"},
	})
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Commented workflow", cfg)

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Reopen item",
		"owner": h.memberA, "priority": "low", "values": map[string]any{"category": "feature"},
	})
	id := created["id"].(string)

	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"in_progress","comment":"  start work  "}`, "1")
	firstTransition := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	notes := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK))
	if len(notes) != 1 {
		t.Fatalf("transition notes = %#v, want 1", notes)
	}
	noteID, _ := notes[0]["id"].(string)
	events := currentRequirementEvents(t, h)
	if len(events) != 2 {
		t.Fatalf("events after first transition = %d, want 2", len(events))
	}
	first := events[1]
	if first.Type != RequirementEventTransitioned || first.NoteID != noteID || first.Reopen {
		t.Errorf("first transition event = %+v, want note %s", first, noteID)
	}
	if first.ToState != firstTransition["state"] || first.ToState != "in_progress" {
		t.Errorf("first transition to_state = %q", first.ToState)
	}
	refs := RequirementEventRefs(first)
	if refs["requirement_id"] != id || refs["note_id"] != noteID {
		t.Errorf("first transition refs = %#v", refs)
	}

	// Move to the closed state, then reopen with a comment.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"closed","comment":"closing"}`, "2")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"in_progress","comment":"  reopen after verification  "}`, "3")
	reopened := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reopened["state"] != "in_progress" {
		t.Fatalf("reopened state = %v", reopened["state"])
	}
	events = currentRequirementEvents(t, h)
	if len(events) != 4 {
		t.Fatalf("events after reopen = %d, want 4", len(events))
	}
	reopenEvent := events[3]
	if reopenEvent.Type != RequirementEventTransitioned || !reopenEvent.Reopen {
		t.Errorf("reopen event = %+v", reopenEvent)
	}
	if reopenEvent.FromState != "closed" || reopenEvent.ToState != "in_progress" {
		t.Errorf("reopen states = %s -> %s", reopenEvent.FromState, reopenEvent.ToState)
	}
	if reopenEvent.NoteID == "" {
		t.Errorf("reopen event missing note_id")
	}
	payload := RequirementEventPayload(reopenEvent)
	if payload["reopen"] != true || payload["from_state"] != "closed" || payload["to_state"] != "in_progress" {
		t.Errorf("reopen payload = %#v", payload)
	}
	if payload["note_id"] != reopenEvent.NoteID {
		t.Errorf("reopen payload note_id = %#v", payload["note_id"])
	}
	refs = RequirementEventRefs(reopenEvent)
	if refs["note_id"] != reopenEvent.NoteID {
		t.Errorf("reopen refs = %#v", refs)
	}
}

func TestRequirementEventFailureRollsBackMemoryWrites(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))
	h.events.Err = errors.New("event store unavailable")

	// Failed create leaves no requirement row and no event.
	rec := h.postRequirement(t, h.memberA, h.nextKey("req-create-fail"), map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Should not persist",
		"owner": h.memberA, "priority": "low", "values": map[string]any{"category": "feature"},
	})
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if items := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "")); len(items) != 0 {
		t.Fatalf("failed create persisted requirements = %#v", items)
	}
	if got := len(currentRequirementEvents(t, h)); got != 0 {
		t.Fatalf("failed create left events = %d", got)
	}

	h.events.Err = nil
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Stable item",
		"owner": h.memberA, "priority": "low", "values": map[string]any{"category": "feature"},
	})
	id := created["id"].(string)
	before := requirementData(t, h.getRequirement(t, h.memberA, id))
	eventsBefore := len(currentRequirementEvents(t, h))

	h.events.Err = errors.New("event store unavailable")
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Should not persist"}`, "1")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	afterPatch := requirementData(t, h.getRequirement(t, h.memberA, id))
	if !reflect.DeepEqual(afterPatch, before) {
		t.Errorf("failed patch mutated requirement: before=%#v after=%#v", before, afterPatch)
	}
	if got := len(currentRequirementEvents(t, h)); got != eventsBefore {
		t.Errorf("failed patch emitted event: %d -> %d", eventsBefore, got)
	}

	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"in_progress","comment":"should not persist"}`, "1")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	afterTransition := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterTransition["state"] != "draft" || afterTransition["rev"] != float64(1) {
		t.Errorf("failed transition mutated requirement = %#v", afterTransition)
	}
	if notes := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK)); len(notes) != 0 {
		t.Errorf("failed transition left orphan notes = %#v", notes)
	}

	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "1")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	afterArchive := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterArchive["archived"] != false || afterArchive["rev"] != float64(1) {
		t.Errorf("failed archive mutated requirement = %#v", afterArchive)
	}
	if got := len(currentRequirementEvents(t, h)); got != eventsBefore {
		t.Errorf("failed writes emitted events: count = %d, want %d", got, eventsBefore)
	}
}

func TestRequirementEventPayloadIgnoresUnknownTypeAndNormalizesChangedFields(t *testing.T) {
	rec := RequirementRecord{
		ID: "11111111-1111-4111-8111-111111111111", Type: "requirement",
		Scope: Scope{Kind: ScopeKindTenant, TenantID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"},
		Title: "Title", Owner: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", State: "draft", Rev: 1,
	}
	ev := RequirementEvent{
		Type: RequirementEventUpdated, Action: RequirementActionUpdated,
		Requirement: rec, ChangedFields: []string{"title", "owner", "title"},
	}
	payload := RequirementEventPayload(ev)
	if got := payload["changed_fields"]; !reflect.DeepEqual(got, []string{"owner", "title", "title"}) {
		t.Errorf("changed_fields = %#v", got)
	}
	if payload["to_state"] != "draft" || payload["from_state"] != "" {
		t.Errorf("payload defaults = %#v", payload)
	}
	if _, ok := payload["reopen"]; ok {
		t.Errorf("updated payload unexpectedly carries reopen")
	}
	if RequirementEventPayload(ev)["requirement"].(map[string]any)["owner"] != rec.Owner {
		t.Errorf("nested requirement owner missing")
	}
}

func containsEventField(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
