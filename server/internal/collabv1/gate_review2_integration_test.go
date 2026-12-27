package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (h *pgGateHarness) addActiveGateTemplate(t *testing.T, ctx context.Context, typ, name string, cfg TemplateConfig) TemplateRecord {
	t.Helper()
	rec := TemplateRecord{Scope: h.proj1Scope(), Type: typ, Name: name}
	rec.ApplyTemplateConfig(cfg)
	created, err := h.pgTemplates.Create(ctx, rec, h.adminA, time.Now().UTC())
	if err != nil {
		t.Fatalf("create extra PG template: %+v", err)
	}
	active, err := h.pgTemplates.UpdateState(ctx, h.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatalf("activate extra PG template: %+v", err)
	}
	return active
}

func (h *pgGateHarness) createTypedReq(t *testing.T, typ, creator, title string, roles []any) string {
	t.Helper()
	created := h.createRequirement(t, creator, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     typ,
		"title":    title,
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "deliver stage"},
		"roles":    roles,
	})
	return created["id"].(string)
}

func pgGateAudits(h *pgGateHarness, needle string) []AuditRecord {
	records := h.audit.Records()
	out := make([]AuditRecord, 0)
	for _, rec := range records {
		if strings.Contains(rec.Action, needle) {
			out = append(out, rec)
		}
	}
	return out
}

func pgRequirementHandoverState(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, reqID string) (state string, locked bool, handoverRows int) {
	t.Helper()
	var lockID string
	if err := pool.QueryRow(ctx, `SELECT state, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, reqID).Scan(&state, &lockID); err != nil {
		t.Fatalf("query requirement handover state: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.handover WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid`, tenantID, reqID).Scan(&handoverRows); err != nil {
		t.Fatalf("count handover rows: %v", err)
	}
	return state, lockID != "", handoverRows
}

func TestGatePostgresSequentialCycleAndAcyclicRemediation(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cycleCfgOff := gateWorkflowConfig(GateDef{Stage: "S1", Name: "Sequential cycle", Roles: []string{"role_a", "role_b"}, CountersignMode: GateModeSequential, SeparationOfDuties: boolRef(false), ReturnTo: GateReturnCurrent})
	h := newPGGateHarnessWithConfig(t, pool, ctx, cycleCfgOff)
	cycleCfgOn := gateWorkflowConfig(GateDef{Stage: "S1", Name: "Sequential cycle", Roles: []string{"role_a", "role_b"}, CountersignMode: GateModeSequential, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent})
	h.addActiveGateTemplate(t, ctx, "workflow_sod_on", "PG gate workflow sod on", cycleCfgOn)

	for _, tc := range []struct {
		name string
		typ  string
	}{
		{name: "sod_disabled", typ: "workflow"},
		{name: "sod_enabled", typ: "workflow_sod_on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqID := h.createTypedReq(t, tc.typ, h.memberA, "PG sequential cycle "+tc.name, []any{
				map[string]any{"role": "role_a", "users": []string{h.leadA, h.adminA}},
				map[string]any{"role": "role_b", "users": []string{h.adminA, h.leadA}},
			})
			rec := h.submit(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "cycle-proof"})
			e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
			if !strings.Contains(e.Message, "sequential") {
				t.Errorf("PG sequential cycle error = %q", e.Message)
			}
			if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
				t.Errorf("PG sequential cycle persisted gates = %d", n)
			}
			if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
				t.Errorf("PG sequential cycle emitted events = %d", n)
			}
			if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
				t.Errorf("PG sequential cycle emitted notices = %d", n)
			}
		})
	}

	// Acyclic lists complete under both SoD configurations.
	for _, tc := range []struct {
		name  string
		typ   string
		roles []any
	}{
		{
			name: "sod_disabled_acyclic",
			typ:  "workflow",
			roles: []any{
				map[string]any{"role": "role_a", "users": []string{h.leadA, h.adminA}},
				map[string]any{"role": "role_b", "users": []string{h.adminA, h.memberA}},
			},
		},
		{
			name: "sod_enabled_acyclic",
			typ:  "workflow_sod_on",
			roles: []any{
				map[string]any{"role": "role_a", "users": []string{h.leadA, h.adminA}},
				map[string]any{"role": "role_b", "users": []string{h.adminA}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqID := h.createTypedReq(t, tc.typ, h.memberA, "PG acyclic sequential "+tc.name, tc.roles)
			created := h.submitOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "acyclic-proof"})
			gateID := created["id"].(string)
			rec := h.vote(t, h.leadA, gateID, map[string]any{"result": "pass"}, "1")
			partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
			if partial["status"] != GateStatusPartiallyPassed {
				t.Fatalf("PG acyclic first vote = %#v", partial)
			}
			rec = h.vote(t, h.adminA, gateID, map[string]any{"result": "pass"}, "2")
			if tc.typ == "workflow" {
				decodeSuccess(t, rec, http.StatusOK)
				rec = h.vote(t, h.memberA, gateID, map[string]any{"result": "pass", "reason": "explicit override in acyclic sequential gate"}, "3")
			}
			passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
			if passed["status"] != GateStatusPassed {
				t.Fatalf("PG acyclic passed = %#v", passed)
			}
		})
	}
}

func TestGatePostgresReopenBindingAndExecutorRemediation(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGGateHarness(t, pool, ctx,
		GateDef{Stage: "S1", Name: "Paused round binding", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	pauseGate := func(t *testing.T, user, gateID, checker, denyID string) map[string]any {
		t.Helper()
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: checker, Effect: EffectDeny, Rev: 1,
		})
		paused := requirementData(t, decodeSuccess(t, h.getGate(t, user, gateID), http.StatusOK))
		if paused["status"] != GateStatusPaused {
			t.Fatalf("PG gate did not pause: %#v", paused)
		}
		if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
			t.Fatalf("restore checker policy: %+v", err)
		}
		return paused
	}

	t.Run("stale paused round reopen rejected", func(t *testing.T) {
		reqID := h.createReq(t, h.memberA, "PG stale paused reopen", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
		})
		round1 := h.submitOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "pg-stale-proof"})
		round1ID := round1["id"].(string)
		paused := pauseGate(t, h.leadA, round1ID, h.adminA, testUUID(t, 1301))
		if paused["rev"] != float64(2) {
			t.Fatalf("PG paused round1 rev = %v", paused["rev"])
		}
		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("pg-reopen-r2"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		round2ID := round2["id"].(string)
		if round2["round"] != float64(2) || round2["previous_gate_id"] != round1ID {
			t.Fatalf("PG reopened round2 = %#v", round2)
		}
		rec = h.vote(t, h.leadA, round2ID, map[string]any{"result": "return", "reason": "rework required"}, "1")
		returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if returned["status"] != GateStatusReturned {
			t.Fatalf("PG round2 return = %#v", returned)
		}
		gatesBefore := pgGateCount(t, pool, ctx, h.tenantA, reqID)
		eventsBefore := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("pg-reopen-stale"), "2"))
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if !strings.Contains(e.Message, "latest") && !strings.Contains(e.Message, "paused") {
			t.Errorf("PG stale reopen error = %q", e.Message)
		}
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != gatesBefore || n != 2 {
			t.Errorf("PG gate rows after stale reopen = %d, before=%d, want 2", n, gatesBefore)
		}
		if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsBefore {
			t.Errorf("PG events after stale reopen = %d, before=%d", n, eventsBefore)
		}
		var oldStatus, oldProofRef, latestStatus, latestPrev string
		if err := pool.QueryRow(ctx, `SELECT status, COALESCE(proof->>'ref', '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, round1ID).Scan(&oldStatus, &oldProofRef); err != nil {
			t.Fatalf("query old round1: %v", err)
		}
		if oldStatus != GateStatusPaused || oldProofRef != "pg-stale-proof" {
			t.Errorf("PG old round1 = status:%s proof_ref:%q", oldStatus, oldProofRef)
		}
		if err := pool.QueryRow(ctx, `SELECT status, COALESCE(previous_gate_id::text, '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, round2ID).Scan(&latestStatus, &latestPrev); err != nil {
			t.Fatalf("query latest round2: %v", err)
		}
		if latestStatus != GateStatusReturned || latestPrev != round1ID {
			t.Errorf("PG latest round2 = status:%s previous:%q", latestStatus, latestPrev)
		}
		audits := pgGateAudits(h, "gate.reopen")
		success := 0
		for _, a := range audits {
			if a.Result == "success" {
				success++
				if a.Metadata["reopened_from"] != round1ID {
					t.Errorf("PG gate.reopen audit reopened_from = %#v, want %q", a.Metadata["reopened_from"], round1ID)
				}
			}
		}
		if success != 1 {
			t.Errorf("PG successful gate.reopen audits = %d, want 1 (%+v)", success, audits)
		}
	})

	t.Run("latest paused round can pause again and concurrent reopen has one winner", func(t *testing.T) {
		reqID := h.createReq(t, h.memberA, "PG concurrent paused reopen", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
		})
		round1 := h.submitOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "pg-round1-proof"})
		round1ID := round1["id"].(string)
		pauseGate(t, h.leadA, round1ID, h.adminA, testUUID(t, 1302))
		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("pg-reopen-2"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		round2ID := round2["id"].(string)
		paused2 := pauseGate(t, h.leadA, round2ID, h.adminA, testUUID(t, 1303))
		if paused2["rev"] != float64(2) {
			t.Fatalf("PG paused round2 rev = %v", paused2["rev"])
		}
		eventsBefore := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
		path := APIPrefix + "/gates/" + round2ID + "/reopen"
		headersA := writeHeaders(h.nextKey("pg-reopen-race-a"), "2")
		headersB := writeHeaders(h.nextKey("pg-reopen-race-b"), "2")
		start := make(chan struct{})
		results := make(chan *httptest.ResponseRecorder, 2)
		var wg sync.WaitGroup
		for _, headers := range []map[string]string{headersA, headersB} {
			hdrs := headers
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results <- h.do(http.MethodPost, path, h.adminA, jsonBody(map[string]any{}), hdrs)
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		created, rejected := 0, 0
		for rec := range results {
			switch rec.Code {
			case http.StatusCreated:
				created++
				data := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
				if data["round"] != float64(3) || data["previous_gate_id"] != round2ID {
					t.Errorf("PG concurrent reopen winner = %#v", data)
				}
			case http.StatusUnprocessableEntity, http.StatusConflict:
				rejected++
			default:
				t.Errorf("PG concurrent reopen status = %d body=%s", rec.Code, rec.Body.String())
			}
		}
		if created != 1 || rejected != 1 {
			t.Fatalf("PG concurrent reopen outcomes = created:%d rejected:%d", created, rejected)
		}
		var round3 int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.gate WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid AND stage = 'S1' AND round = 3`, h.tenantA, reqID).Scan(&round3); err != nil {
			t.Fatalf("count PG round3: %v", err)
		}
		if round3 != 1 {
			t.Errorf("PG round3 rows = %d, want 1", round3)
		}
		if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsBefore+1 {
			t.Errorf("PG events after concurrent reopen = %d, before=%d", n, eventsBefore)
		}
		var prev string
		if err := pool.QueryRow(ctx, `SELECT previous_gate_id::text FROM collab.gate WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid AND stage = 'S1' AND round = 3`, h.tenantA, reqID).Scan(&prev); err != nil {
			t.Fatalf("query PG round3 previous: %v", err)
		}
		if prev != round2ID {
			t.Errorf("PG round3 previous = %q, want %q", prev, round2ID)
		}
		success := 0
		for _, a := range pgGateAudits(h, "gate.reopen") {
			if a.Result == "success" && a.Metadata["reopened_from"] == round2ID {
				success++
			}
		}
		if success != 1 {
			t.Errorf("PG successful concurrent reopen audits for round2 = %d, want 1", success)
		}
	})
}

func TestGatePostgresReopenPreservesAgentExecutor(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGGateHarness(t, pool, ctx,
		GateDef{Stage: "S1", Name: "Agent executor reopen", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createReq(t, h.memberA, "PG agent executor reopen", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.memberA, h.leadA}},
	})
	agentP := h.addAgent(t, testUUID(t, 1310), testUUID(t, 1311), h.memberA)
	rec := h.submitAs(t, agentP, reqID, "S1", map[string]any{"type": "text", "ref": "pg-agent-delivery"}, h.memberA)
	round1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round1ID := round1["id"].(string)
	if round1["actual_executor_user_id"] != h.memberA {
		t.Fatalf("PG agent gate = %#v", round1)
	}
	denyID := testUUID(t, 1312)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny, Rev: 1,
	})
	paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.memberA, round1ID), http.StatusOK))
	if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
		t.Fatalf("PG paused agent gate = %#v", paused)
	}
	if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
		t.Fatalf("restore PG leadA policy: %+v", err)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{"actual_executor_user_id": h.adminA}), writeHeaders(h.nextKey("pg-reopen-exec-conflict"), "2"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("pg-reopen-exec-ok"), "2"))
	round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round2ID := round2["id"].(string)
	if round2["actual_executor_user_id"] != h.memberA || round2["created_by"] != h.adminA {
		t.Fatalf("PG reopened agent gate = %#v", round2)
	}
	var dbExecutor, dbCreatedBy string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(actual_executor_user_id::text, ''), created_by::text FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, round2ID).Scan(&dbExecutor, &dbCreatedBy); err != nil {
		t.Fatalf("query PG reopened executor: %v", err)
	}
	if dbExecutor != h.memberA || dbCreatedBy != h.adminA {
		t.Errorf("PG reopened gate row executor=%q created_by=%q", dbExecutor, dbCreatedBy)
	}
	successAudits := 0
	for _, a := range pgGateAudits(h, "gate.reopen") {
		if a.Result == "success" {
			successAudits++
			if a.Metadata["reopened_from"] != round1ID || a.Metadata["reopened_by"] != h.adminA || a.Metadata["actual_executor_user_id"] != h.memberA {
				t.Errorf("PG gate.reopen audit metadata = %#v", a.Metadata)
			}
		}
	}
	if successAudits != 1 {
		t.Errorf("PG successful gate.reopen audits = %d, want 1", successAudits)
	}
	eventsBefore := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	rec = h.vote(t, h.memberA, round2ID, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if n := pgVoteCount(t, pool, ctx, h.tenantA, round2ID); n != 0 {
		t.Errorf("PG blocked executor self-vote persisted votes = %d", n)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsBefore {
		t.Errorf("PG blocked executor self-vote emitted events: before=%d after=%d", eventsBefore, n)
	}
	rec = h.vote(t, h.leadA, round2ID, map[string]any{"result": "pass"}, "1")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || gateViewFromDecision(t, passed)["actual_executor_user_id"] != h.memberA {
		t.Fatalf("PG independent checker vote = %#v", passed)
	}
}

func TestGatePostgresConcurrentHandoverExclusion(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := handoverGateWorkflowConfig(
		GateDef{Stage: "S1", Name: "Stage one", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	h := newPGGateHarnessWithConfig(t, pool, ctx, cfg)
	roles := []any{
		map[string]any{"role": "owner", "users": []string{h.memberA}},
		map[string]any{"role": "pm", "users": []string{h.leadA}},
	}
	gatePayload := func(reqID string) string {
		return jsonBody(map[string]any{
			"scope":   h.proj1Scope(),
			"subject": map[string]any{"kind": "requirement", "id": reqID},
			"stage":   "S1",
			"proof":   map[string]any{"type": "text", "ref": "pg-race-proof"},
		})
	}
	handoverPayload := func(reqID string) string {
		return jsonBody(map[string]any{
			"scope":     h.proj1Scope(),
			"subject":   map[string]any{"kind": "requirement", "id": reqID},
			"to_state":  "closed",
			"receivers": []any{map[string]any{"kind": "user", "id": h.memberA}},
		})
	}

	// Direct handover creation vs gate open.
	for i := 0; i < 3; i++ {
		reqID := h.createReq(t, h.memberA, fmt.Sprintf("PG direct handover race %d", i), roles)
		gateKey := h.nextKey(fmt.Sprintf("pg-race-gate-%d", i))
		handoverKey := h.nextKey(fmt.Sprintf("pg-race-handover-%d", i))
		start := make(chan struct{})
		var wg sync.WaitGroup
		var gateOut, handoverOut *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
		}()
		go func() {
			defer wg.Done()
			<-start
			handoverOut = h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, handoverPayload(reqID), writeHeaders(handoverKey, ""))
		}()
		close(start)
		wg.Wait()
		state, locked, handoverRows := pgRequirementHandoverState(t, pool, ctx, h.tenantA, reqID)
		gates := pgGateCount(t, pool, ctx, h.tenantA, reqID)
		switch {
		case gateOut.Code == http.StatusCreated && handoverOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, handoverOut)
			if e.Code != CodeGatePending {
				t.Errorf("PG direct race iter %d handover error = %+v, want GATE_PENDING", i, e)
			}
			if gates != 1 || locked || handoverRows != 0 || state != "draft" {
				t.Errorf("PG direct race iter %d gate-won state: gates=%d locked=%v handoverRows=%d state=%q", i, gates, locked, handoverRows, state)
			}
		case handoverOut.Code == http.StatusCreated && gateOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, gateOut)
			if e.Code != CodeHandoverLocked {
				t.Errorf("PG direct race iter %d gate error = %+v, want HANDOVER_LOCKED", i, e)
			}
			if gates != 0 || !locked || handoverRows != 1 || state != "draft" {
				t.Errorf("PG direct race iter %d handover-won state: gates=%d locked=%v handoverRows=%d state=%q", i, gates, locked, handoverRows, state)
			}
		default:
			t.Fatalf("PG direct race iter %d unexpected outcome gate=%d/%s handover=%d/%s", i, gateOut.Code, gateOut.Body.String(), handoverOut.Code, handoverOut.Body.String())
		}
	}

	// Handover transition with receivers vs gate open.
	for i := 0; i < 2; i++ {
		reqID := h.createReq(t, h.memberA, fmt.Sprintf("PG transition handover race %d", i), roles)
		gateKey := h.nextKey(fmt.Sprintf("pg-transition-gate-%d", i))
		transitionKey := h.nextKey(fmt.Sprintf("pg-transition-other-%d", i))
		body := jsonBody(map[string]any{
			"to":        "closed",
			"comment":   "close with handover",
			"receivers": []any{map[string]any{"kind": "user", "id": h.memberA}},
		})
		start := make(chan struct{})
		var wg sync.WaitGroup
		var gateOut, transitionOut *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
		}()
		go func() {
			defer wg.Done()
			<-start
			transitionOut = h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, body, writeHeaders(transitionKey, "1"))
		}()
		close(start)
		wg.Wait()
		state, locked, handoverRows := pgRequirementHandoverState(t, pool, ctx, h.tenantA, reqID)
		gates := pgGateCount(t, pool, ctx, h.tenantA, reqID)
		switch {
		case gateOut.Code == http.StatusCreated && transitionOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, transitionOut)
			if e.Code != CodeGatePending {
				t.Errorf("PG transition race iter %d transition error = %+v, want GATE_PENDING", i, e)
			}
			if gates != 1 || locked || handoverRows != 0 || state != "draft" {
				t.Errorf("PG transition race iter %d gate-won state: gates=%d locked=%v handoverRows=%d state=%q", i, gates, locked, handoverRows, state)
			}
		case transitionOut.Code == http.StatusOK && gateOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, gateOut)
			if e.Code != CodeHandoverLocked {
				t.Errorf("PG transition race iter %d gate error = %+v, want HANDOVER_LOCKED", i, e)
			}
			if gates != 0 || !locked || handoverRows != 1 || state != "draft" {
				t.Errorf("PG transition race iter %d handover-won state: gates=%d locked=%v handoverRows=%d state=%q", i, gates, locked, handoverRows, state)
			}
		default:
			t.Fatalf("PG transition race iter %d unexpected outcome gate=%d/%s transition=%d/%s", i, gateOut.Code, gateOut.Body.String(), transitionOut.Code, transitionOut.Body.String())
		}
	}

	// Final acceptance vs gate open.
	reqID := h.createReq(t, h.memberA, "PG final accept race", roles)
	rec := h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, handoverPayload(reqID), writeHeaders(h.nextKey("pg-final-handover"), ""))
	hid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	gateKey := h.nextKey("pg-final-gate")
	acceptKey := h.nextKey("pg-final-accept")
	start := make(chan struct{})
	var wg sync.WaitGroup
	var gateOut, acceptOut *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
	}()
	go func() {
		defer wg.Done()
		<-start
		acceptOut = h.do(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide", h.memberA, `{"action":"accept"}`, writeHeaders(acceptKey, "1"))
	}()
	close(start)
	wg.Wait()
	if acceptOut.Code != http.StatusOK {
		t.Fatalf("PG final accept status = %d body=%s", acceptOut.Code, acceptOut.Body.String())
	}
	switch gateOut.Code {
	case http.StatusConflict:
		e := decodeErrorBody(t, gateOut)
		if e.Code != CodeHandoverLocked {
			t.Errorf("PG final accept race gate error = %+v, want HANDOVER_LOCKED", e)
		}
	case http.StatusUnprocessableEntity:
		e := decodeErrorBody(t, gateOut)
		if e.Code != CodeInvalidEdge {
			t.Errorf("PG final accept race gate error = %+v, want INVALID_EDGE", e)
		}
	default:
		t.Fatalf("PG final accept race gate status = %d body=%s", gateOut.Code, gateOut.Body.String())
	}
	state, locked, handoverRows := pgRequirementHandoverState(t, pool, ctx, h.tenantA, reqID)
	if state != "closed" || locked || handoverRows != 1 {
		t.Errorf("PG final accepted state: state=%q locked=%v handoverRows=%d", state, locked, handoverRows)
	}
	if gates := pgGateCount(t, pool, ctx, h.tenantA, reqID); gates != 0 {
		t.Errorf("PG final accept left gates = %d", gates)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&status); err != nil {
		t.Fatalf("query PG handover status: %v", err)
	}
	if status != HandoverStatusAccepted {
		t.Errorf("PG handover status after accept = %q", status)
	}
}
