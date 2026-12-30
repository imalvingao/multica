package notice

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

func testUUID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func baseEvent(typ string) trace.EventEnvelope {
	scope := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: testUUID(1), WorkspaceID: testUUID(10), ProjectID: testUUID(20)}
	return trace.EventEnvelope{
		EventID:    testUUID(500),
		TenantID:   testUUID(1),
		Scope:      scope,
		Source:     trace.SourceExecution,
		StreamID:   "requirement:" + testUUID(100),
		Type:       typ,
		Actor:      trace.UserActor(testUUID(31)),
		OccurredAt: "2026-12-27T10:00:00Z",
		TraceID:    testUUID(900),
		Refs:       map[string]any{},
		Payload:    map[string]any{},
	}
}

func TestClassifyNoticeTypes(t *testing.T) {
	cases := []struct {
		name string
		ev   trace.EventEnvelope
		want NoticeType
		ok   bool
	}{
		{name: "review pending", ev: baseEvent("review.requested"), want: TypeReviewPending, ok: true},
		{name: "review returned", ev: baseEvent("review.returned"), want: TypeReturned, ok: true},
		{name: "review passed", ev: baseEvent("review.passed"), want: TypeStatusChanged, ok: true},
		{name: "baseline pending", ev: baseEvent("baseline.requested"), want: TypeBaselinePending, ok: true},
		{name: "handover pending", ev: baseEvent("handover.created"), want: TypeHandoverPending, ok: true},
		{name: "handover reminded", ev: baseEvent("handover.reminded"), want: TypeHandoverPending, ok: true},
		{name: "handover rejected", ev: baseEvent("handover.rejected"), want: TypeReturned, ok: true},
		{name: "gate pending", ev: baseEvent("gate.created"), want: TypeGatePending, ok: true},
		{name: "gate rejected", ev: baseEvent("gate.rejected"), want: TypeReturned, ok: true},
		{name: "acceptance pending", ev: baseEvent("acceptance.requested"), want: TypeAcceptancePending, ok: true},
		{name: "acceptance rejected", ev: baseEvent("acceptance.rejected"), want: TypeReturned, ok: true},
		{name: "baseline confirmed", ev: baseEvent("demand.baseline.confirmed"), want: TypeStatusChanged, ok: true},
		{name: "handover accepted", ev: baseEvent("handover.accepted"), want: TypeStatusChanged, ok: true},
		{name: "sync failed", ev: baseEvent(trace.EventTypeSyncFailed), want: TypeSyncFailed, ok: true},
		{name: "agent blocked", ev: baseEvent(trace.EventTypeAgentBlocked), want: TypeAgentBlocked, ok: true},
		{name: "agent failed", ev: baseEvent(trace.EventTypeAgentFailed), want: TypeAgentFailed, ok: true},
		{name: "role unmapped", ev: baseEvent(trace.EventTypeRoleUnmapped), want: TypeRoleUnmapped, ok: true},
		{name: "generic event ignored", ev: baseEvent("demand.requirement.updated"), ok: false},
		{name: "solution event ignored", ev: baseEvent("delivery.solution.changed"), ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Classify(tc.ev)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("Classify() = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestClassifyPayloadDrivenTransitions(t *testing.T) {
	cases := []struct {
		name    string
		evType  string
		payload map[string]any
		want    NoticeType
	}{
		{name: "requirement to reviewing", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "reviewing"}, want: TypeReviewPending},
		{name: "requirement to baseline", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "to_baseline_confirm"}, want: TypeBaselinePending},
		{name: "requirement handing over", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "handing_over"}, want: TypeHandoverPending},
		{name: "requirement accepting", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "accepting"}, want: TypeAcceptancePending},
		{name: "requirement returned state", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "returned"}, want: TypeReturned},
		{name: "requirement returned flag", evType: "demand.requirement.transitioned", payload: map[string]any{"returned": true}, want: TypeReturned},
		{name: "requirement other state", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "in_progress"}, want: TypeStatusChanged},
		{name: "handover decided reject", evType: "handover.decided", payload: map[string]any{"action": "reject"}, want: TypeReturned},
		{name: "handover decided remind", evType: "handover.decided", payload: map[string]any{"action": "remind"}, want: TypeHandoverPending},
		{name: "handover decided accept", evType: "handover.decided", payload: map[string]any{"action": "accept"}, want: TypeStatusChanged},
		{name: "gate changed pending", evType: "delivery.gate.changed", payload: map[string]any{"status": "pending"}, want: TypeGatePending},
		{name: "gate changed passed", evType: "gate.voted", payload: map[string]any{"result": "passed"}, want: TypeStatusChanged},
		{name: "gate changed returned", evType: "delivery.gate.changed", payload: map[string]any{"status": "returned"}, want: TypeReturned},
		{name: "acceptance pending empty", evType: "delivery.acceptance.changed", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "acceptance returned", evType: "delivery.acceptance.changed", payload: map[string]any{"decision": "returned"}, want: TypeReturned},
		{name: "acceptance passed", evType: "delivery.acceptance.changed", payload: map[string]any{"status": "passed"}, want: TypeStatusChanged},
		{name: "failure_kind payload", evType: "custom.failure", payload: map[string]any{"failure_kind": trace.FailureSyncFailed}, want: TypeSyncFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := baseEvent(tc.evType)
			ev.Payload = tc.payload
			got, ok := Classify(ev)
			if !ok || got != tc.want {
				t.Fatalf("Classify() = (%q, %v), want (%q, true)", got, ok, tc.want)
			}
		})
	}
}

func TestExtractRecipients(t *testing.T) {
	ev := baseEvent("handover.created")
	ev.Actor = trace.UserActor(testUUID(31))
	ev.Payload = map[string]any{
		"reviewer_ids": []any{testUUID(32), testUUID(33)},
		"acceptance_refs": []any{
			map[string]any{"assignee": testUUID(34)},
		},
		"owner": map[string]any{"kind": "agent", "id": testUUID(40)},
	}
	ev.Refs = map[string]any{
		"recipient_ids": []any{testUUID(32), "not-a-uuid"},
	}
	got := ExtractRecipients(ev)
	want := []string{testUUID(32), testUUID(33), testUUID(34)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractRecipients() = %v, want %v", got, want)
	}

	// Human actor is the fallback when no explicit recipient exists.
	fallback := baseEvent("review.requested")
	fallback.Actor = trace.UserActor(testUUID(31))
	if got := ExtractRecipients(fallback); !reflect.DeepEqual(got, []string{testUUID(31)}) {
		t.Fatalf("fallback recipients = %v", got)
	}
	// System actor without explicit recipients produces no notice.
	system := baseEvent(trace.EventTypeSyncFailed)
	system.Actor = trace.SystemActor()
	if got := ExtractRecipients(system); len(got) != 0 {
		t.Fatalf("system recipients = %v, want empty", got)
	}
	// Agent-only receivers are skipped and never fall back to the human actor.
	agentOnly := baseEvent("review.requested")
	agentOnly.Actor = trace.UserActor(testUUID(31))
	agentOnly.Payload = map[string]any{"assignee": map[string]any{"kind": "agent", "id": testUUID(40)}}
	agentOnly.Refs = map[string]any{}
	agentOnly.Payload["recipient_ids"] = []any{map[string]any{"kind": "agent", "id": testUUID(41)}}
	if got := ExtractRecipients(agentOnly); len(got) != 0 {
		t.Fatalf("agent-only recipients = %v, want none", got)
	}
	// Creator metadata is not a recipient when explicit recipients exist.
	creator := baseEvent("handover.created")
	creator.Actor = trace.UserActor(testUUID(31))
	creator.Payload = map[string]any{
		"handover_id":   testUUID(200),
		"created_by":    testUUID(36),
		"recipient_ids": []any{testUUID(32)},
	}
	if got := ExtractRecipients(creator); !reflect.DeepEqual(got, []string{testUUID(32)}) {
		t.Fatalf("creator recipients = %v, want only designated recipient", got)
	}
}

func TestBusinessObjectAndJumpLinks(t *testing.T) {
	cases := []struct {
		name     string
		evType   string
		stream   string
		payload  map[string]any
		typ      NoticeType
		obj      BusinessObject
		linkPart string
	}{
		{
			name: "handover", evType: "handover.created", stream: "requirement:" + testUUID(100),
			payload: map[string]any{"handover_id": testUUID(200)}, typ: TypeHandoverPending,
			obj: BusinessObject{Kind: "handover", ID: testUUID(200)}, linkPart: "/collab/handovers/" + testUUID(200),
		},
		{
			name: "gate", evType: "gate.created", stream: "requirement:" + testUUID(100),
			payload: map[string]any{"gate_id": testUUID(201)}, typ: TypeGatePending,
			obj: BusinessObject{Kind: "gate", ID: testUUID(201)}, linkPart: "/collab/reviews/" + testUUID(201),
		},
		{
			name: "acceptance", evType: "acceptance.requested", stream: "requirement:" + testUUID(100),
			payload: map[string]any{"acceptance_id": testUUID(202)}, typ: TypeAcceptancePending,
			obj: BusinessObject{Kind: "acceptance", ID: testUUID(202)}, linkPart: "/collab/acceptances/" + testUUID(202),
		},
		{
			name: "requirement default", evType: "demand.requirement.transitioned", stream: "requirement:" + testUUID(100),
			payload: map[string]any{"requirement_id": testUUID(100)}, typ: TypeReviewPending,
			obj: BusinessObject{Kind: "requirement", ID: testUUID(100)}, linkPart: "/collab/requirements/" + testUUID(100),
		},
		{
			name: "sync failure", evType: trace.EventTypeSyncFailed, stream: "failure:" + testUUID(500),
			payload: map[string]any{}, typ: TypeSyncFailed,
			obj: BusinessObject{Kind: "event", ID: testUUID(500)}, linkPart: "/collab/sync?event=" + testUUID(500),
		},
		{
			name: "agent failure", evType: trace.EventTypeAgentBlocked, stream: "requirement:" + testUUID(100),
			payload: map[string]any{"task_id": testUUID(300)}, typ: TypeAgentBlocked,
			obj: BusinessObject{Kind: "task", ID: testUUID(300)}, linkPart: "/collab/history?event=" + testUUID(500),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := baseEvent(tc.evType)
			ev.StreamID = tc.stream
			ev.Payload = tc.payload
			gotObj := BusinessObjectFor(ev, tc.typ)
			if gotObj != tc.obj {
				t.Fatalf("BusinessObjectFor() = %+v, want %+v", gotObj, tc.obj)
			}
			if link := JumpLinkFor(ev, tc.typ, gotObj); link != tc.linkPart {
				t.Fatalf("JumpLinkFor() = %q, want %q", link, tc.linkPart)
			}
		})
	}
}

func TestRequiredPermissionMapping(t *testing.T) {
	cases := []struct {
		evType string
		typ    NoticeType
		want   collabv1.Permission
	}{
		{"handover.created", TypeHandoverPending, collabv1.PermHandoverRead},
		{"gate.created", TypeGatePending, collabv1.PermGateRead},
		{"delivery.gate.changed", TypeStatusChanged, collabv1.PermGateRead},
		{"acceptance.requested", TypeAcceptancePending, collabv1.PermAcceptanceRead},
		{"delivery.acceptance.changed", TypeStatusChanged, collabv1.PermAcceptanceRead},
		{"demand.requirement.transitioned", TypeStatusChanged, collabv1.PermRequirementRead},
		{"demand.baseline.confirmed", TypeStatusChanged, collabv1.PermRequirementRead},
		{"review.requested", TypeReviewPending, collabv1.PermReviewRead},
		{trace.EventTypeSyncFailed, TypeSyncFailed, collabv1.PermSyncRead},
		{trace.EventTypeAgentBlocked, TypeAgentBlocked, collabv1.PermEventRead},
		{trace.EventTypeAgentFailed, TypeAgentFailed, collabv1.PermEventRead},
		{trace.EventTypeRoleUnmapped, TypeRoleUnmapped, collabv1.PermEventRead},
		{"unknown.event", TypeStatusChanged, collabv1.PermRequirementRead},
	}
	for _, tc := range cases {
		if got := RequiredPermission(baseEvent(tc.evType), tc.typ); got != tc.want {
			t.Errorf("RequiredPermission(%s) = %s, want %s", tc.evType, got, tc.want)
		}
	}
	unknownStream := baseEvent("unknown.event")
	unknownStream.StreamID = "custom:" + testUUID(7)
	if got := RequiredPermission(unknownStream, TypeStatusChanged); got != collabv1.PermEventRead {
		t.Errorf("unknown stream permission = %s, want event.read", got)
	}
}

func TestClassifyExplicitCategoryAndNoEmptyPending(t *testing.T) {
	cases := []struct {
		name    string
		evType  string
		payload map[string]any
		want    NoticeType
	}{
		{name: "requirement category overrides state code", evType: "demand.requirement.transitioned", payload: map[string]any{"to_state": "in_progress", "to_state_category": "acceptance_pending"}, want: TypeAcceptancePending},
		{name: "requirement state_category hint", evType: "demand.requirement.transitioned", payload: map[string]any{"state_category": "baseline_pending", "to_state": "unknown"}, want: TypeBaselinePending},
		{name: "requirement notice_type hint", evType: "demand.requirement.transitioned", payload: map[string]any{"notice_type": "returned", "to_state": "reviewing"}, want: TypeReturned},
		{name: "requirement missing state is not pending", evType: "demand.requirement.transitioned", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "requirement pending flag is not pending without category", evType: "demand.requirement.transitioned", payload: map[string]any{"pending": true}, want: TypeStatusChanged},
		{name: "requirement pending flag overrides state code fallback", evType: "demand.requirement.transitioned", payload: map[string]any{"pending": true, "to_state": "reviewing"}, want: TypeStatusChanged},
		{name: "gate empty result is status changed", evType: "delivery.gate.changed", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "gate voted empty result is status changed", evType: "gate.voted", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "gate explicit waiting", evType: "delivery.gate.changed", payload: map[string]any{"status": "waiting"}, want: TypeGatePending},
		{name: "gate pending marker", evType: "gate.voted", payload: map[string]any{"pending": true}, want: TypeGatePending},
		{name: "gate category returned", evType: "delivery.gate.changed", payload: map[string]any{"state_category": "returned"}, want: TypeReturned},
		{name: "acceptance empty result is status changed", evType: "delivery.acceptance.changed", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "acceptance explicit created", evType: "delivery.acceptance.changed", payload: map[string]any{"status": "created"}, want: TypeAcceptancePending},
		{name: "acceptance pending marker", evType: "acceptance.decided", payload: map[string]any{"is_pending": true}, want: TypeAcceptancePending},
		{name: "handover decided empty is status changed", evType: "handover.decided", payload: map[string]any{}, want: TypeStatusChanged},
		{name: "handover category handover pending", evType: "handover.decided", payload: map[string]any{"state_category": "handover_pending"}, want: TypeHandoverPending},
		{name: "handover cross-family hint ignored", evType: "handover.decided", payload: map[string]any{"state_category": "review_pending"}, want: TypeStatusChanged},
		{name: "gate cross-family hint ignored", evType: "delivery.gate.changed", payload: map[string]any{"notice_hint": "baseline_pending"}, want: TypeStatusChanged},
		{name: "acceptance cross-family hint ignored", evType: "acceptance.decided", payload: map[string]any{"notice_type": "review_pending"}, want: TypeStatusChanged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := baseEvent(tc.evType)
			ev.Payload = tc.payload
			got, ok := Classify(ev)
			if !ok || got != tc.want {
				t.Fatalf("Classify() = (%q, %v), want (%q, true)", got, ok, tc.want)
			}
		})
	}
}

func TestResolveRecipientsExplicitAndFallbackRules(t *testing.T) {
	actor := testUUID(31)
	designated := testUUID(32)
	creator := testUUID(36)

	t.Run("explicit recipient only, actor and creator ignored", func(t *testing.T) {
		ev := baseEvent("handover.created")
		ev.Actor = trace.UserActor(actor)
		ev.Payload = map[string]any{"created_by": creator, "recipient_ids": []any{designated}}
		res := ResolveRecipients(ev, TypeHandoverPending)
		if !reflect.DeepEqual(res.Recipients, []string{designated}) || res.Source != RecipientSourceExplicit || !res.Explicit {
			t.Fatalf("resolution = %+v, want only designated recipient", res)
		}
	})

	t.Run("agent-only explicit recipient does not fallback", func(t *testing.T) {
		ev := baseEvent("review.requested")
		ev.Actor = trace.UserActor(actor)
		ev.Payload = map[string]any{"recipient_ids": []any{map[string]any{"kind": "agent", "id": testUUID(40)}}}
		res := ResolveRecipients(ev, TypeReviewPending)
		if len(res.Recipients) != 0 || !res.Explicit || res.Reason != RecipientReasonAgentOnly {
			t.Fatalf("resolution = %+v, want agent_only_recipients", res)
		}
	})

	t.Run("invalid explicit recipient does not fallback", func(t *testing.T) {
		ev := baseEvent("review.requested")
		ev.Actor = trace.UserActor(actor)
		ev.Refs = map[string]any{"recipient_ids": []any{"not-a-uuid"}}
		res := ResolveRecipients(ev, TypeReviewPending)
		if len(res.Recipients) != 0 || res.Reason != RecipientReasonInvalid {
			t.Fatalf("resolution = %+v, want invalid_recipients", res)
		}
	})

	t.Run("empty explicit recipient does not fallback", func(t *testing.T) {
		ev := baseEvent("review.requested")
		ev.Actor = trace.UserActor(actor)
		ev.Payload = map[string]any{"recipient_ids": []any{}}
		res := ResolveRecipients(ev, TypeReviewPending)
		if len(res.Recipients) != 0 || res.Reason != RecipientReasonEmpty {
			t.Fatalf("resolution = %+v, want empty_recipients", res)
		}
	})

	t.Run("pending without explicit recipients has no actor fallback", func(t *testing.T) {
		ev := baseEvent("review.requested")
		ev.Actor = trace.UserActor(actor)
		res := ResolveRecipients(ev, TypeReviewPending)
		if len(res.Recipients) != 0 || res.Reason != RecipientReasonMissing {
			t.Fatalf("resolution = %+v, want missing_recipient", res)
		}
	})

	t.Run("returned without explicit recipients has no actor fallback", func(t *testing.T) {
		ev := baseEvent("review.returned")
		ev.Actor = trace.UserActor(actor)
		res := ResolveRecipients(ev, TypeReturned)
		if len(res.Recipients) != 0 || res.Reason != RecipientReasonMissing {
			t.Fatalf("resolution = %+v, want missing_recipient", res)
		}
	})

	t.Run("status_changed falls back to human actor without explicit fields", func(t *testing.T) {
		ev := baseEvent("demand.requirement.transitioned")
		ev.Actor = trace.UserActor(actor)
		res := ResolveRecipients(ev, TypeStatusChanged)
		if !reflect.DeepEqual(res.Recipients, []string{actor}) || res.Source != RecipientSourceActorFallback {
			t.Fatalf("resolution = %+v, want actor fallback", res)
		}
	})

	t.Run("system actor never falls back", func(t *testing.T) {
		ev := baseEvent(trace.EventTypeSyncFailed)
		ev.Actor = trace.SystemActor()
		res := ResolveRecipients(ev, TypeStatusChanged)
		if len(res.Recipients) != 0 || res.Reason != RecipientReasonMissing {
			t.Fatalf("resolution = %+v, want missing_recipient", res)
		}
	})
}
