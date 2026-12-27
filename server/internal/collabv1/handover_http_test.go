package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
)

func (h *reqHarness) createApprovedRequirement(t *testing.T, creator, title string, roles []any) (string, string) {
	t.Helper()
	return h.createApprovedRequirementAt(t, creator, h.proj1Scope(), "workflow", title, roles)
}

func (h *reqHarness) createApprovedRequirementAt(t *testing.T, creator string, scope Scope, typ, title string, roles []any) (string, string) {
	t.Helper()
	created := h.createRequirement(t, creator, map[string]any{
		"scope":    scope,
		"type":     typ,
		"title":    title,
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "ship workflow"},
		"roles":    roles,
	})
	id := created["id"].(string)
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", creator,
		`{"to":"reviewing","values":{"owner":"`+h.memberA+`","goal":"ship workflow"}}`, "1")
	reviewing := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rev := fmt.Sprintf("%d", int64(reviewing["rev"].(float64)))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", creator,
		`{"to":"approved","comment":"approved for handover"}`, rev)
	approved := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	return id, fmt.Sprintf("%d", int64(approved["rev"].(float64)))
}

func (h *reqHarness) createHandoverViaHTTP(t *testing.T, user string, scope Scope, subjectID, toState string, receivers []Receiver, comment string) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":     scope,
		"subject":   map[string]any{"kind": "requirement", "id": subjectID},
		"to_state":  toState,
		"receivers": receivers,
	}
	if comment != "" {
		payload["comment"] = comment
	}
	return h.do(http.MethodPost, APIPrefix+"/handovers", user, jsonBody(payload), writeHeaders(h.nextKey("handover-create"), ""))
}

func (h *reqHarness) decideHandover(t *testing.T, user, handoverID, action, reason, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"action": action}
	if reason != "" {
		body["reason"] = reason
	}
	return h.mutatingDo(t, http.MethodPost, APIPrefix+"/handovers/"+handoverID+"/decide", user, jsonBody(body), ifMatch)
}

func handoverList(t *testing.T, h *reqHarness, user string, scope Scope, extra string) []map[string]any {
	t.Helper()
	path := APIPrefix + "/handovers?" + h.scopeQuery(scope)
	if extra != "" {
		path += "&" + extra
	}
	rec := h.do(http.MethodGet, path, user, "", nil)
	return listItems(t, decodeSuccess(t, rec, http.StatusOK))
}

func handoverActionList(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["allowed_actions"].([]any)
	if !ok {
		t.Fatalf("allowed_actions is not an array: %#v", body["allowed_actions"])
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		out = append(out, v.(string))
	}
	return out
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func noticesFor(t *testing.T, store *MemoryHandoverStore, tenantID, userID string) []HandoverNotice {
	t.Helper()
	out, err := store.ListNotices(context.Background(), tenantID, userID)
	if err != nil {
		t.Fatalf("list notices: %+v", err)
	}
	return out
}

func eventsFor(t *testing.T, store *MemoryHandoverStore, tenantID, requirementID string) []HandoverEvent {
	t.Helper()
	out, err := store.ListEvents(context.Background(), tenantID, "requirement:"+requirementID)
	if err != nil {
		t.Fatalf("list events: %+v", err)
	}
	return out
}

func auditActions(records []AuditRecord, targetID string) []string {
	out := []string{}
	for _, rec := range records {
		if rec.TargetType == "handover" && rec.TargetID == targetID {
			out = append(out, rec.Action)
		}
	}
	return out
}

func handoverAuditCount(records []AuditRecord) int {
	count := 0
	for _, rec := range records {
		if rec.TargetType == "handover" {
			count++
		}
	}
	return count
}

func workflowConfigWithReceiverScope(scope *ReceiverScope) TemplateConfig {
	cfg := requirementWorkflowConfig()
	for i := range cfg.Edges {
		if cfg.Edges[i].HandoverRequired {
			cfg.Edges[i].ReceiverScope = scope
		}
	}
	return cfg
}

func (h *reqHarness) addAgentPrincipalForUser(t *testing.T, agentID, userID, taskID string) *middleware.Principal {
	t.Helper()
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: userID, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	h.policies.Add(Policy{
		TenantID:    h.tenantA,
		Scope:       h.proj1Scope(),
		Action:      "*",
		SubjectKind: SubjectAgent,
		SubjectID:   agentID,
		Effect:      EffectAllow,
	})
	return taskP(agentID, taskID, userID)
}

func TestHandoverHTTPTransitionCreatePartialAndAllAccept(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
	id, rev := h.createApprovedRequirement(t, h.memberA, "Handover lifecycle", roles)
	notesBefore := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK))

	// The configured handover edge creates a handover order, freezes the
	// candidate values and locks the requirement without advancing state.
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"hand off to receiving team","receivers":[{"kind":"user","id":"`+h.memberA+`"},{"kind":"user","id":"`+h.leadA+`"}],"values":{"title":"Closed by handover"}}`, rev)
	transitionBody := decodeSuccess(t, rec, http.StatusOK)
	lockedReq := requirementData(t, transitionBody)
	handoverID, _ := lockedReq["handover_id"].(string)
	if lockedReq["state"] != "approved" || lockedReq["handover_locked"] != true || !ValidUUID(handoverID) {
		t.Fatalf("handover transition response = %#v", lockedReq)
	}
	if lockedReq["title"] != "Handover lifecycle" {
		t.Errorf("candidate title applied before acceptance: %#v", lockedReq["title"])
	}
	if actions := templateActions(t, transitionBody); len(actions) != 0 {
		t.Errorf("locked requirement actions = %v, want empty", actions)
	}
	// The handover creation itself did not create a transition note yet.
	notesLocked := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK))
	if len(notesLocked) != len(notesBefore) {
		t.Errorf("handover creation created transition note early: %d vs %d", len(notesLocked), len(notesBefore))
	}

	// A second handover on the same subject is rejected while in flight.
	dupRecv := []Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}
	dup := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed", dupRecv, "duplicate")
	e := assertError(t, dup, http.StatusConflict, CodeHandoverLocked)
	if e.Code != CodeHandoverLocked {
		t.Errorf("duplicate handover error = %+v", e)
	}
	// The lock blocks edits, transitions and archive.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Locked edit"}`, "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"reviewing"}`, "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	// Lists expose the pending handover through both requirement and handover views.
	if items := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "handover_pending=true")); len(items) != 1 || items[0]["id"] != id {
		t.Errorf("handover_pending=true items = %#v", items)
	}
	if items := handoverList(t, h, h.leadA, h.proj1Scope(), "view=pending"); len(items) != 1 || items[0]["id"] != handoverID {
		t.Errorf("pending handover list = %#v", items)
	}
	if items := handoverList(t, h, h.leadA, h.proj1Scope(), "view=initiated"); len(items) != 0 {
		t.Errorf("receiver initiated list = %#v, want empty", items)
	}
	if items := handoverList(t, h, h.memberA, h.proj1Scope(), "view=initiated"); len(items) != 1 || items[0]["id"] != handoverID {
		t.Errorf("initiator initiated list = %#v", items)
	}

	// Detail shows the frozen recipients and caller-specific actions.
	detailRec := h.do(http.MethodGet, APIPrefix+"/handovers/"+handoverID, h.leadA, "", nil)
	detailBody := decodeSuccess(t, detailRec, http.StatusOK)
	detail := requirementData(t, detailBody)
	if detail["status"] != HandoverStatusPending || detail["source_state"] != "approved" || detail["to_state"] != "closed" {
		t.Errorf("handover detail = %#v", detail)
	}
	remaining, _ := detail["remaining_receivers"].([]any)
	if len(remaining) != 2 {
		t.Errorf("remaining receivers = %#v", remaining)
	}
	if actions := handoverActionList(t, detailBody); !hasString(actions, "accept") || !hasString(actions, "reject") {
		t.Errorf("receiver actions = %v, want accept/reject", actions)
	}
	initDetail := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/handovers/"+handoverID, h.memberA, "", nil), http.StatusOK)
	if actions := handoverActionList(t, initDetail); !hasString(actions, "remind") || !hasString(actions, "revoke") {
		t.Errorf("initiator actions = %v, want remind/revoke", actions)
	}

	// A non-recipient member cannot decide, and a guest lacks handover.decide.
	rec = h.decideHandover(t, h.adminA, handoverID, "accept", "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.decideHandover(t, h.guestA, handoverID, "accept", "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// First receiver accepts: partial acceptance leaves requirement state and lock.
	rec = h.decideHandover(t, h.memberA, handoverID, "accept", "looks good", "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != HandoverStatusPartiallyAccepted || partial["source_state"] != "approved" || partial["to_state"] != "closed" {
		t.Fatalf("partial accept response = %#v", partial)
	}
	partialRemaining, _ := partial["remaining_receivers"].([]any)
	if len(partialRemaining) != 1 {
		t.Errorf("partial remaining = %#v", partialRemaining)
	}
	if partial["action"] != HandoverActionAccept || !ValidUUID(partial["event_id"].(string)) || partial["decided_by"] != h.memberA {
		t.Errorf("partial decision fields = %#v", partial)
	}
	stillLocked := requirementData(t, h.getRequirement(t, h.memberA, id))
	if stillLocked["state"] != "approved" || stillLocked["handover_locked"] != true || stillLocked["rev"] != float64(4) {
		t.Errorf("requirement after partial accept = %#v", stillLocked)
	}
	// Duplicate accept by the same receiver is rejected.
	rec = h.decideHandover(t, h.memberA, handoverID, "accept", "", "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	// Stale If-Match is rejected.
	rec = h.decideHandover(t, h.leadA, handoverID, "accept", "", "1")
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Last receiver accepts: requirement advances atomically and unlocks.
	rec = h.decideHandover(t, h.leadA, handoverID, "accept", "received", "2")
	accepted := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if accepted["status"] != HandoverStatusAccepted || accepted["source_state"] != "approved" || accepted["to_state"] != "closed" {
		t.Fatalf("final accept response = %#v", accepted)
	}
	if remainingRaw, _ := accepted["remaining_receivers"].([]any); len(remainingRaw) != 0 {
		t.Errorf("accepted remaining receivers = %#v", remainingRaw)
	}
	if accepted["rev"] != float64(3) {
		t.Errorf("accepted rev = %v, want 3", accepted["rev"])
	}
	finalReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	if finalReq["state"] != "closed" || finalReq["handover_locked"] != false || finalReq["title"] != "Closed by handover" || finalReq["rev"] != float64(5) {
		t.Errorf("requirement after final accept = %#v", finalReq)
	}
	if _, present := finalReq["handover_id"]; present {
		t.Errorf("accepted requirement still exposes handover_id: %#v", finalReq)
	}
	// The transition note is written once on final acceptance.
	notesAfter := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK))
	if len(notesAfter) != len(notesBefore)+1 {
		t.Fatalf("notes after acceptance = %d, want %d", len(notesAfter), len(notesBefore)+1)
	}
	lastNote := notesAfter[len(notesAfter)-1]
	if lastNote["kind"] != NoteKindTransition || lastNote["body"] != "hand off to receiving team" {
		t.Errorf("transition note = %#v", lastNote)
	}
	// Terminal handover rejects further decisions and exposes no actions.
	rec = h.decideHandover(t, h.leadA, handoverID, "accept", "", "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	acceptedDetail := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/handovers/"+handoverID, h.memberA, "", nil), http.StatusOK)
	if actions := handoverActionList(t, acceptedDetail); len(actions) != 0 {
		t.Errorf("accepted handover actions = %v, want empty", actions)
	}

	// Events, notices and audits were produced for create, partial and final accept.
	events := eventsFor(t, h.handoverStore, h.tenantA, id)
	if len(events) != 3 {
		t.Fatalf("handover events = %d, want 3: %#v", len(events), events)
	}
	wantTypes := []string{"handover.created", "handover.partially_accepted", "handover.accepted"}
	for i, want := range wantTypes {
		if events[i].Type != want || events[i].Seq != int64(i+1) {
			t.Errorf("event[%d] = type %q seq %d, want %q seq %d", i, events[i].Type, events[i].Seq, want, i+1)
		}
	}
	acceptedEvent := events[2]
	if acceptedEvent.Payload["status"] != HandoverStatusAccepted || acceptedEvent.Payload["source_version"] != int64(5) {
		t.Errorf("accepted event payload = %#v", acceptedEvent.Payload)
	}
	if acceptedReceivers, ok := acceptedEvent.Payload["receivers"].([]map[string]any); !ok || len(acceptedReceivers) != 2 {
		t.Errorf("accepted event receivers = %#v", acceptedEvent.Payload["receivers"])
	}
	if acceptedEvent.Source != "demand" || acceptedEvent.Stream != "requirement:"+id {
		t.Errorf("accepted event envelope = %+v", acceptedEvent)
	}
	if notices := noticesFor(t, h.handoverStore, h.tenantA, h.leadA); len(notices) != 2 {
		t.Errorf("leadA notices = %d, want 2 (created + accepted)", len(notices))
	}
	if notices := noticesFor(t, h.handoverStore, h.tenantA, h.memberA); len(notices) != 3 {
		t.Errorf("memberA notices = %d, want 3 (created + partial + accepted)", len(notices))
	}
	actions := auditActions(h.audit.Records(), handoverID)
	for _, want := range []string{"handover.create", "handover.accept"} {
		count := 0
		for _, action := range actions {
			if action == want {
				count++
			}
		}
		if count == 0 {
			t.Errorf("missing audit action %s in %v", want, actions)
		}
	}
	if len(actions) < 3 {
		t.Errorf("audit actions = %v, want create + 2 accepts", actions)
	}
	for _, a := range h.audit.Records() {
		if a.TargetType == "handover" && a.TargetID == handoverID {
			if a.Metadata["scope_kind"] != "project" {
				t.Errorf("audit metadata scope_kind = %#v", a.Metadata["scope_kind"])
			}
			break
		}
	}
}

func TestHandoverHTTPRejectRevokeRemindAndJointScenario(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA, h.adminA, h.guestA}}}
	id, _ := h.createApprovedRequirement(t, h.memberA, "Reject handover", roles)

	// Admin creates a handover to three receivers; memberA accepts partially,
	// then leadA rejects. Rejection terminates the whole order, keeps the
	// source state, invalidates pending recipients, and preserves accepted
	// decisions for traceability (RV-08 default).
	rec := h.createHandoverViaHTTP(t, h.adminA, h.proj1Scope(), id, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}, {Kind: "user", ID: h.guestA}}, "start handover")
	created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	hid := created["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid, "accept", "", "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != HandoverStatusPartiallyAccepted {
		t.Fatalf("partial status = %#v", partial)
	}
	rec = h.decideHandover(t, h.leadA, hid, "reject", "", "2")
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "reason" {
		t.Errorf("reject missing reason field = %q", e.Field)
	}
	rec = h.decideHandover(t, h.leadA, hid, "reject", "scope incomplete", "2")
	rejected := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rejected["status"] != HandoverStatusRejected || rejected["source_state"] != "approved" || rejected["to_state"] != "closed" {
		t.Fatalf("reject response = %#v", rejected)
	}
	if remainingRaw, _ := rejected["remaining_receivers"].([]any); len(remainingRaw) != 0 {
		t.Errorf("rejected remaining receivers = %#v", remainingRaw)
	}
	reqAfterReject := requirementData(t, h.getRequirement(t, h.memberA, id))
	if reqAfterReject["state"] != "approved" || reqAfterReject["handover_locked"] != false {
		t.Errorf("requirement after reject = %#v", reqAfterReject)
	}
	// Recipient decisions remain observable: accepted preserved, rejected
	// recorded, pending invalidated.
	recips, _ := rejected["receivers"].([]any)
	if len(recips) != 3 {
		t.Fatalf("recipients after reject = %#v", recips)
	}
	byID := map[string]map[string]any{}
	for _, raw := range recips {
		m := raw.(map[string]any)
		byID[m["id"].(string)] = m
	}
	if byID[h.memberA]["decision"] != HandoverRecipientAccepted {
		t.Errorf("accepted record lost: %#v", byID[h.memberA])
	}
	if byID[h.leadA]["decision"] != HandoverRecipientRejected || byID[h.leadA]["reason"] != "scope incomplete" {
		t.Errorf("rejected record = %#v", byID[h.leadA])
	}
	if byID[h.guestA]["decision"] != HandoverRecipientInvalidated {
		t.Errorf("pending recipient should be invalidated: %#v", byID[h.guestA])
	}
	if rejected["close_reason"] != "scope incomplete" {
		t.Errorf("close_reason = %#v", rejected["close_reason"])
	}
	events := eventsFor(t, h.handoverStore, h.tenantA, id)
	if len(events) != 3 || events[2].Type != "handover.rejected" {
		t.Errorf("reject events = %#v", events)
	}
	if got := auditActions(h.audit.Records(), hid); !hasString(got, "handover.reject") {
		t.Errorf("reject audits = %v", got)
	}

	// Joint scenario: after rejection the source unlocks and can be handed
	// over again; the new order is accepted by everyone and advances state.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"second attempt","receivers":[{"kind":"user","id":"`+h.memberA+`"},{"kind":"user","id":"`+h.leadA+`"}]}`, fmt.Sprintf("%d", int64(reqAfterReject["rev"].(float64))))
	retryReq := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	retryID, _ := retryReq["handover_id"].(string)
	if !ValidUUID(retryID) || retryReq["handover_locked"] != true {
		t.Fatalf("re-initiated handover = %#v", retryReq)
	}
	rec = h.decideHandover(t, h.memberA, retryID, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.decideHandover(t, h.leadA, retryID, "accept", "", "2")
	accepted := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if accepted["status"] != HandoverStatusAccepted {
		t.Fatalf("joint scenario final status = %#v", accepted)
	}
	finalReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	if finalReq["state"] != "closed" || finalReq["handover_locked"] != false {
		t.Errorf("joint scenario requirement = %#v", finalReq)
	}

	// Revoke flow on a fresh requirement: accepted records stay, pending are
	// invalidated, source state is retained, and only the initiator may revoke.
	id2, _ := h.createApprovedRequirement(t, h.memberA, "Revoke handover", roles)
	rec = h.createHandoverViaHTTP(t, h.adminA, h.proj1Scope(), id2, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "revoke target")
	hid2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid2, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.decideHandover(t, h.leadA, hid2, "revoke", "not mine", "2")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.decideHandover(t, h.adminA, hid2, "revoke", "", "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "reason" {
		t.Errorf("revoke missing reason field = %q", e.Field)
	}
	rec = h.decideHandover(t, h.adminA, hid2, "revoke", "withdrawing", "2")
	revoked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if revoked["status"] != HandoverStatusRevoked || revoked["source_state"] != "approved" {
		t.Fatalf("revoke response = %#v", revoked)
	}
	reqAfterRevoke := requirementData(t, h.getRequirement(t, h.memberA, id2))
	if reqAfterRevoke["state"] != "approved" || reqAfterRevoke["handover_locked"] != false {
		t.Errorf("requirement after revoke = %#v", reqAfterRevoke)
	}
	revokedRecips, _ := revoked["receivers"].([]any)
	for _, raw := range revokedRecips {
		m := raw.(map[string]any)
		switch m["id"] {
		case h.memberA:
			if m["decision"] != HandoverRecipientAccepted {
				t.Errorf("revoke lost accepted record: %#v", m)
			}
		case h.leadA:
			if m["decision"] != HandoverRecipientInvalidated {
				t.Errorf("revoke pending recipient = %#v", m)
			}
		}
	}
	if got := auditActions(h.audit.Records(), hid2); !hasString(got, "handover.revoke") {
		t.Errorf("revoke audits = %v", got)
	}

	// Remind flow: initiator only, rate limited, leaves state unchanged and
	// produces a new event and notices for pending user recipients.
	id3, _ := h.createApprovedRequirement(t, h.memberA, "Remind handover", roles)
	rec = h.createHandoverViaHTTP(t, h.adminA, h.proj1Scope(), id3, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "remind target")
	hid3 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid3, "remind", "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	noticesBefore := len(noticesFor(t, h.handoverStore, h.tenantA, h.leadA))
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "please review", "1")
	reminded := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reminded["status"] != HandoverStatusPending || reminded["action"] != HandoverActionRemind || reminded["remind_count"] != float64(1) || reminded["rev"] != float64(2) {
		t.Fatalf("remind response = %#v", reminded)
	}
	if len(noticesFor(t, h.handoverStore, h.tenantA, h.leadA)) != noticesBefore+1 {
		t.Errorf("remind did not create pending user notice")
	}
	// Immediate second reminder is rate limited.
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "", "2")
	assertError(t, rec, http.StatusTooManyRequests, CodeRateLimit)
	// After the cooldown, another reminder is allowed.
	base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	h.handoverSvc.Now = func() time.Time { return base.Add(2 * HandoverRemindCooldown) }
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "", "2")
	again := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if again["remind_count"] != float64(2) || again["rev"] != float64(3) {
		t.Errorf("second remind response = %#v", again)
	}
	reqReminded := requirementData(t, h.getRequirement(t, h.memberA, id3))
	if reqReminded["state"] != "approved" || reqReminded["handover_locked"] != true {
		t.Errorf("requirement after remind = %#v", reqReminded)
	}
	remindEvents := eventsFor(t, h.handoverStore, h.tenantA, id3)
	if len(remindEvents) != 3 || remindEvents[1].Type != "handover.reminded" || remindEvents[2].Type != "handover.reminded" {
		t.Errorf("remind events = %#v", remindEvents)
	}
	if got := auditActions(h.audit.Records(), hid3); !hasString(got, "handover.remind") {
		t.Errorf("remind audits = %v", got)
	}
}

func TestHandoverHTTPConfigScopeAndValidation(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
	id, rev := h.createApprovedRequirement(t, h.memberA, "Validation handover", roles)

	// Handover edge validation.
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"no receivers"}`, rev)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("missing receivers field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"bad role","receivers":[{"kind":"user","id":"`+h.guestA+`"}]}`, rev)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "allowed role") {
		t.Errorf("out-of-role receiver = %+v", e)
	}
	// POST /handovers validates subject, scope, receiver shape and target edge.
	rec = h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, `{"scope":`+jsonBody(h.proj1Scope())+`,"subject":{"kind":"requirement","id":"`+id+`"},"to_state":"closed","comment":"done"}`, writeHeaders(h.nextKey("h"), ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("POST missing receivers field = %q", e.Field)
	}
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed", []Receiver{{Kind: "team", ID: h.memberA}}, "done")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("bad kind field = %q", e.Field)
	}
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed", []Receiver{{Kind: "user", ID: "not-a-uuid"}}, "done")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("bad receiver id field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, `{"scope":`+jsonBody(h.proj1Scope())+`,"subject":{"kind":"epic","id":"`+id+`"},"to_state":"closed","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`, writeHeaders(h.nextKey("h"), ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "subject.kind" {
		t.Errorf("bad subject kind field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, `{"scope":`+jsonBody(h.proj1Scope())+`,"subject":{"kind":"requirement","id":"`+id+`"},"to_state":"draft","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`, writeHeaders(h.nextKey("h"), ""))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	// Scope must cover the subject scope.
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj2Scope(), id, "closed", []Receiver{{Kind: "user", ID: h.memberA}}, "")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	// Cross-tenant callers cannot see or create handovers for tenant A subjects.
	rec = h.createHandoverViaHTTP(t, h.adminB, h.scope(ScopeKindProject, h.tenantB, h.wsB1, h.projB), id, "closed", []Receiver{{Kind: "user", ID: h.memberA}}, "")
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Guests cannot create handovers but may read them once created.
	rec = h.createHandoverViaHTTP(t, h.guestA, h.proj1Scope(), id, "closed", []Receiver{{Kind: "user", ID: h.memberA}}, "")
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Valid create dedupes identical recipients and records comment.
	rec = h.createHandoverViaHTTP(t, h.memberA, h.tenantScope(), id, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "create via tenant scope")
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, createdBody)
	hid := created["id"].(string)
	recips, _ := created["receivers"].([]any)
	if len(recips) != 2 {
		t.Errorf("deduped recipients = %#v", recips)
	}
	if created["scope"].(map[string]any)["kind"] != "project" {
		t.Errorf("handover scope should be subject scope: %#v", created["scope"])
	}
	// List scope filtering and cross-tenant detail hiding.
	if items := handoverList(t, h, h.memberA, h.proj2Scope(), ""); len(items) != 0 {
		t.Errorf("other project handover list = %#v", items)
	}
	if items := handoverList(t, h, h.guestA, h.proj1Scope(), "status=pending"); len(items) != 1 {
		t.Errorf("guest read list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/handovers/"+hid, h.adminB, "", nil)
	// adminB is in another tenant: loader finds globally but authorization hides it as 404.
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Invalid filters are rejected.
	bad := h.do(http.MethodGet, APIPrefix+"/handovers?"+h.scopeQuery(h.proj1Scope())+"&view=bogus", h.memberA, "", nil)
	e = assertError(t, bad, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "view" {
		t.Errorf("invalid view field = %q", e.Field)
	}

	// Transition candidate content (defaults/values) is frozen and applied only
	// on final acceptance. Revoke the open handover before testing another one.
	rec = h.decideHandover(t, h.memberA, hid, "revoke", "reset", "1")
	decodeSuccess(t, rec, http.StatusOK)
	current := requirementData(t, h.getRequirement(t, h.memberA, id))
	revNow := fmt.Sprintf("%d", int64(current["rev"].(float64)))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"with candidate","receivers":[{"kind":"user","id":"`+h.memberA+`"}],"values":{"title":"Candidate title"}}`, revNow)
	locked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if locked["state"] != "approved" || locked["handover_locked"] != true || locked["title"] != "Validation handover" {
		t.Fatalf("candidate transition response = %#v", locked)
	}
	candidateHandoverID := locked["handover_id"].(string)
	rec = h.decideHandover(t, h.memberA, candidateHandoverID, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	finalReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	if finalReq["state"] != "closed" || finalReq["title"] != "Candidate title" {
		t.Errorf("candidate content not applied on acceptance: %#v", finalReq)
	}

	// A template edge without handover_required rejects POST /handovers.
	// Satisfy the draft -> reviewing required fields first.
	plain := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "workflow", "title": "Non-handover edge",
		"owner": h.memberA, "values": map[string]any{"goal": "ready"},
		"roles": roles,
	})
	plainID := plain["id"].(string)
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), plainID, "reviewing", nil, "")
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "does not require a handover") {
		t.Errorf("non-handover edge message = %q", e.Message)
	}
}

func (h *reqHarness) doAsPrincipal(method, path, body string, headers map[string]string, p *middleware.Principal) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(middleware.WithPrincipal(req.Context(), *p))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestHandoverHTTPAgentRecipientsAndInitiator(t *testing.T) {
	h := newReqHarness(t)
	// Agent receivers are allowed when receiver_scope.kinds permits agent and
	// no user-only role or user_ids restriction is configured.
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template",
		workflowConfigWithReceiverScope(&ReceiverScope{Kinds: []string{"user", "agent"}}))
	agentID := testUUID(t, 901)
	taskID := testUUID(t, 902)
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	h.policies.Add(Policy{
		TenantID:    h.tenantA,
		Scope:       h.proj1Scope(),
		Action:      "*",
		SubjectKind: SubjectAgent,
		SubjectID:   agentID,
		Effect:      EffectAllow,
	})
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA, agentID}}}
	id, _ := h.createApprovedRequirement(t, h.memberA, "Agent handover", roles)

	// Admin creates a handover whose receiver is an agent.
	rec := h.createHandoverViaHTTP(t, h.adminA, h.proj1Scope(), id, "closed",
		[]Receiver{{Kind: "agent", ID: agentID}, {Kind: "user", ID: h.leadA}}, "agent receiver")
	hid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	// The human operating the same effective user is not the agent recipient.
	rec = h.decideHandover(t, h.memberA, hid, "accept", "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// Agent pending list shows the handover; agent accepts its own recipient row.
	agentPrincipal := taskP(agentID, taskID, h.memberA)
	listReq := h.doAsPrincipal(http.MethodGet, APIPrefix+"/handovers?"+h.scopeQuery(h.proj1Scope())+"&view=pending", "", nil, agentPrincipal)
	agentPending := listItems(t, decodeSuccess(t, listReq, http.StatusOK))
	if len(agentPending) != 1 || agentPending[0]["id"] != hid {
		t.Fatalf("agent pending list = %#v", agentPending)
	}
	decideBody := jsonBody(map[string]any{"action": "accept", "reason": "agent accepted"})
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide", decideBody, writeHeaders(h.nextKey("agent-decide"), "1"), agentPrincipal)
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != HandoverStatusPartiallyAccepted || partial["decided_by"] != agentID {
		t.Fatalf("agent accept response = %#v", partial)
	}
	// The effective user still cannot accept the remaining user row for leadA,
	// and leadA finishes the handover.
	rec = h.decideHandover(t, h.memberA, hid, "accept", "", "2")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.decideHandover(t, h.leadA, hid, "accept", "", "2")
	decodeSuccess(t, rec, http.StatusOK)
	finalReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	if finalReq["state"] != "closed" {
		t.Errorf("agent handover requirement = %#v", finalReq)
	}
	events := eventsFor(t, h.handoverStore, h.tenantA, id)
	lastEvent := events[len(events)-1]
	actor, _ := lastEvent.Actor["type"].(string)
	if actor != "user" {
		t.Errorf("final accept actor type = %q, want user (leadA)", actor)
	}
	if len(events) != 3 || events[1].Type != "handover.partially_accepted" {
		t.Errorf("agent handover events = %#v", events)
	}
	partialActor, _ := events[1].Actor["type"].(string)
	if partialActor != "agent" || events[1].Actor["id"] != agentID {
		t.Errorf("partial event actor = %#v", events[1].Actor)
	}

	// Agent can be the initiator: only the agent actor can revoke its order.
	id2, _ := h.createApprovedRequirement(t, h.memberA, "Agent initiator", roles)
	createBody := jsonBody(map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": "requirement", "id": id2},
		"to_state":  "closed",
		"receivers": []Receiver{{Kind: "user", ID: h.leadA}},
		"comment":   "agent initiated",
	})
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers", createBody, writeHeaders(h.nextKey("agent-create"), ""), agentPrincipal)
	agentCreated := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	hid2 := agentCreated["id"].(string)
	if agentCreated["created_by"] != agentID || agentCreated["created_by_kind"] != "agent" {
		t.Errorf("agent created record = %#v", agentCreated)
	}
	rec = h.decideHandover(t, h.memberA, hid2, "revoke", "human trying", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	revokeBody := jsonBody(map[string]any{"action": "revoke", "reason": "agent withdrawal"})
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid2+"/decide", revokeBody, writeHeaders(h.nextKey("agent-revoke"), "1"), agentPrincipal)
	revoked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if revoked["status"] != HandoverStatusRevoked || revoked["decided_by"] != agentID {
		t.Errorf("agent revoke response = %#v", revoked)
	}
}

func TestHandoverHTTPReceiverScopeKindIsolation(t *testing.T) {
	t.Run("role restriction rejects agent sharing a user uuid", func(t *testing.T) {
		h := newReqHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template",
			workflowConfigWithReceiverScope(&ReceiverScope{Kinds: []string{"user", "agent"}, Roles: []string{"owner"}}))
		roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
		id, revStr := h.createApprovedRequirement(t, h.memberA, "Role scope isolation", roles)
		baseRev := int64(requirementData(t, h.getRequirement(t, h.memberA, id))["rev"].(float64))
		assertUnchanged := func() {
			t.Helper()
			req := requirementData(t, h.getRequirement(t, h.memberA, id))
			if req["state"] != "approved" || int64(req["rev"].(float64)) != baseRev || req["handover_locked"] != false {
				t.Fatalf("requirement changed after rejected receiver: %#v", req)
			}
			if _, ok := req["handover_id"]; ok {
				t.Fatalf("requirement gained handover_id after rejected receiver: %#v", req)
			}
			if items := handoverList(t, h, h.memberA, h.proj1Scope(), "view=all"); len(items) != 0 {
				t.Fatalf("handovers persisted after rejected receiver: %#v", items)
			}
			if events := h.handoverStore.AllEvents(); len(events) != 0 {
				t.Fatalf("events persisted after rejected receiver: %#v", events)
			}
			if notices := noticesFor(t, h.handoverStore, h.tenantA, ""); len(notices) != 0 {
				t.Fatalf("notices persisted after rejected receiver: %#v", notices)
			}
			if n := handoverAuditCount(h.audit.Records()); n != 0 {
				t.Fatalf("handover audits persisted after rejected receiver: %d", n)
			}
		}

		// Same UUID as a user in the allowed role must not authorize an agent.
		rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "agent", ID: h.memberA}}, "role spoof")
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
			t.Fatalf("role restriction agent receiver error = %+v", e)
		}
		assertUnchanged()

		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
			jsonBody(map[string]any{
				"to": "closed", "comment": "role spoof transition",
				"receivers": []Receiver{{Kind: "agent", ID: h.memberA}},
			}), revStr)
		e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
			t.Fatalf("transition role restriction agent receiver error = %+v", e)
		}
		assertUnchanged()

		// An unrelated agent is still rejected while personnel restrictions exist.
		rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "agent", ID: testUUID(t, 907)}}, "unrelated agent")
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		assertUnchanged()

		// A user inside the restricted role remains a valid receiver.
		rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "user", ID: h.memberA}}, "legal user")
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		recips, _ := created["receivers"].([]any)
		if created["status"] != HandoverStatusPending || len(recips) != 1 ||
			recips[0].(map[string]any)["kind"] != "user" || recips[0].(map[string]any)["id"] != h.memberA {
			t.Fatalf("legal user handover = %#v", created)
		}
	})

	t.Run("user_ids restriction rejects agent sharing a user uuid", func(t *testing.T) {
		h := newReqHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template",
			workflowConfigWithReceiverScope(&ReceiverScope{Kinds: []string{"user", "agent"}, UserIDs: []string{h.memberA}}))
		id, revStr := h.createApprovedRequirement(t, h.memberA, "User IDs scope isolation", []any{})
		baseRev := int64(requirementData(t, h.getRequirement(t, h.memberA, id))["rev"].(float64))

		rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "agent", ID: h.memberA}}, "user_ids spoof")
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
			t.Fatalf("user_ids restriction agent receiver error = %+v", e)
		}
		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
			jsonBody(map[string]any{
				"to": "closed", "comment": "user_ids spoof transition",
				"receivers": []Receiver{{Kind: "agent", ID: h.memberA}},
			}), revStr)
		e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
			t.Fatalf("transition user_ids restriction agent receiver error = %+v", e)
		}
		// A user outside the explicit user_ids list is still rejected.
		rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "user", ID: h.leadA}}, "unlisted user")
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		req := requirementData(t, h.getRequirement(t, h.memberA, id))
		if req["state"] != "approved" || int64(req["rev"].(float64)) != baseRev || req["handover_locked"] != false {
			t.Fatalf("requirement changed after rejected receivers: %#v", req)
		}
		if items := handoverList(t, h, h.memberA, h.proj1Scope(), "view=all"); len(items) != 0 {
			t.Fatalf("handovers persisted after rejected receivers: %#v", items)
		}
		if events := h.handoverStore.AllEvents(); len(events) != 0 {
			t.Fatalf("events persisted after rejected receivers: %#v", events)
		}
		if n := handoverAuditCount(h.audit.Records()); n != 0 {
			t.Fatalf("handover audits persisted after rejected receivers: %d", n)
		}

		// The explicitly listed user is accepted.
		rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
			[]Receiver{{Kind: "user", ID: h.memberA}}, "listed user")
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		if created["status"] != HandoverStatusPending {
			t.Fatalf("listed user handover = %#v", created)
		}
		recips, _ := created["receivers"].([]any)
		if len(recips) != 1 || recips[0].(map[string]any)["kind"] != "user" {
			t.Fatalf("listed user handover receivers = %#v", created["receivers"])
		}
	})

	t.Run("kinds only permits legal user and agent receivers", func(t *testing.T) {
		h := newReqHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template",
			workflowConfigWithReceiverScope(&ReceiverScope{Kinds: []string{"user", "agent"}}))
		agentID := testUUID(t, 906)
		id1, _ := h.createApprovedRequirement(t, h.memberA, "Agent POST receiver", []any{})
		rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id1, "closed",
			[]Receiver{{Kind: "agent", ID: agentID}}, "legal agent create")
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		recips, _ := created["receivers"].([]any)
		if created["status"] != HandoverStatusPending || len(recips) != 1 ||
			recips[0].(map[string]any)["kind"] != "agent" || recips[0].(map[string]any)["id"] != agentID {
			t.Fatalf("legal agent handover = %#v", created)
		}

		id2, rev2 := h.createApprovedRequirement(t, h.memberA, "Agent transition receiver", []any{})
		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id2+"/transition", h.memberA,
			jsonBody(map[string]any{
				"to": "closed", "comment": "legal agent transition",
				"receivers": []Receiver{{Kind: "agent", ID: agentID}},
			}), rev2)
		locked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if locked["state"] != "approved" || locked["handover_locked"] != true || !ValidUUID(locked["handover_id"].(string)) {
			t.Fatalf("legal agent transition = %#v", locked)
		}
	})
}

func TestHandoverHTTPInitiatorKindIsolation(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
	id, _ := h.createApprovedRequirement(t, h.memberA, "Initiator kind isolation", roles)
	rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
		[]Receiver{{Kind: "user", ID: h.leadA}}, "user initiated")
	created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	hid := created["id"].(string)

	// An agent shares the initiator's user UUID and has scope permissions.
	agentPrincipal := h.addAgentPrincipalForUser(t, h.memberA, h.memberA, testUUID(t, 920))
	beforeRec, getErr := h.handoverStore.GetByID(context.Background(), hid)
	if getErr != nil {
		t.Fatalf("read handover before spoofed actions: %+v", getErr)
	}
	beforeReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	beforeEvents := len(h.handoverStore.AllEvents())
	beforeNotices := len(noticesFor(t, h.handoverStore, h.tenantA, ""))
	beforeAudits := handoverAuditCount(h.audit.Records())

	// The agent cannot see the order in the initiated view.
	rec = h.doAsPrincipal(http.MethodGet, APIPrefix+"/handovers?"+h.scopeQuery(h.proj1Scope())+"&view=initiated", "", nil, agentPrincipal)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 0 {
		t.Fatalf("agent initiated list = %#v", items)
	}
	// allowed_actions must not offer initiator actions to the same-UUID agent.
	rec = h.doAsPrincipal(http.MethodGet, APIPrefix+"/handovers/"+hid, "", nil, agentPrincipal)
	detail := decodeSuccess(t, rec, http.StatusOK)
	if actions := handoverActionList(t, detail); hasString(actions, "remind") || hasString(actions, "revoke") {
		t.Fatalf("agent allowed_actions = %v", actions)
	}
	// Remind and revoke are denied with no business change.
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide",
		jsonBody(map[string]any{"action": "remind"}), writeHeaders(h.nextKey("spoof-remind"), "1"), agentPrincipal)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide",
		jsonBody(map[string]any{"action": "revoke", "reason": "spoofed revoke"}), writeHeaders(h.nextKey("spoof-revoke"), "1"), agentPrincipal)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	afterRec, getErr := h.handoverStore.GetByID(context.Background(), hid)
	if getErr != nil {
		t.Fatalf("read handover after spoofed actions: %+v", getErr)
	}
	if afterRec.Status != beforeRec.Status || afterRec.Rev != beforeRec.Rev || afterRec.RemindCount != beforeRec.RemindCount ||
		afterRec.CloseReason != beforeRec.CloseReason || afterRec.LastRemindedAt != nil {
		t.Fatalf("handover changed after spoofed actions: before=%+v after=%+v", beforeRec, afterRec)
	}
	afterReq := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterReq["state"] != beforeReq["state"] || afterReq["rev"] != beforeReq["rev"] || afterReq["handover_locked"] != beforeReq["handover_locked"] {
		t.Fatalf("requirement changed after spoofed actions: before=%#v after=%#v", beforeReq, afterReq)
	}
	if got := len(h.handoverStore.AllEvents()); got != beforeEvents {
		t.Fatalf("events after spoofed actions = %d, want %d", got, beforeEvents)
	}
	if got := len(noticesFor(t, h.handoverStore, h.tenantA, "")); got != beforeNotices {
		t.Fatalf("notices after spoofed actions = %d, want %d", got, beforeNotices)
	}
	if got := handoverAuditCount(h.audit.Records()); got != beforeAudits {
		t.Fatalf("audits after spoofed actions = %d, want %d", got, beforeAudits)
	}

	// The same-type user initiator keeps the initiator views and actions.
	if items := handoverList(t, h, h.memberA, h.proj1Scope(), "view=initiated"); len(items) != 1 || items[0]["id"] != hid {
		t.Fatalf("user initiated list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/handovers/"+hid, h.memberA, "", nil)
	userDetail := decodeSuccess(t, rec, http.StatusOK)
	if actions := handoverActionList(t, userDetail); !hasString(actions, "remind") || !hasString(actions, "revoke") {
		t.Fatalf("user allowed_actions = %v", actions)
	}
	rec = h.decideHandover(t, h.memberA, hid, "remind", "", "1")
	reminded := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reminded["status"] != HandoverStatusPending || reminded["action"] != HandoverActionRemind || reminded["remind_count"] != float64(1) {
		t.Fatalf("user remind response = %#v", reminded)
	}
	rec = h.decideHandover(t, h.memberA, hid, "revoke", "no longer needed", "2")
	revoked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if revoked["status"] != HandoverStatusRevoked || revoked["action"] != HandoverActionRevoke || revoked["rev"] != float64(3) {
		t.Fatalf("user revoke response = %#v", revoked)
	}
	events := eventsFor(t, h.handoverStore, h.tenantA, id)
	if len(events) != 3 || events[0].Type != "handover.created" || events[1].Type != "handover.reminded" || events[2].Type != "handover.revoked" {
		t.Fatalf("events after user actions = %#v", events)
	}
}
