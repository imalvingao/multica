package collabv1

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

// TestPGSplitCallDetailAuditReaderIntegration exercises the PostgreSQL audit
// reader behind the in-batch call detail endpoint with real scheduler audits,
// tenant filtering and operation filtering.
func TestPGSplitCallDetailAuditReaderIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	// The collab migration set leaves the shared audit_event table to the
	// application migration set; create the exact production shape here so the
	// PG audit sink and reader run against real PostgreSQL columns and JSONB.
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS audit_event (
		id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		tenant_id UUID,
		workspace_id UUID,
		project_id UUID,
		category TEXT NOT NULL,
		action TEXT NOT NULL,
		actor_type TEXT NOT NULL,
		actor_id UUID,
		target_type TEXT NOT NULL,
		target_id UUID,
		result TEXT NOT NULL,
		reason_code TEXT,
		metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
		request_id TEXT,
		ip TEXT
	)`); err != nil {
		t.Fatalf("create audit_event table: %v", err)
	}
	env := newSplitSchedulerPGEnv(t, pool)
	sink := NewDBAuditSink(pool)
	env.sched.Audit = sink
	env.svc.Audit = sink
	reader := NewPGSplitCallAuditReader(pool)
	env.svc.CallAudits = reader

	steps := []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}
	created, _ := env.createBatch(t, steps, http.StatusAccepted)
	epicReq := env.dispatchOne(t)
	if epicReq.Step != SplitKindEpic || epicReq.Attempt != 1 {
		t.Fatalf("epic dispatch = %+v", epicReq)
	}
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Call Detail Epic One"),
		splitCandidateItem(SplitOrphanSource, "PG Call Detail Epic Two"),
	})
	if res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", out, "", false); aerr != nil ||
		res.Disposition != SplitLayerDispositionSaved || res.LayerNodes != 2 {
		t.Fatalf("apply epic output = %+v err=%+v", res, aerr)
	}

	// Noise that must be filtered out: another batch's layer audit and a
	// non-layer audit for the same batch.
	scope := env.projAScope()
	otherBatchID := uuid.NewString()
	sink.Record(ctx, AuditRecord{
		TenantID: env.tenantA, WorkspaceID: env.wsA1, ProjectID: scope.ProjectID,
		Category: AuditCategoryCollab, Action: SplitAuditLayerFailed,
		TargetType: "split_batch", TargetID: otherBatchID, Result: "failed",
		Metadata: map[string]any{"operation": "split_layer", "event": SplitAuditLayerFailed, "attempt_id": uuid.NewString()},
	})
	sink.Record(ctx, AuditRecord{
		TenantID: env.tenantA, WorkspaceID: env.wsA1, ProjectID: scope.ProjectID,
		Category: AuditCategoryCollab, Action: "generate",
		TargetType: "split_batch", TargetID: created.ID, Result: "success",
		Metadata: map[string]any{"operation": "generate", "batch_id": created.ID},
	})

	audits, aerr := reader.ListSplitCallAudits(ctx, env.tenantA, created.ID)
	if aerr != nil || len(audits) == 0 {
		t.Fatalf("PG call audits = %d err=%+v", len(audits), aerr)
	}
	saved, dispatched := 0, 0
	for _, audit := range audits {
		if audit.TargetID != created.ID {
			t.Fatalf("PG call audit unexpected target: %+v", audit)
		}
		if op, _ := audit.Metadata["operation"].(string); op != "split_layer" {
			t.Fatalf("PG call audit operation = %q", op)
		}
		if attemptID, _ := audit.Metadata["attempt_id"].(string); attemptID == "" {
			t.Fatalf("PG call audit missing attempt_id: %+v", audit.Metadata)
		}
		switch audit.Action {
		case SplitAuditLayerSaved:
			saved++
		case SplitAuditLayerDispatched:
			dispatched++
		default:
			t.Fatalf("PG call audit unexpected action: %+v", audit)
		}
	}
	if saved != 1 || dispatched != 1 {
		t.Fatalf("PG layer audit counts saved=%d dispatched=%d, want 1/1", saved, dispatched)
	}
	if cross, cerr := reader.ListSplitCallAudits(ctx, env.tenantB, created.ID); cerr != nil || len(cross) != 0 {
		t.Fatalf("cross-tenant PG call audits = %d err=%+v, want 0", len(cross), cerr)
	}
	if empty, eerr := reader.ListSplitCallAudits(ctx, env.tenantA, otherBatchID); eerr != nil || len(empty) != 1 {
		t.Fatalf("other batch PG call audits = %d err=%+v, want 1", len(empty), eerr)
	}

	/* HTTP call detail list and single lookup over the PG-backed batch. */
	listRec := env.do(http.MethodGet, splitBatchPath(created.ID)+"/calls", humanP(env.memberA), "", nil)
	listBody := decodeSuccess(t, listRec, http.StatusOK)
	listRaw, _ := json.Marshal(listBody["data"])
	var list SplitCallList
	if err := json.Unmarshal(listRaw, &list); err != nil {
		t.Fatalf("decode PG call list: %v body=%s", err, listRaw)
	}
	if list.BatchID != created.ID || len(list.Calls) != 1 {
		t.Fatalf("PG call list = %+v", list)
	}
	call := list.Calls[0]
	if call.Step != SplitKindEpic || call.Attempt != 1 || call.Status != SplitAttemptStatusSucceeded ||
		call.LastEvent != SplitAuditLayerSaved || call.Disposition != SplitLayerDispositionSaved ||
		call.NodeCount != 2 || call.AttemptID == "" || call.Executor != SplitExecutorLocal ||
		call.RejectionReason != "" || call.DiscardReason != "" || len(call.Events) != 2 {
		t.Fatalf("PG call detail = %+v", call)
	}
	if call.Events[0].Event != SplitAuditLayerDispatched || call.Events[0].Result != "success" ||
		call.Events[1].Event != SplitAuditLayerSaved || call.Events[1].Result != "success" ||
		call.Events[1].NodeCount != 2 || call.Events[1].NextStep != "" {
		t.Fatalf("PG call events = %+v", call.Events)
	}

	oneRec := env.do(http.MethodGet, splitBatchPath(created.ID)+"/calls/"+call.AttemptID, humanP(env.memberA), "", nil)
	oneBody := decodeSuccess(t, oneRec, http.StatusOK)
	oneRaw, _ := json.Marshal(oneBody["data"])
	var one SplitCallDetail
	if err := json.Unmarshal(oneRaw, &one); err != nil {
		t.Fatalf("decode PG single call: %v body=%s", err, oneRaw)
	}
	if one.AttemptID != call.AttemptID || one.Status != call.Status || one.LastEvent != call.LastEvent {
		t.Fatalf("PG single call = %+v", one)
	}
	crossRec := env.do(http.MethodGet, splitBatchPath(created.ID)+"/calls", humanP(env.outsiderB), "", nil)
	assertError(t, crossRec, http.StatusNotFound, CodeNotFound)
}
