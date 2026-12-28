package notice

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

type noticeFixture struct {
	t *testing.T

	ctx context.Context

	tenantA, tenantB         string
	wsA, wsB                 string
	projA, projB, projNoAcc  string
	adminA, memberA, memberB string
	guestA, noAccessA        string
	outsiderB                string

	dir        *collabv1.MemoryDirectory
	policies   *collabv1.MemoryPolicyStore
	audit      *collabv1.MemoryAuditSink
	authorizer *collabv1.Authorizer
	events     *trace.MemoryEventStore
	store      *MemoryStore
	svc        *Service
	now        time.Time
}

func newNoticeFixture(t *testing.T) *noticeFixture {
	t.Helper()
	h := &noticeFixture{
		t:         t,
		ctx:       context.Background(),
		tenantA:   testUUID(1),
		tenantB:   testUUID(2),
		wsA:       testUUID(10),
		wsB:       testUUID(11),
		projA:     testUUID(20),
		projB:     testUUID(21),
		projNoAcc: testUUID(22),
		adminA:    testUUID(30),
		memberA:   testUUID(31),
		memberB:   testUUID(32),
		guestA:    testUUID(33),
		noAccessA: testUUID(34),
		outsiderB: testUUID(35),
		now:       time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
	}
	h.dir = collabv1.NewMemoryDirectory()
	h.policies = collabv1.NewMemoryPolicyStore()
	h.audit = collabv1.NewMemoryAuditSink()
	h.events = trace.NewMemoryEventStore()
	h.events.Now = func() time.Time { return h.now }
	h.store = NewMemoryStore()
	h.authorizer = &collabv1.Authorizer{
		Directory:    h.dir,
		Policies:     h.policies,
		Audit:        h.audit,
		TenantModeOn: true,
		Now:          func() time.Time { return h.now },
	}

	h.dir.AddTenant(collabv1.TenantRecord{ID: h.tenantA})
	h.dir.AddTenant(collabv1.TenantRecord{ID: h.tenantB})
	for _, u := range []string{h.adminA, h.memberA, h.memberB, h.guestA, h.noAccessA} {
		role := "member"
		switch u {
		case h.adminA:
			role = "admin"
		case h.guestA:
			role = "guest"
		}
		h.dir.AddMembership(collabv1.MembershipRecord{TenantID: h.tenantA, UserID: u, Role: role})
		h.dir.AddUserEpoch(u, 1)
	}
	h.dir.AddMembership(collabv1.MembershipRecord{TenantID: h.tenantB, UserID: h.outsiderB, Role: "admin"})
	h.dir.AddUserEpoch(h.outsiderB, 1)

	h.dir.AddWorkspace(collabv1.WorkspaceRecord{ID: h.wsA, TenantID: h.tenantA})
	h.dir.AddWorkspace(collabv1.WorkspaceRecord{ID: h.wsB, TenantID: h.tenantB})
	h.dir.AddWorkspaceMember(h.wsA, h.adminA, "owner")
	h.dir.AddWorkspaceMember(h.wsA, h.memberA, "member")
	h.dir.AddWorkspaceMember(h.wsA, h.memberB, "member")
	h.dir.AddWorkspaceMember(h.wsA, h.guestA, "guest")
	h.dir.AddWorkspaceMember(h.wsA, h.noAccessA, "member")
	h.dir.AddWorkspaceMember(h.wsB, h.outsiderB, "owner")

	h.dir.AddProject(collabv1.ProjectRecord{ID: h.projA, WorkspaceID: h.wsA, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.memberA})
	h.dir.AddProject(collabv1.ProjectRecord{ID: h.projNoAcc, WorkspaceID: h.wsA, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProject(collabv1.ProjectRecord{ID: h.projB, WorkspaceID: h.wsB, TenantID: h.tenantB, Visibility: "members", LeadUserID: h.outsiderB})
	for _, u := range []string{h.adminA, h.memberA, h.memberB, h.guestA} {
		h.dir.AddProjectMember(h.projA, u)
	}
	h.dir.AddProjectMember(h.projNoAcc, h.adminA)
	h.dir.AddProjectMember(h.projB, h.outsiderB)

	h.svc = NewService(h.store, h.events, h.authorizer, h.audit)
	h.svc.Now = func() time.Time { return h.now }
	return h
}

func (h *noticeFixture) scopeProjA() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA, ProjectID: h.projA}
}

func (h *noticeFixture) scopeProjNoAccess() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA, ProjectID: h.projNoAcc}
}

func (h *noticeFixture) scopeTenantA() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: h.tenantA}
}

func (h *noticeFixture) identity(userID string) collabv1.Identity {
	return collabv1.Identity{TenantID: h.tenantA, UserID: userID, EffectiveUserID: userID, ActorType: "user", Source: "jwt"}
}

func (h *noticeFixture) advance(d time.Duration) {
	h.now = h.now.Add(d)
}

func (h *noticeFixture) appendEvent(typ string, scope collabv1.Scope, actor trace.EventActor, payload, refs map[string]any) trace.EventEnvelope {
	h.t.Helper()
	if refs == nil {
		refs = map[string]any{}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	ev, err := h.events.Append(h.ctx, trace.EventInput{
		TenantID:   scope.TenantID,
		Scope:      scope,
		Source:     trace.SourceExecution,
		EntityType: "requirement",
		EntityID:   testUUID(100),
		Type:       typ,
		Actor:      actor,
		OccurredAt: h.now,
		TraceID:    testUUID(900),
		Refs:       refs,
		Payload:    payload,
	})
	if err != nil {
		h.t.Fatalf("appendEvent(%s): %v", typ, err)
	}
	return ev
}

func (h *noticeFixture) list(userID string, scope collabv1.Scope, opts ListOptions, limit int) (ListResult, *collabv1.Error) {
	h.t.Helper()
	page := collabv1.Page{Limit: limit}
	return h.svc.List(h.ctx, h.identity(userID), scope, opts, page, testUUID(901))
}

func findAudit(records []collabv1.AuditRecord, action, result, reason string) []collabv1.AuditRecord {
	out := make([]collabv1.AuditRecord, 0)
	for _, rec := range records {
		if rec.Action == action && rec.Result == result && (reason == "" || rec.ReasonCode == reason) {
			out = append(out, rec)
		}
	}
	return out
}

func TestHandleEventCreatesDeduplicatedNoticesForRecipients(t *testing.T) {
	h := newNoticeFixture(t)
	handoverID := testUUID(200)
	ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"handover_id":  handoverID,
		"reviewer_ids": []any{h.memberA, h.memberB, h.memberA, "not-a-uuid"},
	}, map[string]any{})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	// Replaying the same event must not duplicate notices or outbox rows.
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() replay error = %v", err)
	}
	rows, err := h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	if err != nil {
		t.Fatalf("ListOutboxForEvent() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("outbox rows = %d, want 2 (one per deduplicated recipient)", len(rows))
	}
	for _, row := range rows {
		if row.Status != OutboxSent || row.Attempt != 1 || row.Lease != nil {
			t.Errorf("outbox row = %+v, want sent after one attempt", row)
		}
	}
	for _, recipient := range []string{h.memberA, h.memberB} {
		res, listErr := h.list(recipient, h.scopeTenantA(), ListOptions{}, 50)
		if listErr != nil {
			t.Fatalf("List(%s) error = %v", recipient, listErr)
		}
		if len(res.Items) != 1 {
			t.Fatalf("List(%s) items = %d, want 1", recipient, len(res.Items))
		}
		item := res.Items[0]
		if item.Type != TypeHandoverPending || item.State != NoticeStateUnread || item.Rev != 1 {
			t.Errorf("notice = %+v, want unread handover_pending rev 1", item)
		}
		if item.EventID != ev.EventID || item.UserID != recipient {
			t.Errorf("notice identity = %+v, want event %s user %s", item, ev.EventID, recipient)
		}
		if item.BusinessObject != (BusinessObject{Kind: "handover", ID: handoverID}) {
			t.Errorf("business object = %+v, want handover %s", item.BusinessObject, handoverID)
		}
		if item.JumpLink != "/collab/handovers/"+handoverID {
			t.Errorf("jump link = %q", item.JumpLink)
		}
		if item.ReadAt != nil {
			t.Errorf("unread notice read_at = %v, want nil", *item.ReadAt)
		}
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "success", "")); got != 2 {
		t.Errorf("delivery success audits = %d, want 2", got)
	}
}

func TestHandleEventAllKeyEventTypes(t *testing.T) {
	h := newNoticeFixture(t)
	cases := []struct {
		typ      string
		payload  map[string]any
		wantType NoticeType
		link     string
	}{
		{"review.requested", map[string]any{"requirement_id": testUUID(100)}, TypeReviewPending, "/collab/requirements/" + testUUID(100)},
		{"baseline.requested", map[string]any{"baseline_id": testUUID(201)}, TypeBaselinePending, "/collab/requirements/" + testUUID(100)},
		{"handover.reminded", map[string]any{"handover_id": testUUID(202)}, TypeHandoverPending, "/collab/handovers/" + testUUID(202)},
		{"gate.requested", map[string]any{"gate_id": testUUID(203)}, TypeGatePending, "/collab/reviews/" + testUUID(203)},
		{"acceptance.requested", map[string]any{"acceptance_id": testUUID(204)}, TypeAcceptancePending, "/collab/acceptances/" + testUUID(204)},
		{"review.returned", map[string]any{"requirement_id": testUUID(100)}, TypeReturned, "/collab/requirements/" + testUUID(100)},
		{"demand.baseline.confirmed", map[string]any{"requirement_id": testUUID(100)}, TypeStatusChanged, "/collab/requirements/" + testUUID(100)},
		{trace.EventTypeSyncFailed, map[string]any{"sync_id": testUUID(205)}, TypeSyncFailed, ""},
		{trace.EventTypeAgentBlocked, map[string]any{"task_id": testUUID(206)}, TypeAgentBlocked, ""},
		{trace.EventTypeAgentFailed, map[string]any{"task_id": testUUID(206)}, TypeAgentFailed, ""},
		{trace.EventTypeRoleUnmapped, map[string]any{"task_id": testUUID(206)}, TypeRoleUnmapped, ""},
	}
	for i, tc := range cases {
		ev := h.appendEvent(tc.typ, h.scopeProjA(), trace.UserActor(h.memberA), tc.payload, map[string]any{
			"recipient_id": h.memberA,
		})
		h.advance(time.Second)
		if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
			t.Fatalf("HandleEvent(%s) error = %v", tc.typ, err)
		}
		if tc.link == "" {
			continue
		}
		res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: ""}, 50)
		if listErr != nil {
			t.Fatalf("List after %s error = %v", tc.typ, listErr)
		}
		found := false
		for _, item := range res.Items {
			if item.EventID == ev.EventID {
				found = true
				if item.Type != tc.wantType || item.JumpLink != tc.link {
					t.Errorf("case %d (%s) = type %s link %s, want %s %s", i, tc.typ, item.Type, item.JumpLink, tc.wantType, tc.link)
				}
			}
		}
		if !found {
			t.Errorf("case %d (%s): notice for event %s not listed", i, tc.typ, ev.EventID)
		}
	}
	// Failure notices route to history with the event id in the query string.
	res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{Types: []string{string(TypeAgentBlocked)}}, 50)
	if listErr != nil || len(res.Items) != 1 {
		t.Fatalf("agent_blocked list = %+v, %v", res, listErr)
	}
	if !strings.HasPrefix(res.Items[0].JumpLink, "/collab/history?event=") {
		t.Errorf("agent_blocked jump link = %q", res.Items[0].JumpLink)
	}
}

func TestNotifyFailureSubscribesOnceThroughTraceService(t *testing.T) {
	h := newNoticeFixture(t)
	traceSvc := &trace.Service{Events: h.events, Notifier: h.svc, Subscriber: h.svc}
	traceSvc.Now = func() time.Time { return h.now }
	ev, err := traceSvc.ReportFailure(h.ctx, trace.FailureReport{
		Kind:       trace.FailureAgentBlocked,
		Source:     trace.SourceExecution,
		Scope:      h.scopeProjA(),
		Actor:      trace.UserActor(h.memberA),
		EntityType: "requirement",
		EntityID:   testUUID(100),
		TaskID:     testUUID(300),
		Reason:     "agent blocked on pending decision",
		OccurredAt: h.now,
		Refs:       map[string]any{"owner_id": h.memberA},
		Payload:    map[string]any{"handover_id": testUUID(202)},
	})
	if err != nil {
		t.Fatalf("ReportFailure() error = %v", err)
	}
	rows, err := h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	if err != nil {
		t.Fatalf("ListOutboxForEvent() error = %v", err)
	}
	if len(rows) != 1 || rows[0].Status != OutboxSent {
		t.Fatalf("failure outbox rows = %+v, want one sent row", rows)
	}
	res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 50)
	if listErr != nil || len(res.Items) != 1 {
		t.Fatalf("failure notice list = %+v, %v", res, listErr)
	}
	if res.Items[0].Type != TypeAgentBlocked || res.Items[0].EventID != ev.EventID {
		t.Errorf("failure notice = %+v", res.Items[0])
	}

	// Events appended through AppendEvent invoke the subscriber exactly once.
	beforeAudit := len(findAudit(h.audit.Records(), "notice.deliver", "success", ""))
	appended, err := traceSvc.AppendEvent(h.ctx, trace.EventInput{
		TenantID:   h.tenantA,
		Scope:      h.scopeProjA(),
		Source:     trace.SourceDemand,
		EntityType: "requirement",
		EntityID:   testUUID(100),
		Type:       "review.requested",
		Actor:      trace.UserActor(h.memberA),
		OccurredAt: h.now,
		TraceID:    testUUID(900),
		Refs:       map[string]any{"reviewer_id": h.memberB},
		Payload:    map[string]any{"requirement_id": testUUID(100)},
	})
	if err != nil {
		t.Fatalf("AppendEvent() error = %v", err)
	}
	resB, listErr := h.list(h.memberB, h.scopeTenantA(), ListOptions{}, 50)
	if listErr != nil {
		t.Fatalf("memberB list error = %v", listErr)
	}
	count := 0
	for _, item := range resB.Items {
		if item.EventID == appended.EventID {
			count++
			if item.Type != TypeReviewPending {
				t.Errorf("appended event notice type = %s", item.Type)
			}
		}
	}
	if count != 1 {
		t.Fatalf("appended event notices = %d, want 1", count)
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "success", "")); got != beforeAudit+1 {
		t.Errorf("delivery success audits = %d, want %d", got, beforeAudit+1)
	}
}

type missingEventReader struct{}

func (missingEventReader) GetEvent(context.Context, string, string) (trace.EventEnvelope, bool, error) {
	return trace.EventEnvelope{}, false, nil
}

func TestNotifyFailureSynthesizesEnvelopeWhenEventMissing(t *testing.T) {
	h := newNoticeFixture(t)
	svc := NewService(h.store, missingEventReader{}, h.authorizer, h.audit)
	svc.Now = func() time.Time { return h.now }
	eventID := testUUID(777)
	err := svc.NotifyFailure(h.ctx, trace.FailureNotification{
		EventID:    eventID,
		TenantID:   h.tenantA,
		Kind:       trace.FailureSyncFailed,
		Type:       trace.EventTypeSyncFailed,
		Reason:     "sync timeout",
		ErrorCode:  "E_SYNC_TIMEOUT",
		Scope:      h.scopeProjA(),
		OccurredAt: h.now.Format(time.RFC3339),
		Refs:       map[string]any{"target_user_id": h.memberA, "sync_id": testUUID(205)},
	})
	if err != nil {
		t.Fatalf("NotifyFailure() error = %v", err)
	}
	stored, _, err := h.store.ListNotices(h.ctx, NoticeFilter{TenantID: h.tenantA, UserID: h.memberA}, time.Time{}, "", 10)
	if err != nil || len(stored) != 1 {
		t.Fatalf("synthetic failure stored notices = %+v, %v", stored, err)
	}
	if stored[0].EventID != eventID || stored[0].UserID != h.memberA {
		t.Errorf("synthetic stored notice = %+v", stored[0])
	}
	rows, err := h.store.ListOutboxForEvent(h.ctx, h.tenantA, eventID)
	if err != nil || len(rows) != 1 || rows[0].Status != OutboxSent || rows[0].Destination != NoticeDestinationPrefix+h.memberA {
		t.Fatalf("synthetic outbox rows = %+v, %v", rows, err)
	}
}

func TestListFiltersPrefiltersBeforePagination(t *testing.T) {
	h := newNoticeFixture(t)
	makeAllowed := func(id string, at time.Time) (trace.EventEnvelope, NoticeRecord) {
		h.now = at
		ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
			"handover_id": id,
		}, map[string]any{"recipient_id": h.memberA})
		rec, _, err := h.store.CreateNotice(h.ctx, NoticeRecord{
			TenantID: h.tenantA, Scope: ev.Scope, Rev: 1, CreatedBy: h.memberA, UpdatedBy: h.memberA,
			CreatedAt: at, UpdatedAt: at, EventID: ev.EventID, UserID: h.memberA,
		})
		if err != nil {
			t.Fatalf("CreateNotice() error = %v", err)
		}
		return ev, rec
	}
	t1 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	_, rec1 := makeAllowed(testUUID(301), t1)
	t3 := t1.Add(2 * time.Minute)
	ev3, rec3 := makeAllowed(testUUID(303), t3)
	t4 := t1.Add(3 * time.Minute)
	ev4, rec4 := makeAllowed(testUUID(304), t4)

	// Inaccessible-scope notice created between allowed rows: it must be
	// filtered before pagination and never consume a page slot.
	t2 := t1.Add(time.Minute)
	h.now = t2
	inaccessibleEv := h.appendEvent("handover.created", h.scopeProjNoAccess(), trace.UserActor(h.adminA), map[string]any{
		"handover_id": testUUID(302),
	}, map[string]any{})
	inaccessible, _, err := h.store.CreateNotice(h.ctx, NoticeRecord{
		TenantID: h.tenantA, Scope: inaccessibleEv.Scope, Rev: 1, CreatedBy: h.adminA, UpdatedBy: h.adminA,
		CreatedAt: t2, UpdatedAt: t2, EventID: inaccessibleEv.EventID, UserID: h.memberA,
	})
	if err != nil {
		t.Fatalf("CreateNotice(inaccessible) error = %v", err)
	}
	_ = rec1

	// Page 1 with limit 1 must return the newest allowed notice.
	res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 1)
	if listErr != nil {
		t.Fatalf("List page1 error = %v", listErr)
	}
	if len(res.Items) != 1 || res.Items[0].ID != rec4.ID || !res.HasMore {
		t.Fatalf("page1 = %+v, want rec4 and hasMore", res)
	}
	page2 := collabv1.Page{Limit: 1, AfterKey: res.NextSortKey, AfterID: res.NextID}
	res2, listErr := h.svc.List(h.ctx, h.identity(h.memberA), h.scopeTenantA(), ListOptions{}, page2, testUUID(901))
	if listErr != nil {
		t.Fatalf("List page2 error = %v", listErr)
	}
	if len(res2.Items) != 1 || res2.Items[0].ID != rec3.ID || !res2.HasMore {
		t.Fatalf("page2 = %+v, want rec3 and hasMore", res2)
	}
	page3 := collabv1.Page{Limit: 1, AfterKey: res2.NextSortKey, AfterID: res2.NextID}
	res3, listErr := h.svc.List(h.ctx, h.identity(h.memberA), h.scopeTenantA(), ListOptions{}, page3, testUUID(901))
	if listErr != nil {
		t.Fatalf("List page3 error = %v", listErr)
	}
	if len(res3.Items) != 1 || res3.Items[0].ID != rec1.ID || res3.HasMore {
		t.Fatalf("page3 = %+v, want rec1 without more", res3)
	}
	for _, r := range []ListResult{res, res2, res3} {
		for _, item := range r.Items {
			if item.ID == inaccessible.ID || item.EventID == inaccessibleEv.EventID {
				t.Fatalf("inaccessible notice leaked: %+v", item)
			}
		}
	}

	// Type, state and id filters.
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{Types: []string{string(TypeHandoverPending)}}, 10); err != nil || len(got.Items) != 3 {
		t.Fatalf("type filter = %d items, %v; want 3", len(got.Items), err)
	}
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{Types: []string{string(TypeReviewPending)}}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("unmatched type filter = %d items, %v; want 0", len(got.Items), err)
	}
	if _, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: rec3.ID}, 10); err != nil {
		t.Fatalf("id detail error = %v", err)
	}
	if view, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: rec3.ID}, 10); err != nil || len(view.Items) != 1 || view.Items[0].EventID != ev3.EventID {
		t.Fatalf("id detail = %+v, %v", view, err)
	}
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: rec4.ID}, 10); err != nil || len(got.Items) != 1 || got.Items[0].EventID != ev4.EventID {
		t.Fatalf("id detail rec4 = %+v, %v", got, err)
	}
	h.audit.Reset()
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: inaccessible.ID}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("inaccessible id detail = %+v, %v; want empty", got, err)
	}
	denials := findAudit(h.audit.Records(), "notice.read", "denied", "permission_denied")
	if len(denials) != 1 {
		t.Fatalf("inaccessible detail denial audits = %d, want 1", len(denials))
	}
	if denials[0].TargetType != "notice" || denials[0].RequestID != testUUID(901) {
		t.Errorf("denial audit = %+v", denials[0])
	}
	h.audit.Reset()
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: testUUID(999)}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("missing id detail = %+v, %v", got, err)
	}
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", "not_found_or_denied"); len(denials) != 1 {
		t.Fatalf("missing detail denial audits = %d, want 1", len(denials))
	}

	// Narrow project scope cannot see other projects; tenant scope does.
	if got, err := h.list(h.memberA, h.scopeProjNoAccess(), ListOptions{}, 10); err == nil && len(got.Items) != 0 {
		t.Fatalf("inaccessible scope list = %+v, want empty or denied", got)
	}
	if _, err := h.list(h.memberA, collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB, ProjectID: h.projB}, ListOptions{}, 10); err == nil {
		t.Fatal("cross-tenant list scope must be rejected")
	}
}

func TestMarkReadTransitionsRevAndIsIdempotent(t *testing.T) {
	h := newNoticeFixture(t)
	ev := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"requirement_id": testUUID(100),
	}, map[string]any{"recipient_id": h.memberA})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 10)
	if listErr != nil || len(res.Items) != 1 {
		t.Fatalf("initial list = %+v, %v", res, listErr)
	}
	noticeID := res.Items[0].ID
	// Listing (detail included) must not mark the notice read.
	if _, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: noticeID}, 10); err != nil {
		t.Fatalf("detail list error = %v", err)
	}
	again, _ := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 10)
	if again.Items[0].State != NoticeStateUnread || again.Items[0].Rev != 1 {
		t.Fatalf("list mutated read state: %+v", again.Items[0])
	}

	h.advance(5 * time.Minute)
	h.audit.Reset()
	view, err := h.svc.MarkRead(h.ctx, h.identity(h.memberA), noticeID, 1, testUUID(902))
	if err != nil {
		t.Fatalf("MarkRead() error = %v", err)
	}
	if view.State != NoticeStateRead || view.Rev != 2 || view.ReadAt == nil {
		t.Fatalf("MarkRead() view = %+v, want read rev 2 with read_at", view)
	}
	audits := findAudit(h.audit.Records(), "notice.read", "success", "")
	if len(audits) != 1 || audits[0].TargetID != noticeID || audits[0].RequestID != testUUID(902) {
		t.Fatalf("read success audits = %+v", audits)
	}
	if _, leaking := audits[0].Metadata["title"]; leaking {
		t.Error("read audit must be desensitized")
	}

	// Repeating with the current rev is an idempotent no-op.
	h.advance(time.Minute)
	replay, err := h.svc.MarkRead(h.ctx, h.identity(h.memberA), noticeID, view.Rev, testUUID(903))
	if err != nil {
		t.Fatalf("MarkRead() replay error = %v", err)
	}
	if replay.Rev != view.Rev || replay.State != NoticeStateRead || *replay.ReadAt != *view.ReadAt {
		t.Errorf("replay view = %+v, want unchanged", replay)
	}
	if got := len(findAudit(h.audit.Records(), "notice.read", "success", "")); got != 1 {
		t.Errorf("replay emitted extra audit: %d", got)
	}
	// Stale rev conflicts; another user or tenant sees not found.
	if _, err := h.svc.MarkRead(h.ctx, h.identity(h.memberA), noticeID, 1, testUUID(904)); err == nil || err.Code != collabv1.CodeRevConflict {
		t.Errorf("stale rev error = %v, want REV_CONFLICT", err)
	}
	if _, err := h.svc.MarkRead(h.ctx, h.identity(h.memberB), noticeID, view.Rev, testUUID(905)); err == nil || err.Code != collabv1.CodeNotFound {
		t.Errorf("other user MarkRead error = %v, want NOT_FOUND", err)
	}
	otherTenant := collabv1.Identity{TenantID: h.tenantB, UserID: h.outsiderB, EffectiveUserID: h.outsiderB, ActorType: "user", Source: "jwt"}
	if _, err := h.svc.MarkRead(h.ctx, otherTenant, noticeID, view.Rev, testUUID(906)); err == nil || err.Code != collabv1.CodeNotFound {
		t.Errorf("other tenant MarkRead error = %v, want NOT_FOUND", err)
	}

	// Read/unread filters reflect the transition.
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{State: NoticeStateRead}, 10); err != nil || len(got.Items) != 1 || got.Items[0].ID != noticeID {
		t.Fatalf("read filter = %+v, %v", got, err)
	}
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{State: NoticeStateUnread}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("unread filter = %+v, %v", got, err)
	}
	if _, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{State: "bogus"}, 10); err == nil || err.Code != collabv1.CodeInvalidField {
		t.Errorf("invalid state error = %v", err)
	}
}

type flakyReader struct {
	inner    trace.EventReader
	mu       sync.Mutex
	failures int
}

func (f *flakyReader) GetEvent(ctx context.Context, tenantID, eventID string) (trace.EventEnvelope, bool, error) {
	f.mu.Lock()
	if f.failures > 0 {
		f.failures--
		f.mu.Unlock()
		return trace.EventEnvelope{}, false, errors.New("transient event store failure")
	}
	f.mu.Unlock()
	return f.inner.GetEvent(ctx, tenantID, eventID)
}

func TestDeliveryBackoffDeadLetterAndManualRetry(t *testing.T) {
	h := newNoticeFixture(t)
	reader := &flakyReader{inner: h.events, failures: 100}
	svc := NewService(h.store, reader, h.authorizer, h.audit)
	svc.Now = func() time.Time { return h.now }
	ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"handover_id": testUUID(211),
	}, map[string]any{"recipient_id": h.memberA})
	if _, _, err := h.store.EnqueueOutbox(h.ctx, OutboxRecord{
		TenantID: h.tenantA, Scope: h.scopeProjA(), CreatedBy: h.memberA, UpdatedBy: h.memberA,
		CreatedAt: h.now, UpdatedAt: h.now, EventID: ev.EventID,
		Destination: NoticeDestinationPrefix + h.memberA, NextAt: h.now, Status: OutboxPending,
	}); err != nil {
		t.Fatalf("EnqueueOutbox() error = %v", err)
	}
	if processed, procErr := svc.ProcessDue(h.ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue attempt 1 = %d, %v", processed, procErr)
	}
	rows, err := h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("outbox rows = %+v, %v", rows, err)
	}
	row := rows[0]
	if row.Status != OutboxPending || row.Attempt != 1 || !row.NextAt.Equal(h.now.Add(time.Second)) {
		t.Fatalf("after first failure row = %+v, want pending attempt 1 next_at +1s", row)
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "failure", "delivery_error")); got != 1 {
		t.Fatalf("delivery_error audits = %d, want 1", got)
	}
	// Before next_at is due no row is claimed.
	h.advance(500 * time.Millisecond)
	if processed, err := svc.ProcessDue(h.ctx, 10); err != nil || processed != 0 {
		t.Fatalf("ProcessDue(early) = %d, %v; want 0", processed, err)
	}
	// Attempts 2..5 back off 2/4/8/16 seconds.
	delays := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	for i, delay := range delays {
		h.now = row.NextAt
		processed, procErr := svc.ProcessDue(h.ctx, 10)
		if procErr != nil || processed != 1 {
			t.Fatalf("ProcessDue attempt %d = %d, %v", i+2, processed, procErr)
		}
		rows, err = h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("outbox after attempt %d = %+v, %v", i+2, rows, err)
		}
		row = rows[0]
		if row.Status != OutboxPending || row.Attempt != i+2 {
			t.Fatalf("attempt %d row = %+v, want pending", i+2, row)
		}
		if wantNext := h.now.Add(delay); !row.NextAt.Equal(wantNext) {
			t.Fatalf("attempt %d next_at = %s, want %s", i+2, row.NextAt, wantNext)
		}
	}
	// Sixth attempt exhausts max attempts and dead-letters the row.
	h.now = row.NextAt
	if processed, procErr := svc.ProcessDue(h.ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue attempt 6 = %d, %v", processed, procErr)
	}
	rows, _ = h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	row = rows[0]
	if row.Status != OutboxDead || row.Attempt != 6 || row.Lease != nil {
		t.Fatalf("final row = %+v, want dead attempt 6", row)
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "failure", "max_attempts_exhausted")); got != 1 {
		t.Fatalf("max_attempts audits = %d, want 1", got)
	}
	if processed, err := svc.ProcessDue(h.ctx, 10); err != nil || processed != 0 {
		t.Fatalf("ProcessDue(dead) = %d, %v; want 0 processed", processed, err)
	}
	if res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 10); listErr != nil || len(res.Items) != 0 {
		t.Fatalf("notices after dead letter = %+v, %v; want none", res, listErr)
	}

	// Manual retry preserves row ID/event/destination, resets attempt and then
	// delivers successfully through the same outbox row.
	reader.mu.Lock()
	reader.failures = 0
	reader.mu.Unlock()
	oldRev := row.Rev
	retried, changed, err := svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, row.ID, "manual retry")
	if err != nil || !changed {
		t.Fatalf("RetryOutbox() = %+v, %v, %v", retried, changed, err)
	}
	if retried.ID != row.ID || retried.EventID != row.EventID || retried.Destination != row.Destination {
		t.Errorf("retry changed identity: %+v -> %+v", row, retried)
	}
	if retried.Status != OutboxPending || retried.Attempt != 0 || retried.Lease != nil || !retried.NextAt.Equal(h.now) || retried.Rev != oldRev+1 {
		t.Errorf("retried row = %+v", retried)
	}
	if got := len(findAudit(h.audit.Records(), "notice.outbox.retry", "success", "")); got != 1 {
		t.Errorf("retry audits = %d, want 1", got)
	}
	if processed, err := svc.ProcessDue(h.ctx, 10); err != nil || processed != 1 {
		t.Fatalf("ProcessDue(after retry) = %d, %v", processed, err)
	}
	rows, _ = h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	if rows[0].Status != OutboxSent || rows[0].Attempt != 1 || rows[0].ID != row.ID {
		t.Fatalf("row after manual retry = %+v, want sent same ID", rows[0])
	}
	if res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 10); listErr != nil || len(res.Items) != 1 {
		t.Fatalf("notices after manual retry = %+v, %v; want 1", res, listErr)
	}
	if _, changed, err := svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, row.ID, "manual retry"); err != nil || changed {
		t.Fatalf("RetryOutbox(sent) changed = %v, err = %v; want unchanged", changed, err)
	}
}

func TestDeliveryPermissionFailuresAreNotAutoRetried(t *testing.T) {
	h := newNoticeFixture(t)
	// Recipient is a tenant/workspace member but not a member of project A.
	ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"handover_id": testUUID(221),
	}, map[string]any{"recipient_id": h.noAccessA})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	rows, err := h.store.ListOutboxForEvent(h.ctx, h.tenantA, ev.EventID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("outbox rows = %+v, %v", rows, err)
	}
	if rows[0].Status != OutboxFailed || rows[0].Attempt != 1 || rows[0].Lease != nil {
		t.Fatalf("permission denied row = %+v, want failed once", rows[0])
	}
	denials := findAudit(h.audit.Records(), "notice.deliver", "failure", "permission_denied")
	if len(denials) != 1 {
		t.Fatalf("permission denied audits = %d, want 1", len(denials))
	}
	if denials[0].Metadata["notice_type"] != string(TypeHandoverPending) || denials[0].TargetType != "notice_outbox" {
		t.Errorf("permission denial audit = %+v", denials[0])
	}
	for key := range denials[0].Metadata {
		if strings.Contains(key, "payload") || strings.Contains(key, "destination") {
			t.Errorf("audit metadata leaked key %q", key)
		}
	}
	h.advance(time.Hour)
	if processed, err := h.svc.ProcessDue(h.ctx, 10); err != nil || processed != 0 {
		t.Fatalf("ProcessDue after permission failure = %d, %v; want 0", processed, err)
	}
	if res, listErr := h.list(h.noAccessA, h.scopeProjA(), ListOptions{}, 10); listErr == nil && len(res.Items) != 0 {
		t.Fatalf("noAccessA scope list = %+v, want denied or empty", res)
	}

	// Target-permission denial (notice.read granted but handover.read denied).
	h2 := newNoticeFixture(t)
	h2.policies.Add(collabv1.Policy{
		TenantID:    h2.tenantA,
		Scope:       h2.scopeProjA(),
		Action:      collabv1.PermHandoverRead,
		SubjectKind: collabv1.SubjectUser,
		SubjectID:   h2.memberA,
		Effect:      collabv1.EffectDeny,
	})
	ev2 := h2.appendEvent("handover.created", h2.scopeProjA(), trace.UserActor(h2.memberA), map[string]any{
		"handover_id": testUUID(222),
	}, map[string]any{"recipient_id": h2.memberA})
	if err := h2.svc.HandleEvent(h2.ctx, ev2); err != nil {
		t.Fatalf("HandleEvent(target deny) error = %v", err)
	}
	rows2, _ := h2.store.ListOutboxForEvent(h2.ctx, h2.tenantA, ev2.EventID)
	if len(rows2) != 1 || rows2[0].Status != OutboxFailed {
		t.Fatalf("target permission denied rows = %+v", rows2)
	}
	if got := len(findAudit(h2.audit.Records(), "notice.deliver", "failure", "permission_denied")); got != 1 {
		t.Fatalf("target permission denial audits = %d, want 1", got)
	}
	if res, listErr := h2.list(h2.memberA, h2.scopeTenantA(), ListOptions{}, 10); listErr != nil || len(res.Items) != 0 {
		t.Fatalf("target denied list = %+v, %v; want empty", res, listErr)
	}
	if _, markErr := h2.svc.MarkRead(h2.ctx, h2.identity(h2.memberA), testUUID(999), 1, testUUID(902)); markErr == nil {
		t.Error("missing notice MarkRead must fail")
	}
}

func TestMemoryStoreClaimLeaseExpiryAndEnqueueDedupe(t *testing.T) {
	h := newNoticeFixture(t)
	scope := h.scopeProjA()
	row := OutboxRecord{
		TenantID: h.tenantA, Scope: scope, CreatedBy: h.memberA, UpdatedBy: h.memberA,
		CreatedAt: h.now, UpdatedAt: h.now, EventID: testUUID(450),
		Destination: NoticeDestinationPrefix + h.memberA, NextAt: h.now, Status: OutboxPending,
	}
	first, created, err := h.store.EnqueueOutbox(h.ctx, row)
	if err != nil || !created {
		t.Fatalf("EnqueueOutbox() = %+v, %v, %v", first, created, err)
	}
	second, created, err := h.store.EnqueueOutbox(h.ctx, row)
	if err != nil || created || second.ID != first.ID {
		t.Fatalf("duplicate EnqueueOutbox() = %+v, %v, %v", second, created, err)
	}
	claimed, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{TenantID: h.tenantA, Limit: 10}, h.now, h.now.Add(time.Minute))
	if err != nil || len(claimed) != 1 || claimed[0].Attempt != 1 || claimed[0].Status != OutboxLeased {
		t.Fatalf("ClaimOutbox() = %+v, %v", claimed, err)
	}
	// Active lease prevents a second claim.
	if again, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{Limit: 10}, h.now.Add(30*time.Second), h.now.Add(2*time.Minute)); err != nil || len(again) != 0 {
		t.Fatalf("ClaimOutbox(active lease) = %+v, %v; want 0", again, err)
	}
	// Expired lease is reclaimable and increments attempt.
	reclaimed, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{Limit: 10}, h.now.Add(2*time.Minute), h.now.Add(3*time.Minute))
	if err != nil || len(reclaimed) != 1 || reclaimed[0].Attempt != 2 {
		t.Fatalf("ClaimOutbox(expired lease) = %+v, %v", reclaimed, err)
	}
	// Stale attempt or claim rev cannot complete the row.
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, first.ID, 1, claimed[0].Rev, OutboxSent, h.now, nil, h.now, h.memberA); err == nil {
		t.Error("CompleteOutbox with stale attempt must fail")
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, first.ID, 2, claimed[0].Rev, OutboxSent, h.now, nil, h.now, h.memberA); err == nil {
		t.Error("CompleteOutbox with stale claim rev must fail")
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, first.ID, 2, reclaimed[0].Rev, OutboxSent, h.now.Add(2*time.Minute), nil, h.now.Add(2*time.Minute), h.memberA); err != nil {
		t.Fatalf("CompleteOutbox() error = %v", err)
	}
}

func TestHandleEventRecipientIsolationAndDiagnostics(t *testing.T) {
	h := newNoticeFixture(t)

	// Actor A, designated recipient B and unrelated creator C: only B receives.
	ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"handover_id":   testUUID(251),
		"created_by":    h.adminA,
		"recipient_ids": []any{h.memberB},
	}, map[string]any{})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	for _, user := range []string{h.memberB} {
		res, listErr := h.list(user, h.scopeTenantA(), ListOptions{}, 10)
		if listErr != nil || len(res.Items) != 1 || res.Items[0].UserID != user {
			t.Fatalf("designated recipient %s notices = %+v, %v", user, res, listErr)
		}
	}
	for _, user := range []string{h.memberA, h.adminA} {
		res, listErr := h.list(user, h.scopeTenantA(), ListOptions{}, 10)
		if listErr != nil || len(res.Items) != 0 {
			t.Fatalf("actor/creator %s must not receive notice: %+v, %v", user, res, listErr)
		}
	}

	// System failure with a designated recipient reaches only that person.
	traceSvc := &trace.Service{Events: h.events, Subscriber: h.svc}
	traceSvc.Now = func() time.Time { return h.now }
	failEv, err := traceSvc.ReportFailure(h.ctx, trace.FailureReport{
		Kind:       trace.FailureSyncFailed,
		Source:     trace.SourceExecution,
		Scope:      h.scopeProjA(),
		Actor:      trace.SystemActor(),
		EntityType: "requirement",
		EntityID:   testUUID(100),
		Reason:     "sync failed",
		OccurredAt: h.now,
		Refs:       map[string]any{"recipient_ids": []any{h.memberB}, "sync_id": testUUID(205)},
	})
	if err != nil {
		t.Fatalf("ReportFailure() error = %v", err)
	}
	resB, listErr := h.list(h.memberB, h.scopeTenantA(), ListOptions{Types: []string{string(TypeSyncFailed)}}, 10)
	if listErr != nil || len(resB.Items) != 1 || resB.Items[0].EventID != failEv.EventID {
		t.Fatalf("designated system failure notice = %+v, %v", resB, listErr)
	}

	// Agent-only explicit recipients skip delivery and record a diagnostic audit.
	h.audit.Reset()
	agentOnly := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"recipient_ids": []any{map[string]any{"kind": "agent", "id": testUUID(401)}},
	}, map[string]any{})
	if err := h.svc.HandleEvent(h.ctx, agentOnly); err != nil {
		t.Fatalf("HandleEvent(agent only) error = %v", err)
	}
	if err := h.svc.HandleEvent(h.ctx, agentOnly); err != nil {
		t.Fatalf("HandleEvent(agent only replay) error = %v", err)
	}
	rows, _ := h.store.ListOutboxForEvent(h.ctx, h.tenantA, agentOnly.EventID)
	if len(rows) != 0 {
		t.Fatalf("agent-only outbox rows = %+v, want none", rows)
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "failure", RecipientReasonAgentOnly)); got != 1 {
		t.Fatalf("agent_only_recipients audits = %d, want 1 after replay", got)
	}

	// Missing explicit recipients on pending/returned skip delivery without
	// falling back to the initiator.
	h.audit.Reset()
	pending := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"requirement_id": testUUID(100),
	}, map[string]any{})
	if err := h.svc.HandleEvent(h.ctx, pending); err != nil {
		t.Fatalf("HandleEvent(pending missing) error = %v", err)
	}
	if got := len(findAudit(h.audit.Records(), "notice.deliver", "failure", RecipientReasonMissing)); got != 1 {
		t.Fatalf("missing_recipient audits = %d, want 1", got)
	}

	// Informational status_changed without explicit recipients falls back to
	// the human actor.
	status := h.appendEvent("demand.baseline.confirmed", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"requirement_id": testUUID(100),
	}, map[string]any{})
	if err := h.svc.HandleEvent(h.ctx, status); err != nil {
		t.Fatalf("HandleEvent(status_changed) error = %v", err)
	}
	rows, _ = h.store.ListOutboxForEvent(h.ctx, h.tenantA, status.EventID)
	if len(rows) != 1 || rows[0].Destination != NoticeDestinationPrefix+h.memberA {
		t.Fatalf("status_changed fallback rows = %+v, want actor fallback", rows)
	}
}

func TestListDetailFilterMismatchDoesNotAuditDenial(t *testing.T) {
	h := newNoticeFixture(t)
	ev := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"requirement_id": testUUID(100),
	}, map[string]any{"recipient_id": h.memberA})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		t.Fatalf("HandleEvent() error = %v", err)
	}
	res, listErr := h.list(h.memberA, h.scopeTenantA(), ListOptions{}, 10)
	if listErr != nil || len(res.Items) != 1 {
		t.Fatalf("initial list = %+v, %v", res, listErr)
	}
	id := res.Items[0].ID

	h.audit.Reset()
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: id, State: NoticeStateRead}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("state mismatch detail = %+v, %v; want empty", got, err)
	}
	if got, err := h.list(h.memberA, h.scopeTenantA(), ListOptions{ID: id, Types: []string{string(TypeStatusChanged)}}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("type mismatch detail = %+v, %v; want empty", got, err)
	}
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", ""); len(denials) != 0 {
		t.Fatalf("filter mismatch emitted denial audits: %+v", denials)
	}

	// Another user's id is still audited as not found/denied, without leaking id.
	h.audit.Reset()
	if got, err := h.list(h.memberB, h.scopeTenantA(), ListOptions{ID: id}, 10); err != nil || len(got.Items) != 0 {
		t.Fatalf("other user detail = %+v, %v; want empty", got, err)
	}
	denials := findAudit(h.audit.Records(), "notice.read", "denied", "not_found_or_denied")
	if len(denials) != 1 || denials[0].TargetID != "" {
		t.Fatalf("other user denial audits = %+v, want one desensitized denial", denials)
	}
}

func TestRetryOutboxIsolationAuthorizationAndFencing(t *testing.T) {
	h := newNoticeFixture(t)
	scope := h.scopeProjA()
	ev := h.appendEvent("handover.created", scope, trace.UserActor(h.memberA), map[string]any{
		"handover_id": testUUID(260),
	}, map[string]any{"recipient_id": h.memberA})

	makeRow := func(destination, status string) OutboxRecord {
		t.Helper()
		rec, _, err := h.store.EnqueueOutbox(h.ctx, OutboxRecord{
			TenantID: h.tenantA, Scope: scope, CreatedBy: h.memberA, UpdatedBy: h.memberA,
			CreatedAt: h.now, UpdatedAt: h.now, EventID: ev.EventID,
			Destination: destination, NextAt: h.now, Status: status,
		})
		if err != nil {
			t.Fatalf("EnqueueOutbox(%s) error = %v", destination, err)
		}
		return rec
	}

	// Non-notice destination is untouched even when failed.
	other := makeRow("webhook:consumer", OutboxFailed)
	if rec, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, other.ID, "retry"); err != nil || changed {
		t.Fatalf("non-notice retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}
	if rec, _, _ := h.store.GetOutbox(h.ctx, h.tenantA, other.ID); rec.Status != OutboxFailed || rec.Attempt != 0 {
		t.Fatalf("non-notice row mutated: %+v", rec)
	}

	// Leased row is untouched.
	leased := makeRow(NoticeDestinationPrefix+h.memberB, OutboxPending)
	claimed, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{TenantID: h.tenantA, EventID: ev.EventID, Limit: 10}, h.now, h.now.Add(time.Minute))
	if err != nil || len(claimed) != 1 { // only the notice row is claimable; webhook row is ignored
		t.Fatalf("ClaimOutbox() = %+v, %v", claimed, err)
	}
	if rec, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, leased.ID, "retry"); err != nil || changed {
		t.Fatalf("leased retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}
	leasedRow, _, _ := h.store.GetOutbox(h.ctx, h.tenantA, leased.ID)
	if leasedRow.Status != OutboxLeased || leasedRow.Attempt != 1 || leasedRow.Lease == nil || leasedRow.Rev != claimed[0].Rev {
		t.Fatalf("leased row mutated: %+v", leasedRow)
	}

	// Failed notice row requires scope-admin authorization.
	failed := makeRow(NoticeDestinationPrefix+h.adminA, OutboxFailed)
	if _, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.memberB), h.tenantA, failed.ID, "retry"); err == nil || changed {
		t.Fatalf("member retry = changed %v err %v; want denied", changed, err)
	}
	if rec, _, _ := h.store.GetOutbox(h.ctx, h.tenantA, failed.ID); rec.Status != OutboxFailed || rec.Attempt != 0 {
		t.Fatalf("denied retry mutated row: %+v", rec)
	}
	h.audit.Reset()
	retried, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, failed.ID, "manual retry")
	if err != nil || !changed {
		t.Fatalf("admin retry = %+v, %v, %v", retried, changed, err)
	}
	if retried.ID != failed.ID || retried.EventID != failed.EventID || retried.Destination != failed.Destination ||
		retried.Status != OutboxPending || retried.Attempt != 0 || retried.Lease != nil {
		t.Fatalf("retried row identity/status = %+v", retried)
	}
	if got := len(findAudit(h.audit.Records(), "notice.outbox.retry", "success", "")); got != 1 {
		t.Fatalf("retry success audits = %d, want 1", got)
	}
	// Pending row is no longer eligible.
	if _, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, failed.ID, "retry again"); err != nil || changed {
		t.Fatalf("pending retry changed=%v err=%v; want unchanged", changed, err)
	}

	// Cross-tenant caller cannot retry tenant A's row, including when passing
	// tenant A's id with an ineligible pending row.
	deadOther := makeRow(NoticeDestinationPrefix+h.noAccessA, OutboxDead)
	pendingOther := makeRow(NoticeDestinationPrefix+h.outsiderB, OutboxPending)
	otherTenant := collabv1.Identity{TenantID: h.tenantB, UserID: h.outsiderB, EffectiveUserID: h.outsiderB, ActorType: "user", Source: "jwt"}
	if rec, changed, err := h.svc.RetryOutbox(h.ctx, otherTenant, h.tenantA, deadOther.ID, "retry"); err == nil || changed {
		t.Fatalf("cross-tenant retry = %+v, %v, %v; want rejected", rec, changed, err)
	}
	if rec, changed, err := h.svc.RetryOutbox(h.ctx, otherTenant, h.tenantA, pendingOther.ID, "retry pending"); err == nil || changed || rec.ID != "" {
		t.Fatalf("cross-tenant pending retry = %+v, %v, %v; want rejected without row data", rec, changed, err)
	}
	if rec, _, _ := h.store.GetOutbox(h.ctx, h.tenantA, deadOther.ID); rec.Status != OutboxDead || rec.Attempt != 0 {
		t.Fatalf("cross-tenant retry mutated row: %+v", rec)
	}

	// Old lease holder cannot complete after manual reset and re-claim because
	// claim rev is non-reusable even when attempt numbers repeat.
	evFence := h.appendEvent("handover.created", scope, trace.UserActor(h.memberA), map[string]any{
		"handover_id": testUUID(261),
	}, map[string]any{"recipient_id": h.memberB})
	rowFence, _, err := h.store.EnqueueOutbox(h.ctx, OutboxRecord{
		TenantID: h.tenantA, Scope: scope, CreatedBy: h.memberA, UpdatedBy: h.memberA,
		CreatedAt: h.now, UpdatedAt: h.now, EventID: evFence.EventID,
		Destination: NoticeDestinationPrefix + h.memberB, NextAt: h.now, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(fence) error = %v", err)
	}
	claimA, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{TenantID: h.tenantA, EventID: evFence.EventID, Limit: 1}, h.now, h.now.Add(time.Minute))
	if err != nil || len(claimA) != 1 || claimA[0].Attempt != 1 {
		t.Fatalf("claim A = %+v, %v", claimA, err)
	}
	claimB, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{TenantID: h.tenantA, EventID: evFence.EventID, Limit: 1}, h.now.Add(2*time.Minute), h.now.Add(3*time.Minute))
	if err != nil || len(claimB) != 1 || claimB[0].Attempt != 2 {
		t.Fatalf("claim B = %+v, %v", claimB, err)
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, rowFence.ID, 2, claimB[0].Rev, OutboxDead, h.now.Add(2*time.Minute), nil, h.now.Add(2*time.Minute), h.memberA); err != nil {
		t.Fatalf("complete B dead error = %v", err)
	}
	if _, changed, err := h.svc.RetryOutbox(h.ctx, h.identity(h.adminA), h.tenantA, rowFence.ID, "reset"); err != nil || !changed {
		t.Fatalf("reset fence retry = %v, %v", changed, err)
	}
	claimC, err := h.store.ClaimOutbox(h.ctx, OutboxClaimFilter{TenantID: h.tenantA, EventID: evFence.EventID, Limit: 1}, h.now.Add(2*time.Minute), h.now.Add(3*time.Minute))
	if err != nil || len(claimC) != 1 || claimC[0].Attempt != 1 || claimC[0].Rev <= claimA[0].Rev {
		t.Fatalf("claim C = %+v, %v", claimC, err)
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, rowFence.ID, claimA[0].Attempt, claimA[0].Rev, OutboxSent, h.now.Add(2*time.Minute), nil, h.now.Add(2*time.Minute), h.memberA); err == nil {
		t.Fatal("stale lease holder A must not complete after reset and re-claim")
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, rowFence.ID, claimB[0].Attempt, claimB[0].Rev, OutboxSent, h.now.Add(2*time.Minute), nil, h.now.Add(2*time.Minute), h.memberA); err == nil {
		t.Fatal("stale lease holder B must not complete after reset and re-claim")
	}
	if err := h.store.CompleteOutbox(h.ctx, h.tenantA, rowFence.ID, claimC[0].Attempt, claimC[0].Rev, OutboxSent, h.now.Add(2*time.Minute), nil, h.now.Add(2*time.Minute), h.memberA); err != nil {
		t.Fatalf("current lease holder C complete error = %v", err)
	}
}

func TestRunDrainsBacklogAndStopsOnCancel(t *testing.T) {
	h := newNoticeFixture(t)
	scope := h.scopeProjA()
	for i := 0; i < 105; i++ {
		ev := h.appendEvent("handover.created", scope, trace.UserActor(h.memberA), map[string]any{
			"handover_id": testFormattedUUID(500+i, i),
		}, map[string]any{"recipient_id": h.memberA})
		if _, _, err := h.store.EnqueueOutbox(h.ctx, OutboxRecord{
			TenantID: h.tenantA, Scope: scope, CreatedBy: h.memberA, UpdatedBy: h.memberA,
			CreatedAt: h.now, UpdatedAt: h.now, EventID: ev.EventID,
			Destination: NoticeDestinationPrefix + h.memberA, NextAt: h.now, Status: OutboxPending,
		}); err != nil {
			t.Fatalf("EnqueueOutbox(%d) error = %v", i, err)
		}
	}
	h.svc.PollInterval = time.Millisecond
	h.svc.BatchSize = 17
	ctx, cancel := context.WithCancel(h.ctx)
	done := make(chan struct{})
	go func() {
		h.svc.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		records, _, err := h.store.ListNotices(h.ctx, NoticeFilter{TenantID: h.tenantA, UserID: h.memberA}, time.Time{}, "", 200)
		if err == nil && len(records) == 105 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("worker did not drain 105 rows, got %d", len(records))
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancellation")
	}
}

func testFormattedUUID(base, _ int) string {
	return testUUID(base)
}

type txNoticeStore struct {
	*MemoryStore
	querier trace.DBQuerier
}

func (s *txNoticeStore) WithQuerier(db trace.DBQuerier) Store {
	return &txNoticeStore{MemoryStore: s.MemoryStore, querier: db}
}

type stubNoticeTx struct{ pgx.Tx }

type txAuditRecorder struct {
	regular   []collabv1.AuditRecord
	txRecords []collabv1.AuditRecord
	gotTx     audit.Execer
	gotCtx    context.Context
	err       error
}

func (s *txAuditRecorder) Record(_ context.Context, rec collabv1.AuditRecord) {
	s.regular = append(s.regular, rec)
}

func (s *txAuditRecorder) RecordTx(ctx context.Context, tx audit.Execer, rec collabv1.AuditRecord) error {
	s.gotTx = tx
	s.gotCtx = ctx
	s.txRecords = append(s.txRecords, rec)
	return s.err
}

func TestHandleEventTxBindsMissingRecipientDiagnosticToCallerTransaction(t *testing.T) {
	t.Run("uses caller transaction and request context without mutating service", func(t *testing.T) {
		h := newNoticeFixture(t)
		sink := &txAuditRecorder{}
		h.svc.Audit = sink
		h.svc.Store = &txNoticeStore{MemoryStore: h.store}
		ev := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
			"requirement_id": testUUID(100),
		}, map[string]any{})
		tx := &stubNoticeTx{}
		type ctxKey struct{}
		ctx := context.WithValue(h.ctx, ctxKey{}, "request-context")
		if err := h.svc.HandleEventTx(ctx, tx, ev); err != nil {
			t.Fatalf("HandleEventTx() error = %v", err)
		}
		if len(sink.regular) != 0 || len(sink.txRecords) != 1 {
			t.Fatalf("audit sink records regular=%d tx=%d, want tx only", len(sink.regular), len(sink.txRecords))
		}
		if sink.gotTx != tx {
			t.Fatalf("RecordTx tx = %#v, want caller transaction", sink.gotTx)
		}
		if sink.gotCtx == nil || sink.gotCtx.Value(ctxKey{}) != "request-context" {
			t.Fatalf("RecordTx ctx value = %v, want request context", sink.gotCtx)
		}
		rec := sink.txRecords[0]
		if rec.Action != "notice.deliver" || rec.Result != "failure" || rec.ReasonCode != RecipientReasonMissing ||
			rec.TargetType != "event" || rec.TargetID != ev.EventID || rec.ActorID != h.memberA || rec.TenantID != h.tenantA {
			t.Fatalf("RecordTx record = %+v, want missing-recipient event diagnostic", rec)
		}
		if h.svc.Audit != collabv1.AuditSink(sink) {
			t.Fatal("HandleEventTx mutated shared service audit sink")
		}
	})

	t.Run("audit write error is returned", func(t *testing.T) {
		h := newNoticeFixture(t)
		sink := &txAuditRecorder{err: errors.New("audit write failed")}
		h.svc.Audit = sink
		h.svc.Store = &txNoticeStore{MemoryStore: h.store}
		ev := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
			"requirement_id": testUUID(100),
		}, map[string]any{})
		err := h.svc.HandleEventTx(h.ctx, &stubNoticeTx{}, ev)
		if err == nil || !strings.Contains(err.Error(), "audit write failed") {
			t.Fatalf("HandleEventTx() error = %v, want audit write error", err)
		}
		if len(sink.regular) != 0 || len(sink.txRecords) != 1 {
			t.Fatalf("audit sink records regular=%d tx=%d, want tx attempt only", len(sink.regular), len(sink.txRecords))
		}
	})

	t.Run("non-transactional audit sink is rejected", func(t *testing.T) {
		h := newNoticeFixture(t)
		h.svc.Store = &txNoticeStore{MemoryStore: h.store}
		ev := h.appendEvent("review.requested", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
			"requirement_id": testUUID(100),
		}, map[string]any{})
		err := h.svc.HandleEventTx(h.ctx, &stubNoticeTx{}, ev)
		if err == nil || !strings.Contains(err.Error(), "does not support transaction-bound writes") {
			t.Fatalf("HandleEventTx() error = %v, want unsupported audit sink error", err)
		}
		if got := len(findAudit(h.audit.Records(), "notice.deliver", "failure", RecipientReasonMissing)); got != 0 {
			t.Fatalf("non-transactional missing-recipient audits = %d, want 0", got)
		}
	})
}
