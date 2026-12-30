package notice

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

func pgRequirementEvent(f *noticeFixture, typ, action, fromState, toState string, noteID, handoverID string) collabv1.RequirementEvent {
	rec := collabv1.RequirementRecord{
		ID:              testUUID(100),
		Type:            "requirement",
		Scope:           f.scopeProjA(),
		TemplateID:      testUUID(300),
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
		CreatedAt:       f.now,
		UpdatedAt:       f.now.Add(time.Minute),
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
		Actor: collabv1.EventActor{
			Type: "user",
			ID:   uuid.MustParse(f.memberA),
		},
		OccurredAt: f.now.Add(time.Minute),
		TraceID:    testUUID(910),
	}
}

func TestPGRequirementLifecycleEventsAtomicWithNoticeFanOut(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	adapter := trace.NewRequirementEventAdapter(p.traceSvc)
	stream := "requirement:" + testUUID(100)

	appendInTx := func(ev collabv1.RequirementEvent) (collabv1.RequirementEventReceipt, error) {
		t.Helper()
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		receipt, err := adapter.AppendRequirementEventTx(ctx, tx, ev)
		if err != nil {
			return collabv1.RequirementEventReceipt{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit tx: %v", err)
		}
		return receipt, nil
	}

	// 1. demand.requirement.updated (created) is stored on the requirement
	// stream and produces no notice fan-out.
	created := pgRequirementEvent(f, collabv1.RequirementEventUpdated, collabv1.RequirementActionCreated, "", "draft", "", "")
	receipt, err := appendInTx(created)
	if err != nil {
		t.Fatalf("append created event: %v", err)
	}
	if receipt.EventID == "" {
		t.Fatalf("created receipt missing event_id")
	}
	var typ, source, streamID, actorJSON, refsJSON, payloadJSON, traceID string
	var seq int64
	if err := p.pool.QueryRow(ctx, `
		SELECT type, source, stream, seq, actor::text, refs::text, payload::text, trace_id
		  FROM collab.event WHERE id = $1::uuid
	`, receipt.EventID).Scan(&typ, &source, &streamID, &seq, &actorJSON, &refsJSON, &payloadJSON, &traceID); err != nil {
		t.Fatalf("load created event: %v", err)
	}
	if typ != collabv1.RequirementEventUpdated || source != trace.SourceDemand || streamID != stream || seq != 1 {
		t.Errorf("created event row = type %q source %q stream %q seq %d", typ, source, streamID, seq)
	}
	if traceID != testUUID(910) {
		t.Errorf("created event trace_id = %q, want %q", traceID, testUUID(910))
	}
	var refs, payload map[string]any
	if err := json.Unmarshal([]byte(refsJSON), &refs); err != nil {
		t.Fatalf("decode refs: %v", err)
	}
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if refs["requirement_id"] != testUUID(100) || refs["entity_id"] != testUUID(100) {
		t.Errorf("created refs = %#v", refs)
	}
	if payload["action"] != collabv1.RequirementActionCreated || payload["state"] != "draft" {
		t.Errorf("created payload = %#v", payload)
	}
	if _, hasOwner := payload["owner"]; hasOwner {
		t.Errorf("created payload exposes top-level owner: %#v", payload)
	}
	var actor map[string]any
	if err := json.Unmarshal([]byte(actorJSON), &actor); err != nil {
		t.Fatalf("decode actor: %v", err)
	}
	if actor["type"] != "user" || actor["id"] != f.memberA {
		t.Errorf("created actor = %#v", actor)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid`, receipt.EventID); n != 0 {
		t.Errorf("created event outbox rows = %d, want 0", n)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE event_id = $1::uuid AND consumer = 'notice'`, receipt.EventID); n != 1 {
		t.Errorf("created event notice consumer marker = %d, want 1", n)
	}

	// 2. A pending transition with no explicit recipient is skipped with a
	// desensitized notice.deliver failure audit and no notice outbox row.
	reviewing := pgRequirementEvent(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "draft", "reviewing", "", "")
	reviewingReceipt, err := appendInTx(reviewing)
	if err != nil {
		t.Fatalf("append reviewing transition: %v", err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT seq FROM collab.event WHERE id = $1::uuid`, reviewingReceipt.EventID).Scan(&seq); err != nil {
		t.Fatalf("load reviewing seq: %v", err)
	}
	if seq != 2 {
		t.Errorf("reviewing event seq = %d, want 2", seq)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid`, reviewingReceipt.EventID); n != 0 {
		t.Errorf("pending transition outbox rows = %d, want 0", n)
	}
	if n := p.auditCount(t, `
		SELECT count(*) FROM audit_event
		 WHERE action = 'notice.deliver' AND result = 'failure'
		   AND reason_code = 'missing_recipient' AND target_id = $1::uuid
	`, reviewingReceipt.EventID); n != 1 {
		t.Errorf("pending transition missing_recipient audits = %d, want 1", n)
	}

	// 3. A status_changed transition with a human actor and no explicit
	// recipient falls back to the actor and enqueues exactly one notice outbox
	// row destination.
	inProgress := pgRequirementEvent(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "reviewing", "in_progress", "", "")
	inProgressReceipt, err := appendInTx(inProgress)
	if err != nil {
		t.Fatalf("append in_progress transition: %v", err)
	}
	var destination, status string
	if err := p.pool.QueryRow(ctx, `
		SELECT destination, status FROM collab.outbox WHERE event_id = $1::uuid
	`, inProgressReceipt.EventID).Scan(&destination, &status); err != nil {
		t.Fatalf("load notice outbox row: %v", err)
	}
	if destination != "notice:"+f.memberA || status != OutboxPending {
		t.Errorf("notice outbox row = destination %q status %q", destination, status)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 3`, stream); n != 1 {
		t.Errorf("in_progress event seq 3 count = %d", n)
	}

	// 4. A rolled-back event append leaves no event, consumer marker, outbox
	// row, or sequence gap.
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	rolledBack := pgRequirementEvent(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "in_progress", "closed", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "")
	rolledBack.Reopen = false
	rollbackReceipt, err := adapter.AppendRequirementEventTx(ctx, tx, rolledBack)
	if err != nil {
		t.Fatalf("append in rolling-back tx: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE id = $1::uuid`, rollbackReceipt.EventID); n != 0 {
		t.Errorf("rolled back event persisted: count = %d", n)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid`, rollbackReceipt.EventID); n != 0 {
		t.Errorf("rolled back outbox persisted: count = %d", n)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE event_id = $1::uuid`, rollbackReceipt.EventID); n != 0 {
		t.Errorf("rolled back consumer marker persisted: count = %d", n)
	}
	// Reuse a note_id and handover_id on a committed event to verify refs are
	// persisted as identifiers.
	noteID := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	handoverID := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	closed := pgRequirementEvent(f, collabv1.RequirementEventTransitioned, collabv1.RequirementActionTransitioned, "in_progress", "closed", noteID, handoverID)
	closedReceipt, err := appendInTx(closed)
	if err != nil {
		t.Fatalf("append closed transition: %v", err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT seq FROM collab.event WHERE id = $1::uuid`, closedReceipt.EventID).Scan(&seq); err != nil {
		t.Fatalf("load closed seq: %v", err)
	}
	if seq != 4 {
		t.Errorf("closed event seq = %d, want 4 without gap after rollback", seq)
	}
	if err := p.pool.QueryRow(ctx, `SELECT refs::text FROM collab.event WHERE id = $1::uuid`, closedReceipt.EventID).Scan(&refsJSON); err != nil {
		t.Fatalf("load closed refs: %v", err)
	}
	refs = nil
	if err := json.Unmarshal([]byte(refsJSON), &refs); err != nil {
		t.Fatalf("decode closed refs: %v", err)
	}
	if refs["note_id"] != noteID || refs["handover_id"] != handoverID || refs["requirement_id"] != testUUID(100) {
		t.Errorf("closed refs = %#v", refs)
	}

	// 5. The events remain filtered by tenant and object scope on reads.
	events, _, listErr := p.traceSvc.ListAuthorizedEvents(ctx, f.identity(f.memberA), f.scopeTenantA(), trace.EventFilter{EntityType: "requirement", EntityID: testUUID(100)}, "", "", 10)
	if listErr != nil {
		t.Fatalf("list authorized events for member: %+v", listErr)
	}
	if len(events) != 4 {
		t.Errorf("member visible requirement events = %d, want 4", len(events))
	}
	for _, ev := range events {
		if ev.TenantID != f.tenantA || ev.StreamID != stream {
			t.Errorf("member received unexpected event %+v", ev)
		}
	}
	outsider := collabv1.Identity{TenantID: f.tenantB, UserID: f.outsiderB, EffectiveUserID: f.outsiderB, ActorType: "user", Source: "jwt"}
	scopeB := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: f.tenantB, WorkspaceID: f.wsB, ProjectID: f.projB}
	otherEvents, _, listErr := p.traceSvc.ListAuthorizedEvents(ctx, outsider, scopeB, trace.EventFilter{EntityType: "requirement", EntityID: testUUID(100)}, "", "", 10)
	if listErr == nil && len(otherEvents) != 0 {
		t.Errorf("other tenant caller saw requirement events: %+v", otherEvents)
	}
}

func TestPGRequirementUpdatedEventDoesNotNotify(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	adapter := trace.NewRequirementEventAdapter(p.traceSvc)
	updated := pgRequirementEvent(f, collabv1.RequirementEventUpdated, collabv1.RequirementActionUpdated, "draft", "draft", "", "")
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	receipt, err := adapter.AppendRequirementEventTx(ctx, tx, updated)
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("append updated event: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid`, receipt.EventID); n != 0 {
		t.Errorf("updated event outbox rows = %d, want 0", n)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE action = 'notice.deliver' AND target_id = $1::uuid`, receipt.EventID); n != 0 {
		t.Errorf("updated event notice audits = %d, want 0", n)
	}
	if n := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE event_id = $1::uuid AND consumer = 'notice'`, receipt.EventID); n != 1 {
		t.Errorf("updated event notice consumer marker = %d, want 1", n)
	}
}
