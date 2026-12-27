package notice

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/collab/trace"
)

func TestEventMappingCatalogMatchesClassifyAndCoverage(t *testing.T) {
	switchTypes := []string{
		"demand.requirement.transitioned",
		"demand.baseline.confirmed",
		"handover.accepted",
		"review.requested", "demand.review.requested", "review.pending", "review.created",
		"review.returned", "review.rejected",
		"review.passed", "review.approved", "review.completed",
		"baseline.requested", "demand.baseline.requested", "baseline.pending", "baseline.created",
		"handover.created", "handover.requested", "handover.pending", "handover.reminded", "handover.remind",
		"handover.rejected", "handover.returned", "handover.revoked",
		"handover.decided",
		"gate.created", "gate.requested", "gate.pending", "gate.started",
		"gate.voted", "delivery.gate.changed",
		"gate.rejected", "gate.returned", "gate.revoked",
		"acceptance.created", "acceptance.requested", "acceptance.pending",
		"acceptance.decided", "delivery.acceptance.changed",
		"acceptance.rejected", "acceptance.returned",
		trace.EventTypeSyncFailed, trace.EventTypeRoleUnmapped,
		trace.EventTypeAgentBlocked, trace.EventTypeAgentFailed,
	}
	catalogTypes := map[string]bool{}
	catalogManifest := map[string]bool{}
	coveredNoticeTypes := map[NoticeType]bool{}
	for _, entry := range EventMappingCatalog {
		if entry.Producer == "" || entry.Classification == "" || entry.MissingBehavior == "" {
			t.Errorf("mapping entry %v missing producer/classification/missing behavior", entry.EventTypes)
		}
		if len(entry.TargetIDKeys) == 0 || len(entry.RecipientKeys) == 0 {
			t.Errorf("mapping entry %v missing target/recipient keys", entry.EventTypes)
		}
		for _, nt := range entry.NoticeTypes {
			coveredNoticeTypes[nt] = true
		}
		for _, eventType := range entry.EventTypes {
			if eventType == "*" {
				continue
			}
			if catalogTypes[eventType] {
				t.Errorf("duplicate catalog event type %s", eventType)
			}
			catalogTypes[eventType] = true
			if entry.InCoverageManifest {
				catalogManifest[eventType] = true
			}
		}
	}
	for _, nt := range AllNoticeTypes {
		if !coveredNoticeTypes[nt] {
			t.Errorf("notice type %s is not covered by EventMappingCatalog", nt)
		}
	}
	for _, eventType := range switchTypes {
		if !catalogTypes[eventType] {
			t.Errorf("Classify event type %s is missing from EventMappingCatalog", eventType)
		}
	}
	for eventType := range catalogTypes {
		found := false
		for _, known := range switchTypes {
			if known == eventType {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("catalog event type %s is not recognized by Classify", eventType)
		}
	}

	manifest := map[string]bool{}
	for _, requirement := range trace.EventCoverageManifest {
		for _, eventType := range requirement.EventTypes {
			manifest[eventType] = true
		}
	}
	for eventType := range catalogManifest {
		if !manifest[eventType] {
			t.Errorf("catalog marks %s as coverage manifest event, but trace manifest omits it", eventType)
		}
	}
	for _, eventType := range switchTypes {
		if manifest[eventType] && !catalogManifest[eventType] {
			t.Errorf("coverage manifest event %s is not marked in EventMappingCatalog", eventType)
		}
	}
	// Recognized aliases beyond the trace coverage manifest stay explicitly
	// owned and listed so no dangling event mapping exists.
	var extras []string
	for eventType := range catalogTypes {
		if !manifest[eventType] {
			extras = append(extras, eventType)
		}
	}
	sort.Strings(extras)
	wantExtras := []string{
		"acceptance.created", "acceptance.decided", "acceptance.pending", "acceptance.rejected",
		"acceptance.requested", "acceptance.returned",
		"baseline.created", "baseline.pending", "baseline.requested",
		"demand.baseline.requested", "demand.review.requested",
		"gate.created", "gate.pending", "gate.rejected", "gate.requested", "gate.returned", "gate.revoked", "gate.started",
		"handover.created", "handover.pending", "handover.rejected", "handover.remind", "handover.reminded",
		"handover.requested", "handover.returned", "handover.revoked",
		"review.approved", "review.completed", "review.created", "review.passed", "review.pending",
		"review.rejected", "review.requested", "review.returned",
	}
	if !reflect.DeepEqual(extras, wantExtras) {
		t.Fatalf("recognized event types beyond coverage manifest = %v, want %v", extras, wantExtras)
	}
}

func TestEventMappingFixtures(t *testing.T) {
	reqID := testUUID(100)
	baselineID := testUUID(201)
	handoverID := testUUID(202)
	gateID := testUUID(203)
	acceptanceID := testUUID(204)
	syncID := testUUID(205)
	taskID := testUUID(206)
	reviewID := testUUID(207)
	reviewer := testUUID(32)

	cases := []struct {
		name       string
		evType     string
		stream     string
		payload    map[string]any
		refs       map[string]any
		wantType   NoticeType
		wantKind   string
		wantID     string
		wantLink   string
		wantTarget []string
	}{
		{
			name: "requirement review category", evType: "demand.requirement.transitioned",
			payload:  map[string]any{"requirement_id": reqID, "to_state_category": "review_pending"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeReviewPending, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "requirement baseline category", evType: "demand.requirement.transitioned",
			payload:  map[string]any{"requirement_id": reqID, "to_state_category": "baseline_pending"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeBaselinePending, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "requirement state fallback", evType: "demand.requirement.transitioned",
			payload:  map[string]any{"requirement_id": reqID, "to_state": "accepting"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeAcceptancePending, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "requirement returned", evType: "demand.requirement.transitioned",
			payload:  map[string]any{"requirement_id": reqID, "action": "return", "comment": "needs work"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeReturned, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "requirement status changed fallback", evType: "demand.requirement.transitioned",
			payload:  map[string]any{"requirement_id": reqID, "to_state": "in_progress"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeStatusChanged, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "baseline requested alias", evType: "baseline.requested",
			payload:  map[string]any{"requirement_id": reqID, "baseline_id": baselineID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeBaselinePending, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "baseline confirmed status", evType: "demand.baseline.confirmed",
			payload:  map[string]any{"requirement_id": reqID, "baseline_id": baselineID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeStatusChanged, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "review requested alias", evType: "review.requested",
			payload:  map[string]any{"requirement_id": reqID},
			refs:     map[string]any{"reviewer_ids": []any{reviewer}},
			wantType: TypeReviewPending, wantKind: "requirement", wantID: reqID,
			wantLink: "/collab/requirements/" + reqID, wantTarget: []string{reviewer},
		},
		{
			name: "review requested alias review_id only falls back to event history", evType: "review.requested",
			stream:   "review:" + reviewID,
			payload:  map[string]any{"review_id": reviewID},
			refs:     map[string]any{"reviewer_ids": []any{reviewer}},
			wantType: TypeReviewPending, wantKind: "review", wantID: reviewID,
			wantLink: "/collab/history?event=" + testUUID(500), wantTarget: []string{reviewer},
		},
		{
			name: "handover created", evType: "handover.created",
			payload:  map[string]any{"handover_id": handoverID, "requirement_id": reqID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeHandoverPending, wantKind: "handover", wantID: handoverID,
			wantLink: "/collab/handovers/" + handoverID, wantTarget: []string{reviewer},
		},
		{
			name: "handover decided reminder", evType: "handover.decided",
			payload:  map[string]any{"handover_id": handoverID, "action": "remind"},
			refs:     map[string]any{"receivers": []any{reviewer}},
			wantType: TypeHandoverPending, wantKind: "handover", wantID: handoverID,
			wantLink: "/collab/handovers/" + handoverID, wantTarget: []string{reviewer},
		},
		{
			name: "handover decided reject", evType: "handover.decided",
			payload:  map[string]any{"handover_id": handoverID, "action": "reject"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeReturned, wantKind: "handover", wantID: handoverID,
			wantLink: "/collab/handovers/" + handoverID, wantTarget: []string{reviewer},
		},
		{
			name: "handover accepted", evType: "handover.accepted",
			payload:  map[string]any{"handover_id": handoverID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeStatusChanged, wantKind: "handover", wantID: handoverID,
			wantLink: "/collab/handovers/" + handoverID, wantTarget: []string{reviewer},
		},
		{
			name: "gate created", evType: "gate.created",
			payload:  map[string]any{"gate_id": gateID, "requirement_id": reqID},
			refs:     map[string]any{"checker_ids": []any{reviewer}},
			wantType: TypeGatePending, wantKind: "gate", wantID: gateID,
			wantLink: "/collab/reviews/" + gateID, wantTarget: []string{reviewer},
		},
		{
			name: "gate voted pending", evType: "gate.voted",
			payload:  map[string]any{"gate_id": gateID, "result": "pending"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeGatePending, wantKind: "gate", wantID: gateID,
			wantLink: "/collab/reviews/" + gateID, wantTarget: []string{reviewer},
		},
		{
			name: "gate voted returned", evType: "gate.voted",
			payload:  map[string]any{"gate_id": gateID, "result": "returned"},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeReturned, wantKind: "gate", wantID: gateID,
			wantLink: "/collab/reviews/" + gateID, wantTarget: []string{reviewer},
		},
		{
			name: "gate changed missing status", evType: "delivery.gate.changed",
			payload:  map[string]any{"gate_id": gateID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeStatusChanged, wantKind: "gate", wantID: gateID,
			wantLink: "/collab/reviews/" + gateID, wantTarget: []string{reviewer},
		},
		{
			name: "acceptance created", evType: "acceptance.created",
			payload:  map[string]any{"acceptance_id": acceptanceID, "requirement_id": reqID},
			refs:     map[string]any{"acceptance_assignee_ids": []any{reviewer}},
			wantType: TypeAcceptancePending, wantKind: "acceptance", wantID: acceptanceID,
			wantLink: "/collab/acceptances/" + acceptanceID, wantTarget: []string{reviewer},
		},
		{
			name: "acceptance changed pending", evType: "delivery.acceptance.changed",
			payload:  map[string]any{"acceptance_id": acceptanceID, "status": "pending"},
			refs:     map[string]any{"acceptance_assignee_ids": []any{reviewer}},
			wantType: TypeAcceptancePending, wantKind: "acceptance", wantID: acceptanceID,
			wantLink: "/collab/acceptances/" + acceptanceID, wantTarget: []string{reviewer},
		},
		{
			name: "acceptance changed missing status", evType: "delivery.acceptance.changed",
			payload:  map[string]any{"acceptance_id": acceptanceID},
			refs:     map[string]any{"acceptance_assignee_ids": []any{reviewer}},
			wantType: TypeStatusChanged, wantKind: "acceptance", wantID: acceptanceID,
			wantLink: "/collab/acceptances/" + acceptanceID, wantTarget: []string{reviewer},
		},
		{
			name: "acceptance rejected", evType: "acceptance.rejected",
			payload:  map[string]any{"acceptance_id": acceptanceID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeReturned, wantKind: "acceptance", wantID: acceptanceID,
			wantLink: "/collab/acceptances/" + acceptanceID, wantTarget: []string{reviewer},
		},
		{
			name: "sync failed", evType: trace.EventTypeSyncFailed,
			payload:  map[string]any{"sync_id": syncID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeSyncFailed, wantKind: "sync", wantID: syncID,
			wantTarget: []string{reviewer},
		},
		{
			name: "agent blocked", evType: trace.EventTypeAgentBlocked,
			payload:  map[string]any{"task_id": taskID, "requirement_id": reqID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeAgentBlocked, wantKind: "task", wantID: taskID,
			wantTarget: []string{reviewer},
		},
		{
			name: "agent failed", evType: trace.EventTypeAgentFailed,
			payload:  map[string]any{"task_id": taskID, "requirement_id": reqID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeAgentFailed, wantKind: "task", wantID: taskID,
			wantTarget: []string{reviewer},
		},
		{
			name: "role unmapped", evType: trace.EventTypeRoleUnmapped,
			payload:  map[string]any{"requirement_id": reqID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeRoleUnmapped, wantKind: "requirement", wantID: reqID,
			wantTarget: []string{reviewer},
		},
		{
			name: "failure_kind alias", evType: "custom.failure",
			payload:  map[string]any{"failure_kind": trace.FailureSyncFailed, "sync_id": syncID},
			refs:     map[string]any{"recipient_ids": []any{reviewer}},
			wantType: TypeSyncFailed, wantKind: "sync", wantID: syncID,
			wantTarget: []string{reviewer},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := baseEvent(tc.evType)
			if tc.stream != "" {
				ev.StreamID = tc.stream
			} else {
				ev.StreamID = "requirement:" + reqID
			}
			ev.Actor = trace.UserActor(testUUID(31))
			ev.Payload = tc.payload
			ev.Refs = tc.refs
			gotType, ok := Classify(ev)
			if !ok || gotType != tc.wantType {
				t.Fatalf("Classify() = (%q, %v), want (%q, true)", gotType, ok, tc.wantType)
			}
			obj := BusinessObjectFor(ev, gotType)
			if obj.Kind != tc.wantKind || obj.ID != tc.wantID {
				t.Fatalf("BusinessObjectFor() = %+v, want kind %s id %s", obj, tc.wantKind, tc.wantID)
			}
			link := JumpLinkFor(ev, gotType, obj)
			if tc.wantLink != "" && link != tc.wantLink {
				t.Fatalf("JumpLinkFor() = %q, want %q", link, tc.wantLink)
			}
			res := ResolveRecipients(ev, gotType)
			if !reflect.DeepEqual(res.Recipients, tc.wantTarget) {
				t.Fatalf("ResolveRecipients() = %+v, want %v", res, tc.wantTarget)
			}
			// Target/jump-link route surfaces align with architecture routes.
			if tc.wantType == TypeSyncFailed && link != "/collab/sync?event="+ev.EventID {
				t.Fatalf("sync failure link = %q", link)
			}
			if (tc.wantType == TypeAgentBlocked || tc.wantType == TypeAgentFailed || tc.wantType == TypeRoleUnmapped) &&
				!strings.HasPrefix(link, "/collab/history?event=") {
				t.Fatalf("failure link = %q, want history route", link)
			}
		})
	}
}
