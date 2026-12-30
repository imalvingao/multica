package trace

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

func requirementLifecycleEventFixture(f *traceFixture, typ, action, fromState, toState string, reopen bool, noteID, handoverID string) collabv1.RequirementEvent {
	rec := collabv1.RequirementRecord{
		ID:              f.reqA,
		Type:            "requirement",
		Scope:           f.scopeProjectA(),
		TemplateID:      f.requirementTemplateID(),
		TemplateVersion: 1,
		TemplateRev:     1,
		Title:           "Audit export",
		Owner:           f.memberA,
		Priority:        "high",
		Values:          map[string]any{"goal": "Export audit trail"},
		State:           toState,
		Rev:             2,
		CreatedBy:       f.memberA,
		UpdatedBy:       f.memberA,
		CreatedAt:       traceBaseTime,
		UpdatedAt:       traceBaseTime.Add(time.Minute),
	}
	return collabv1.RequirementEvent{
		Type:          typ,
		Action:        action,
		Requirement:   rec,
		FromState:     fromState,
		ToState:       toState,
		ChangedFields: []string{"state"},
		NoteID:        noteID,
		HandoverID:    handoverID,
		Reopen:        reopen,
		Actor: collabv1.EventActor{
			Type: "user",
			ID:   uuid.MustParse(f.memberA),
		},
		OccurredAt: traceBaseTime.Add(time.Minute),
		TraceID:    traceUUID(9910),
	}
}

func (f *traceFixture) requirementTemplateID() string {
	return traceUUID(300)
}

func TestRequirementLifecycleEventInputProducesContractEnvelope(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()

	updated := requirementLifecycleEventFixture(f, collabv1.RequirementEventUpdated, collabv1.RequirementActionCreated, "", "draft", false, "", "")
	input := requirementEventInput(updated)
	if input.TenantID != f.tenantA || input.Scope != f.scopeProjectA() {
		t.Errorf("input tenant/scope = %q/%+v", input.TenantID, input.Scope)
	}
	if input.Source != SourceDemand || input.EntityType != "requirement" || input.EntityID != f.reqA {
		t.Errorf("input source/entity = %q/%q/%q", input.Source, input.EntityType, input.EntityID)
	}
	if input.StreamID != "requirement:"+f.reqA {
		t.Errorf("input stream = %q", input.StreamID)
	}
	if input.Actor.Type != "user" || input.Actor.ID == nil || *input.Actor.ID != f.memberA {
		t.Errorf("input actor = %+v", input.Actor)
	}
	if _, ok := input.Payload["owner"]; ok {
		t.Errorf("payload exposes top-level recipient key owner: %#v", input.Payload)
	}
	snapshot, _ := input.Payload["requirement"].(map[string]any)
	if snapshot["id"] != f.reqA || snapshot["owner"] != f.memberA {
		t.Errorf("payload requirement snapshot = %#v", snapshot)
	}
	if input.Refs["requirement_id"] != f.reqA {
		t.Errorf("input refs = %#v", input.Refs)
	}

	ev, err := f.events.Append(ctx, input)
	if err != nil {
		t.Fatalf("append requirement updated event: %v", err)
	}
	if ev.EventID == "" || ev.Seq != 1 || ev.SchemaVersion != EventSchemaVersion ||
		ev.Type != collabv1.RequirementEventUpdated || ev.StreamID != "requirement:"+f.reqA ||
		ev.Source != SourceDemand || ev.TraceID != traceUUID(9910) {
		t.Errorf("envelope = %+v", ev)
	}
	if ev.Refs[RefKeyEntityID] != f.reqA || ev.Refs["requirement_id"] != f.reqA {
		t.Errorf("envelope refs = %#v", ev.Refs)
	}
	for _, key := range []string{RefKeyBefore, RefKeyAfter, RefKeyEvidence} {
		if _, ok := ev.Refs[key]; !ok {
			t.Errorf("envelope refs missing %s: %#v", key, ev.Refs)
		}
	}
	if missing := MissingEventFields(ev); len(missing) != 0 {
		t.Errorf("envelope missing contract fields: %v", missing)
	}

	// Transitioned event on the same stream increments seq and carries refs.
	transitioned := requirementLifecycleEventFixture(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "draft", "reviewing", false, traceUUID(405), traceUUID(406))
	te, err := f.events.Append(ctx, requirementEventInput(transitioned))
	if err != nil {
		t.Fatalf("append requirement transitioned event: %v", err)
	}
	if te.Seq != 2 {
		t.Errorf("transitioned seq = %d, want 2", te.Seq)
	}
	if te.Refs["note_id"] != traceUUID(405) || te.Refs["handover_id"] != traceUUID(406) || te.Refs["requirement_id"] != f.reqA {
		t.Errorf("transitioned refs = %#v", te.Refs)
	}
	payload := te.Payload
	if payload["from_state"] != "draft" || payload["to_state"] != "reviewing" || payload["reopen"] != false {
		t.Errorf("transitioned payload = %#v", payload)
	}
	if payload["note_id"] != traceUUID(405) || payload["handover_id"] != traceUUID(406) {
		t.Errorf("transitioned payload refs = %#v", payload)
	}
	if missing := MissingEventFields(te); len(missing) != 0 {
		t.Errorf("transitioned envelope missing contract fields: %v", missing)
	}
}

func TestRequirementLifecycleEventsVisibleThroughEventsEndpointWithFiltering(t *testing.T) {
	h := newHTTPHarness(t)
	f := h.traceFixture
	updated := requirementLifecycleEventFixture(f, collabv1.RequirementEventUpdated, collabv1.RequirementActionCreated, "", "draft", false, "", "")
	ev, err := f.events.Append(context.Background(), requirementEventInput(updated))
	if err != nil {
		t.Fatalf("append requirement event: %v", err)
	}
	hidden := requirementLifecycleEventFixture(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "draft", "reviewing", false, "", "")
	hidden.Requirement.ID = f.reqPriv
	hidden.Requirement.Scope = f.scopeProjectPriv()
	if _, err := f.events.Append(context.Background(), requirementEventInput(hidden)); err != nil {
		t.Fatalf("append private requirement event: %v", err)
	}
	otherTenant := requirementLifecycleEventFixture(f, collabv1.RequirementEventUpdated, collabv1.RequirementActionCreated, "", "draft", false, "", "")
	otherTenant.Requirement.ID = f.reqB
	otherTenant.Requirement.Scope = f.scopeProjectB()
	if _, err := f.events.Append(context.Background(), requirementEventInput(otherTenant)); err != nil {
		t.Fatalf("append other tenant requirement event: %v", err)
	}

	api := "/api/collab/v1/events?entity=requirement:" + f.reqA
	rec := h.do(http.MethodGet, api, httpHuman(f.memberA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("events status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []EventEnvelope `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode events: %v body=%s", err, rec.Body.String())
	}
	if len(body.Items) != 1 || body.Items[0].EventID != ev.EventID {
		t.Fatalf("member events = %+v, want only %s", body.Items, ev.EventID)
	}
	item := body.Items[0]
	if item.Type != collabv1.RequirementEventUpdated || item.Source != SourceDemand ||
		item.StreamID != "requirement:"+f.reqA || item.Seq != 1 ||
		item.Refs["requirement_id"] != f.reqA ||
		item.Payload["action"] != collabv1.RequirementActionCreated {
		t.Errorf("events endpoint item = %+v", item)
	}
	if len(item.Payload) == 0 || item.Payload["requirement"] == nil {
		t.Errorf("events endpoint item payload missing requirement snapshot: %#v", item.Payload)
	}

	// Cross-tenant callers see none of tenant A's events.
	rec = h.do(http.MethodGet, api+"&scope_kind=project&tenant_id="+f.tenantB+"&workspace_id="+f.wsB1+"&project_id="+f.projB, httpHuman(f.outsiderB), nil)
	if rec.Code == http.StatusOK {
		var other struct {
			Items []EventEnvelope `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &other); err != nil {
			t.Fatalf("decode other tenant events: %v", err)
		}
		for _, it := range other.Items {
			if it.TenantID != f.tenantB {
				t.Errorf("other tenant response leaked event %+v", it)
			}
		}
	}
}
