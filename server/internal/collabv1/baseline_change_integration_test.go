package collabv1

import (
	"testing"
	"time"
)

func TestBaselineChangePostgresIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	reqStore := NewPGRequirementStore(pool)
	baseStore := NewPGBaselineStore(pool)
	changeStore := NewPGChangeStore(pool)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	actor := pgActor(100)
	scope := pgTemplateScope(ScopeKindProject, 1, 10, 20)
	req, err := reqStore.Create(ctx, RequirementRecord{
		Scope: scope, Type: "requirement", TemplateID: pgActor(200), TemplateVersion: 1, TemplateRev: 2,
		Title: "PG baseline requirement", Owner: actor, Priority: "high", State: "draft",
		Values: map[string]any{"goal": "Ship baseline store", "category": "feature"},
	}, actor, now)
	if err != nil {
		t.Fatalf("create requirement: %+v", err)
	}

	// Gate with no confirmed baseline.
	if _, gateErr := baseStore.CurrentConfirmed(ctx, req.ID); gateErr == nil || gateErr.Code != CodeBaselineRequired {
		t.Fatalf("gate error = %+v, want BASELINE_REQUIRED", gateErr)
	}

	draft, err := baseStore.Create(ctx, BaselineRecord{
		Scope: scope, RequirementID: req.ID, Title: "PG baseline", Target: "baseline_confirmed",
		Snapshot: map[string]any{"scope_boundary": "Store only", "acceptance_criteria": []any{"Persisted"}},
	}, actor, now)
	if err != nil {
		t.Fatalf("create baseline: %+v", err)
	}
	if _, err := baseStore.CurrentConfirmed(ctx, req.ID); err == nil || err.Code != CodeBaselineRequired {
		t.Fatalf("draft baseline passed gate: %+v", err)
	}
	confirmed, err := baseStore.Confirm(ctx, BaseConfirmInput{
		BaselineID: draft.ID, ExpectedRev: draft.Rev, Proof: Proof{Type: "file", Ref: "pg-proof"},
		ActorID: actor, ActorType: "user", TraceID: "pg-trace", Now: now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("confirm baseline: %+v", err)
	}
	if confirmed.Baseline.No != 1 || confirmed.EventID == "" || confirmed.Seq != 1 {
		t.Fatalf("confirm result = %+v", confirmed)
	}
	reqRow, err := reqStore.GetByID(ctx, req.ID)
	if err != nil || reqRow.CurrentBaseline != draft.ID {
		t.Fatalf("requirement pointer = %+v err=%+v", reqRow, err)
	}
	var eventCount, outboxCount int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE id = $1::uuid AND tenant_id = $2::uuid AND scope_key = $3::uuid`, confirmed.EventID, scope.TenantID, scope.ScopeKey()).Scan(&eventCount); e != nil || eventCount != 1 {
		t.Fatalf("event row count=%d err=%v", eventCount, e)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.outbox WHERE event_id = $1::uuid AND tenant_id = $2::uuid`, confirmed.EventID, scope.TenantID).Scan(&outboxCount); e != nil || outboxCount != 1 {
		t.Fatalf("outbox row count=%d err=%v", outboxCount, e)
	}
	var payloadBaseline, payloadType string
	if e := pool.QueryRow(ctx, `SELECT type, payload->>'baseline_id' FROM collab.event WHERE id = $1::uuid`, confirmed.EventID).Scan(&payloadType, &payloadBaseline); e != nil || payloadType != "demand.baseline.confirmed" || payloadBaseline != draft.ID {
		t.Fatalf("event payload type=%q baseline=%q err=%v", payloadType, payloadBaseline, e)
	}
	// Stale confirm does not duplicate events/outbox.
	if _, err := baseStore.Confirm(ctx, BaseConfirmInput{BaselineID: draft.ID, ExpectedRev: 1, Proof: Proof{Type: "file", Ref: "dup"}, ActorID: actor, ActorType: "user", Now: now}); err == nil {
		t.Fatal("stale confirm succeeded")
	}
	var totalEvents int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2`, scope.TenantID, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 1 {
		t.Fatalf("events after stale confirm=%d err=%v", totalEvents, e)
	}

	// Change workflow: unconfirmed change emits no event; approval supersedes and emits.
	change, err := changeStore.Create(ctx, ChangeRecord{
		Scope: scope, RequirementID: req.ID, FromID: draft.ID, Kind: "temporary_insertion",
		Reason: "Urgent customer fix", Delta: map[string]any{"scope_boundary": "Expanded"},
		Impact: map[string]any{"affected_acceptance_criteria": []any{"export"}}, State: "draft",
	}, actor, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("create change: %+v", err)
	}
	change, err = changeStore.Update(ctx, scope.TenantID, change.ID, change.Rev, ChangeRecord{
		Reason: change.Reason, Delta: change.Delta, Impact: change.Impact, State: "pending_confirm",
	}, actor, now.Add(3*time.Second))
	if err != nil || change.State != "pending_confirm" || change.Rev != 2 {
		t.Fatalf("update change = %+v err=%+v", change, err)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 1 {
		t.Fatalf("pending change emitted event: count=%d err=%v", totalEvents, e)
	}
	approved, err := baseStore.SupersedeForChange(ctx, ChangeApproveInput{
		ChangeID: change.ID, ChangeRev: change.Rev, RequirementID: req.ID, SourceBaselineID: draft.ID,
		Delta: change.Delta, Impact: change.Impact, Kind: change.Kind,
		Proof: Proof{Type: "file", Ref: "pg-change-proof"}, ActorID: actor, ActorType: "user", TraceID: "pg-trace", Now: now.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatalf("supersede for change: %+v", err)
	}
	if approved.Baseline.No != 2 || approved.Baseline.ID == draft.ID || approved.Baseline.SourceChangeID != change.ID || approved.Seq != 2 {
		t.Fatalf("approved baseline = %+v change=%+v", approved.Baseline, approved)
	}
	old, err := baseStore.GetByID(ctx, draft.ID)
	if err != nil || old.State != "superseded" {
		t.Fatalf("old baseline = %+v err=%+v", old, err)
	}
	accepted, err := changeStore.GetByID(ctx, change.ID)
	if err != nil || accepted.State != "confirmed" || accepted.ToID != approved.Baseline.ID || accepted.DecidedBy != actor {
		t.Fatalf("accepted change = %+v err=%+v", accepted, err)
	}
	reqRow, err = reqStore.GetByID(ctx, req.ID)
	if err != nil || reqRow.CurrentBaseline != approved.Baseline.ID {
		t.Fatalf("moved pointer = %+v err=%+v", reqRow, err)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 2 {
		t.Fatalf("events after approval=%d err=%v", totalEvents, e)
	}
	var approvalOutbox int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.outbox WHERE event_id = $1::uuid`, approved.EventID).Scan(&approvalOutbox); e != nil || approvalOutbox != 1 {
		t.Fatalf("approval outbox count=%d err=%v", approvalOutbox, e)
	}
	// Rejection preserves pointer and emits nothing.
	rej, err := changeStore.Create(ctx, ChangeRecord{
		Scope: scope, RequirementID: req.ID, FromID: approved.Baseline.ID, Kind: "standard",
		Reason: "Rejected change", Delta: map[string]any{}, Impact: map[string]any{}, State: "draft",
	}, actor, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("create reject change: %+v", err)
	}
	rej, err = changeStore.Update(ctx, scope.TenantID, rej.ID, rej.Rev, ChangeRecord{Reason: rej.Reason, Delta: rej.Delta, Impact: rej.Impact, State: "pending_confirm"}, actor, now.Add(6*time.Second))
	if err != nil {
		t.Fatalf("advance reject change: %+v", err)
	}
	rej, err = changeStore.Reject(ctx, scope.TenantID, rej.ID, rej.Rev, Proof{Type: "text", Ref: "No"}, actor, now.Add(7*time.Second))
	if err != nil || rej.State != "rejected" {
		t.Fatalf("reject change = %+v err=%+v", rej, err)
	}
	reqRow, _ = reqStore.GetByID(ctx, req.ID)
	if reqRow.CurrentBaseline != approved.Baseline.ID {
		t.Fatalf("reject moved pointer: %q", reqRow.CurrentBaseline)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 2 {
		t.Fatalf("reject emitted event: count=%d err=%v", totalEvents, e)
	}
	// Soft archive retains row and emits nothing.
	ack, err := changeStore.Create(ctx, ChangeRecord{
		Scope: scope, RequirementID: req.ID, FromID: approved.Baseline.ID, Kind: "standard",
		Reason: "Archive me", Delta: map[string]any{}, Impact: map[string]any{}, State: "draft",
	}, actor, now.Add(8*time.Second))
	if err != nil {
		t.Fatalf("create archive change: %+v", err)
	}
	ack, err = changeStore.Archive(ctx, scope.TenantID, ack.ID, ack.Rev, actor, now.Add(9*time.Second))
	if err != nil || !ack.Archived() {
		t.Fatalf("archive change = %+v err=%+v", ack, err)
	}
	if _, err := changeStore.GetByID(ctx, ack.ID); err != nil {
		t.Fatalf("archived row missing: %+v", err)
	}
}
