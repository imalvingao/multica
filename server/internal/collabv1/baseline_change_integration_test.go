package collabv1

import (
	"sync"
	"testing"
	"time"
)

func TestBaselineChangePostgresIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	reqStore := NewPGRequirementStore(pool)
	baseStore := NewPGBaselineStore(pool)
	changeStore := NewPGChangeStore(pool)
	templateStore := NewPGTemplateStore(pool)
	reviewStore := NewPGReviewStore(pool)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	actor := pgActor(100)
	reviewer := pgActor(101)
	scope := pgTemplateScope(ScopeKindProject, 1, 10, 20)
	dir := NewMemoryDirectory()
	dir.AddTenant(TenantRecord{ID: scope.TenantID})
	dir.AddWorkspace(WorkspaceRecord{ID: scope.WorkspaceID, TenantID: scope.TenantID})
	dir.AddProject(ProjectRecord{ID: scope.ProjectID, WorkspaceID: scope.WorkspaceID, TenantID: scope.TenantID, Visibility: "members", LeadUserID: actor})
	for _, user := range []string{actor, reviewer} {
		dir.AddMembership(MembershipRecord{TenantID: scope.TenantID, UserID: user, Role: "member"})
		dir.AddUserEpoch(user, 1)
		dir.AddWorkspaceMember(scope.WorkspaceID, user, "member")
		dir.AddProjectMember(scope.ProjectID, user)
	}
	authz := &Authorizer{Directory: dir, Policies: NewMemoryPolicyStore(), Audit: NewMemoryAuditSink(), TenantModeOn: true, Now: func() time.Time { return now }}
	baseStore.SetConfirmerResolver(NewPeopleService(authz, NewMemoryPeopleStore(), nil, nil, func() time.Time { return now }))
	tpl, tplErr := templateStore.Create(ctx, TemplateRecord{
		Scope: scope, Type: "requirement", Name: "PG baseline workflow", State: TemplateVersionActive,
		States: []StateDef{
			{Code: "draft", Name: "Draft", Initial: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}},
			{Code: "baseline_confirmed", Name: "Baseline confirmed", BaselineConfirmed: true, EditableFields: []string{}, VisibleFields: []string{"title"}},
		},
		Edges: []EdgeDef{{From: "draft", To: "baseline_confirmed", Label: "Confirm baseline", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{}}},
		Gates: []GateDef{{Stage: "baseline_review", Name: "Baseline review", Roles: []string{"reviewer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent}},
	}, actor, now)
	if tplErr != nil {
		t.Fatalf("create template: %+v", tplErr)
	}
	req, err := reqStore.Create(ctx, RequirementRecord{
		Scope: scope, Type: "requirement", TemplateID: tpl.ID, TemplateVersion: tpl.Version, TemplateRev: tpl.Rev,
		Title: "PG baseline requirement", Owner: actor, Priority: "high", State: "draft",
		Values: map[string]any{"goal": "Ship baseline store", "category": "feature"},
		Roles:  []RequirementRole{{Role: "reviewer", Users: []string{actor, reviewer}}},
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
		Snapshot: map[string]any{
			"title": "PG baseline", "goal": "Ship baseline store", "target": "baseline_confirmed",
			"scope_boundary": "Store only", "acceptance_criteria": []any{"Persisted"},
			"priority": "high", "constraints": []any{"No schema rewrite"}, "related_roles": []any{"reviewer"},
			"dependency_risks": []any{"Event retention"}, "expected_time": "2027-01-15",
		},
	}, actor, now)
	if err != nil {
		t.Fatalf("create baseline: %+v", err)
	}
	if _, err := baseStore.CurrentConfirmed(ctx, req.ID); err == nil || err.Code != CodeBaselineRequired {
		t.Fatalf("draft baseline passed gate: %+v", err)
	}
	// Initial confirmation rejects a requirement without a passed review and
	// writes no pointer or event.
	if _, noReviewErr := baseStore.Confirm(ctx, BaseConfirmInput{
		BaselineID: draft.ID, ExpectedRev: draft.Rev, Proof: Proof{Type: "file", Ref: "pg-proof"},
		ActorID: actor, ActorType: "user", TraceID: "pg-trace", Now: now.Add(500 * time.Millisecond),
	}); noReviewErr == nil || noReviewErr.Code != CodeEvidenceRequired {
		t.Fatalf("confirm without passed review = %+v, want EVIDENCE_REQUIRED", noReviewErr)
	}
	if reqBefore, rerr := reqStore.GetByID(ctx, req.ID); rerr != nil || reqBefore.CurrentBaseline != "" {
		t.Fatalf("failed confirm moved pointer: %+v err=%+v", reqBefore, rerr)
	}
	var totalEvents int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 0 {
		t.Fatalf("failed confirm emitted event: count=%d err=%v", totalEvents, e)
	}
	if _, rerr := reviewStore.Create(ctx, ReviewRecord{
		Scope: scope, RequirementID: req.ID, Result: ReviewResultPassed,
		Opinion: "Scope and acceptance reviewed", ReviewerID: actor, ReviewerType: "user",
	}, actor, now.Add(600*time.Millisecond)); rerr != nil {
		t.Fatalf("create review: %+v", rerr)
	}
	// All-countersign gate rejects confirmation while one resolved defender has
	// not passed a review, without advancing the pointer or emitting events.
	if _, missingErr := baseStore.Confirm(ctx, BaseConfirmInput{
		BaselineID: draft.ID, ExpectedRev: draft.Rev, Proof: Proof{Type: "file", Ref: "pg-proof"},
		ActorID: actor, ActorType: "user", TraceID: "pg-trace", Now: now.Add(650 * time.Millisecond),
	}); missingErr == nil || missingErr.Code != CodeEvidenceRequired {
		t.Fatalf("confirm with incomplete countersign = %+v, want EVIDENCE_REQUIRED", missingErr)
	}
	if reqBefore, rerr := reqStore.GetByID(ctx, req.ID); rerr != nil || reqBefore.CurrentBaseline != "" {
		t.Fatalf("incomplete countersign moved pointer: %+v err=%+v", reqBefore, rerr)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 0 {
		t.Fatalf("incomplete countersign emitted event: count=%d err=%v", totalEvents, e)
	}
	if _, rerr := reviewStore.Create(ctx, ReviewRecord{
		Scope: scope, RequirementID: req.ID, Result: ReviewResultPassed,
		Opinion: "Second reviewer approved", ReviewerID: reviewer, ReviewerType: "user",
	}, reviewer, now.Add(700*time.Millisecond)); rerr != nil {
		t.Fatalf("create second review: %+v", rerr)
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
	var payloadBaseline, payloadType, eventTraceID, eventSource string
	var eventSeq int64
	if e := pool.QueryRow(ctx, `SELECT type, payload->>'baseline_id', COALESCE(trace_id, ''), seq, source FROM collab.event WHERE id = $1::uuid`, confirmed.EventID).Scan(&payloadType, &payloadBaseline, &eventTraceID, &eventSeq, &eventSource); e != nil || payloadType != "demand.baseline.confirmed" || payloadBaseline != draft.ID {
		t.Fatalf("event payload type=%q baseline=%q err=%v", payloadType, payloadBaseline, e)
	}
	if eventTraceID != "pg-trace" || eventSeq != 1 || eventSource != "demand" {
		t.Fatalf("confirm event trace_id=%q seq=%d source=%q, want pg-trace/1/demand", eventTraceID, eventSeq, eventSource)
	}
	// Another source keeps its own sequence on the same stream; it must not
	// offset or collide with demand's sequence.
	if _, e := pool.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES (gen_random_uuid(), $1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, 1, $4::uuid, $4::uuid, $5, $5,
		$6, 1, 'execution.probe', '{"type":"system"}'::jsonb, 'execution', '{}'::jsonb, $5, '{}'::jsonb, 'exec-trace')`,
		scope.TenantID, scope.WorkspaceID, scope.ProjectID, actor, now.Add(1500*time.Millisecond), "requirement:"+req.ID); e != nil {
		t.Fatalf("insert interleaved execution event: %v", e)
	}
	// Stale confirm does not duplicate events/outbox.
	if _, err := baseStore.Confirm(ctx, BaseConfirmInput{BaselineID: draft.ID, ExpectedRev: 1, Proof: Proof{Type: "file", Ref: "dup"}, ActorID: actor, ActorType: "user", Now: now}); err == nil {
		t.Fatal("stale confirm succeeded")
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2 AND source = 'demand'`, scope.TenantID, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 1 {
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
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 1 {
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
	if e := pool.QueryRow(ctx, `SELECT COALESCE(trace_id, ''), seq, source FROM collab.event WHERE id = $1::uuid`, approved.EventID).Scan(&eventTraceID, &eventSeq, &eventSource); e != nil || eventTraceID != "pg-trace" || eventSeq != 2 || eventSource != "demand" {
		t.Fatalf("approve event trace_id=%q seq=%d source=%q err=%v, want pg-trace/2/demand", eventTraceID, eventSeq, eventSource, e)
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
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 2 {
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
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 2 {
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

	// Stale serial approval on an old source baseline must not overwrite the
	// newer baseline or emit versions/events/outbox rows.
	pendingChange := func(reason string, at time.Time) ChangeRecord {
		t.Helper()
		currentReq, rerr := reqStore.GetByID(ctx, req.ID)
		if rerr != nil || currentReq.CurrentBaseline == "" {
			t.Fatalf("load current baseline for %q: %+v err=%+v", reason, currentReq, rerr)
		}
		c, cerr := changeStore.Create(ctx, ChangeRecord{
			Scope: scope, RequirementID: req.ID, FromID: currentReq.CurrentBaseline, Kind: "standard",
			Reason: reason, Delta: map[string]any{"scope_boundary": reason}, Impact: map[string]any{}, State: "draft",
		}, actor, at)
		if cerr != nil {
			t.Fatalf("create pending change %q: %+v", reason, cerr)
		}
		c, cerr = changeStore.Update(ctx, scope.TenantID, c.ID, c.Rev, ChangeRecord{
			Reason: c.Reason, Delta: c.Delta, Impact: c.Impact, State: "pending_confirm",
		}, actor, at.Add(time.Second))
		if cerr != nil {
			t.Fatalf("advance pending change %q: %+v", reason, cerr)
		}
		return c
	}
	srcA := pendingChange("Stale serial A", now.Add(10*time.Second))
	srcB := pendingChange("Stale serial B", now.Add(12*time.Second))
	approveInput := func(c ChangeRecord, at time.Time) ChangeApproveInput {
		return ChangeApproveInput{
			ChangeID: c.ID, ChangeRev: c.Rev, RequirementID: req.ID, SourceBaselineID: c.FromID,
			Delta: c.Delta, Impact: c.Impact, Kind: c.Kind,
			Proof: Proof{Type: "file", Ref: "pg-change-proof"}, ActorID: actor, ActorType: "user", TraceID: "pg-trace", Now: at,
		}
	}
	supA, err := baseStore.SupersedeForChange(ctx, approveInput(srcA, now.Add(15*time.Second)))
	if err != nil {
		t.Fatalf("approve serial A: %+v", err)
	}
	reqBeforeStale, err := reqStore.GetByID(ctx, req.ID)
	if err != nil {
		t.Fatalf("load requirement before stale approval: %+v", err)
	}
	if _, staleErr := baseStore.SupersedeForChange(ctx, approveInput(srcB, now.Add(16*time.Second))); staleErr == nil || staleErr.Code != CodeRevConflict {
		t.Fatalf("stale serial approval = %+v, want REV_CONFLICT", staleErr)
	}
	reqAfterStale, err := reqStore.GetByID(ctx, req.ID)
	if err != nil || reqAfterStale.CurrentBaseline != supA.Baseline.ID || reqAfterStale.Rev != reqBeforeStale.Rev {
		t.Fatalf("stale approval changed requirement: before=%+v after=%+v err=%+v", reqBeforeStale, reqAfterStale, err)
	}
	staleB, err := changeStore.GetByID(ctx, srcB.ID)
	if err != nil || staleB.State != "pending_confirm" || staleB.Rev != srcB.Rev {
		t.Fatalf("stale approval changed source change: %+v err=%+v", staleB, err)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 3 {
		t.Fatalf("events after stale approval = %d err=%v, want 3", totalEvents, e)
	}
	var baselineRows int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.baseline WHERE requirement_id = $1::uuid`, req.ID).Scan(&baselineRows); e != nil || baselineRows != 3 {
		t.Fatalf("baseline rows after stale approval = %d err=%v, want 3", baselineRows, e)
	}

	// Concurrent approvals against the same current baseline: exactly one wins.
	concC := pendingChange("Concurrent C", now.Add(20*time.Second))
	concD := pendingChange("Concurrent D", now.Add(21*time.Second))
	type outcome struct {
		res ChangeApproveResult
		err *Error
	}
	results := make([]outcome, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res, aerr := baseStore.SupersedeForChange(ctx, approveInput(concC, now.Add(25*time.Second)))
		results[0] = outcome{res: res, err: aerr}
	}()
	go func() {
		defer wg.Done()
		res, aerr := baseStore.SupersedeForChange(ctx, approveInput(concD, now.Add(26*time.Second)))
		results[1] = outcome{res: res, err: aerr}
	}()
	wg.Wait()
	successes, conflicts := 0, 0
	var winner ChangeApproveResult
	winnerIdx := -1
	for i, result := range results {
		switch {
		case result.err == nil:
			successes++
			winner = result.res
			winnerIdx = i
		case result.err.Code == CodeRevConflict:
			conflicts++
		default:
			t.Fatalf("concurrent approval %d unexpected error: %+v", i, result.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent approvals successes=%d conflicts=%d results=%+v", successes, conflicts, results)
	}
	reqAfterConc, err := reqStore.GetByID(ctx, req.ID)
	if err != nil || reqAfterConc.CurrentBaseline != winner.Baseline.ID || reqAfterConc.Rev != reqAfterStale.Rev+1 {
		t.Fatalf("concurrent approval pointer/rev = %+v err=%+v", reqAfterConc, err)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.event WHERE stream = $1 AND source = 'demand'`, "requirement:"+req.ID).Scan(&totalEvents); e != nil || totalEvents != 4 {
		t.Fatalf("events after concurrent approval = %d err=%v, want 4", totalEvents, e)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.outbox WHERE event_id = $1::uuid`, winner.EventID).Scan(&outboxCount); e != nil || outboxCount != 1 {
		t.Fatalf("winner outbox count=%d err=%v", outboxCount, e)
	}
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM collab.baseline WHERE requirement_id = $1::uuid`, req.ID).Scan(&baselineRows); e != nil || baselineRows != 4 {
		t.Fatalf("baseline rows after concurrent approval = %d err=%v, want 4", baselineRows, e)
	}
	loser := concC
	if winnerIdx == 0 {
		loser = concD
	}
	loserAfter, err := changeStore.GetByID(ctx, loser.ID)
	if err != nil || loserAfter.State != "pending_confirm" || loserAfter.Rev != loser.Rev {
		t.Fatalf("concurrent loser changed: %+v err=%+v", loserAfter, err)
	}
	winnerAfter, err := changeStore.GetByID(ctx, winner.ChangeID)
	if err != nil || winnerAfter.State != "confirmed" || winnerAfter.ToID != winner.Baseline.ID {
		t.Fatalf("concurrent winner changed: %+v err=%+v", winnerAfter, err)
	}
}
