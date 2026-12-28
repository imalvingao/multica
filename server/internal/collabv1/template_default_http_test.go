package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func defaultTemplateNow() time.Time {
	return time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
}

func (h *templateHarness) postDefaultTemplate(t *testing.T, user string, scope Scope, key string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/templates/default", user, jsonBody(map[string]any{"scope": scope}), writeHeaders(key, ""))
}

func templateCreateAuditRecords(records []AuditRecord, targetID string) (success, denied int) {
	for _, rec := range records {
		if rec.Action != "template.create" {
			continue
		}
		if rec.Result == "success" && (targetID == "" || rec.TargetID == targetID) {
			success++
		}
		if rec.Result == "denied" {
			denied++
		}
	}
	return success, denied
}

func TestDefaultWorkflowTemplateHTTPRouteMemory(t *testing.T) {
	h := newTemplateHarness(t)
	h.svc.Now = defaultTemplateNow

	first := h.postDefaultTemplate(t, h.adminA, h.proj1Scope(), "default-first")
	firstData := templateData(t, decodeSuccess(t, first, http.StatusCreated))
	firstID, _ := firstData["id"].(string)
	if !ValidUUID(firstID) || firstData["state"] != TemplateVersionActive || firstData["type"] != DefaultWorkflowTemplateType {
		t.Fatalf("default template first response = %#v", firstData)
	}
	if firstData["version"] != float64(1) || firstData["name"] != DefaultWorkflowTemplateName {
		t.Errorf("default template first version/name = %v/%v", firstData["version"], firstData["name"])
	}
	gates, _ := firstData["gates"].([]any)
	acceptances, _ := firstData["acceptances"].([]any)
	if len(gates) != 4 || len(acceptances) != 2 {
		t.Errorf("default template gates=%d acceptances=%d, want 4/2", len(gates), len(acceptances))
	}

	// Replay of the same idempotency key returns the stored 201 response.
	replay := h.postDefaultTemplate(t, h.adminA, h.proj1Scope(), "default-first")
	replayData := templateData(t, decodeSuccess(t, replay, http.StatusCreated))
	if replayData["id"] != firstID || replayData["rev"] != firstData["rev"] {
		t.Errorf("idempotency replay = %#v, want %q rev %v", replayData["id"], firstID, firstData["rev"])
	}
	// Different idempotency key repeats idempotently with 200 and no new row.
	again := h.postDefaultTemplate(t, h.adminA, h.proj1Scope(), "default-second")
	againData := templateData(t, decodeSuccess(t, again, http.StatusOK))
	if againData["id"] != firstID || againData["rev"] != firstData["rev"] || againData["state"] != TemplateVersionActive {
		t.Errorf("repeat default seed = %#v, want existing %q rev %v", againData, firstID, firstData["rev"])
	}
	active, lerr := h.store.List(context.Background(), h.tenantA, []Scope{h.proj1Scope()}, DefaultWorkflowTemplateType, []string{TemplateVersionActive})
	if lerr != nil {
		t.Fatalf("list active default templates: %+v", lerr)
	}
	if len(active) != 1 || active[0].ID != firstID || active[0].Version != 1 {
		t.Errorf("active default templates = %#v, want one %q v1", active, firstID)
	}
	success, denied := templateCreateAuditRecords(h.audit.Records(), firstID)
	if success != 1 || denied != 0 {
		t.Errorf("template.create audits success=%d denied=%d, want 1/0", success, denied)
	}

	// Exact scope isolation: another project gets its own default template.
	other := h.postDefaultTemplate(t, h.adminA, h.proj2Scope(), "default-proj2")
	otherData := templateData(t, decodeSuccess(t, other, http.StatusCreated))
	otherID, _ := otherData["id"].(string)
	if !ValidUUID(otherID) || otherID == firstID || otherData["scope"].(map[string]any)["project_id"] != h.projA2 {
		t.Errorf("project 2 default template = %#v, want distinct active template", otherData)
	}

	// Existing active template in the exact scope is honored and untouched.
	h2 := newTemplateHarness(t)
	h2.svc.Now = defaultTemplateNow
	customDraft := h2.createViaHTTP(t, h2.adminA, h2.proj1Scope(), "requirement", "Custom requirement workflow", requirementWorkflowConfig())
	customID := customDraft["id"].(string)
	customRev := int64(customDraft["rev"].(float64))
	customActive := h2.activateViaHTTP(t, h2.adminA, customID, customRev)
	customRev = int64(customActive["rev"].(float64))
	h2.audit.Reset()
	honored := h2.postDefaultTemplate(t, h2.adminA, h2.proj1Scope(), "default-honored")
	honoredData := templateData(t, decodeSuccess(t, honored, http.StatusOK))
	if honoredData["id"] != customID || honoredData["rev"] != float64(customRev) {
		t.Errorf("default seed overrode existing active template: %#v, want %q rev %d", honoredData, customID, customRev)
	}
	honoredGates, _ := honoredData["gates"].([]any)
	if len(honoredGates) != 0 {
		t.Errorf("honored existing template gates = %d, want 0 (custom config)", len(honoredGates))
	}
	if success, _ := templateCreateAuditRecords(h2.audit.Records(), ""); success != 0 {
		t.Errorf("honoring existing active emitted %d template.create success audits, want 0", success)
	}
}

func TestDefaultWorkflowTemplateHTTPRouteUnauthorized(t *testing.T) {
	h := newTemplateHarness(t)
	h.svc.Now = defaultTemplateNow
	for _, user := range []string{h.memberA, h.guestA} {
		rec := h.postDefaultTemplate(t, user, h.proj1Scope(), "default-denied-"+user)
		assertError(t, rec, http.StatusForbidden, CodeDenied)
	}
	active, lerr := h.store.List(context.Background(), h.tenantA, []Scope{h.proj1Scope()}, DefaultWorkflowTemplateType, nil)
	if lerr != nil {
		t.Fatalf("list templates after unauthorized seed: %+v", lerr)
	}
	if len(active) != 0 {
		t.Errorf("unauthorized default seed persisted templates: %#v", active)
	}
	success, denied := templateCreateAuditRecords(h.audit.Records(), "")
	if success != 0 {
		t.Errorf("unauthorized default seed emitted %d success audits, want 0", success)
	}
	if denied < 2 {
		t.Errorf("unauthorized default seed denied audits = %d, want at least 2", denied)
	}
}

func TestDefaultWorkflowTemplateHTTPRouteConcurrentMemory(t *testing.T) {
	h := newTemplateHarness(t)
	h.svc.Now = defaultTemplateNow
	const workers = 8
	body := jsonBody(map[string]any{"scope": h.proj1Scope()})
	start := make(chan struct{})
	recs := make([]*httptest.ResponseRecorder, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			recs[i] = h.do(http.MethodPost, APIPrefix+"/templates/default", h.adminA, body, writeHeaders(fmt.Sprintf("conc-default-%d", i), ""))
		}(i)
	}
	close(start)
	wg.Wait()

	created := 0
	var id string
	var rev float64
	for i, rec := range recs {
		if rec.Code == http.StatusCreated {
			created++
		} else if rec.Code != http.StatusOK {
			t.Fatalf("concurrent call %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
		data := templateData(t, decodeSuccess(t, rec, rec.Code))
		if id == "" {
			id = data["id"].(string)
			rev = data["rev"].(float64)
		} else if data["id"] != id || data["rev"] != rev {
			t.Errorf("concurrent call %d returned id=%v rev=%v, want %q/%v body=%s", i, data["id"], data["rev"], id, rev, rec.Body.String())
		}
		if data["state"] != TemplateVersionActive {
			t.Errorf("concurrent call %d state=%v, want active", i, data["state"])
		}
	}
	if created != 1 {
		t.Errorf("concurrent default seed created=%d 201 responses, want 1", created)
	}
	active, lerr := h.store.List(context.Background(), h.tenantA, []Scope{h.proj1Scope()}, DefaultWorkflowTemplateType, []string{TemplateVersionActive})
	if lerr != nil {
		t.Fatalf("list active templates after concurrent seed: %+v", lerr)
	}
	if len(active) != 1 || active[0].ID != id {
		t.Errorf("active templates after concurrent seed = %#v, want exactly one %q", active, id)
	}
	success, denied := templateCreateAuditRecords(h.audit.Records(), id)
	if success != 1 || denied != 0 {
		t.Errorf("concurrent template.create audits success=%d denied=%d, want 1/0", success, denied)
	}
}

func TestDefaultWorkflowTemplateHTTPRoutePostgres(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	pgStore := NewPGTemplateStoreWithTx(pool, pool)
	h := newTemplateHarness(t)
	h.svc.Now = defaultTemplateNow
	h.svc.Store = pgStore

	const workers = 8
	body := jsonBody(map[string]any{"scope": h.proj1Scope()})
	start := make(chan struct{})
	recs := make([]*httptest.ResponseRecorder, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			recs[i] = h.do(http.MethodPost, APIPrefix+"/templates/default", h.adminA, body, writeHeaders(fmt.Sprintf("pg-conc-default-%d", i), ""))
		}(i)
	}
	close(start)
	wg.Wait()

	created := 0
	var id string
	var rev float64
	for i, rec := range recs {
		if rec.Code == http.StatusCreated {
			created++
		} else if rec.Code != http.StatusOK {
			t.Fatalf("PG concurrent call %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
		data := templateData(t, decodeSuccess(t, rec, rec.Code))
		if id == "" {
			id = data["id"].(string)
			rev = data["rev"].(float64)
		} else if data["id"] != id || data["rev"] != rev {
			t.Errorf("PG concurrent call %d returned id=%v rev=%v, want %q/%v body=%s", i, data["id"], data["rev"], id, rev, rec.Body.String())
		}
	}
	if created != 1 {
		t.Errorf("PG concurrent default seed created=%d 201 responses, want 1", created)
	}
	var activeCount int
	var activeID, activeState string
	var activeVersion, activeRev int64
	if err := pool.QueryRow(ctx, `SELECT count(*), COALESCE(min(id::text), ''), COALESCE(min(state), ''), COALESCE(min(version), 0), COALESCE(min(rev), 0)
		FROM collab.template WHERE tenant_id = $1::uuid AND scope_kind = 'project' AND scope_key = $2::uuid
		AND type = $3::text AND state = $4::text`,
		h.tenantA, h.projA1, DefaultWorkflowTemplateType, TemplateVersionActive).Scan(&activeCount, &activeID, &activeState, &activeVersion, &activeRev); err != nil {
		t.Fatalf("query active PG default template: %v", err)
	}
	if activeCount != 1 || activeID != id || activeState != TemplateVersionActive || activeVersion != 1 || activeRev != 2 {
		t.Errorf("PG active default template count=%d id=%q state=%q version=%d rev=%d, want 1/%q/active/1/2", activeCount, activeID, activeState, activeVersion, activeRev, id)
	}
	var totalCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.template WHERE tenant_id = $1::uuid AND scope_key = $2::uuid AND type = $3::text`,
		h.tenantA, h.projA1, DefaultWorkflowTemplateType).Scan(&totalCount); err != nil {
		t.Fatalf("count PG default template versions: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("PG default template rows = %d, want 1 active row only", totalCount)
	}
	success, denied := templateCreateAuditRecords(h.audit.Records(), id)
	if success != 1 || denied != 0 {
		t.Errorf("PG concurrent template.create audits success=%d denied=%d, want 1/0", success, denied)
	}

	// Repeat with a new idempotency key returns 200 and does not add rows.
	again := h.postDefaultTemplate(t, h.adminA, h.proj1Scope(), "pg-default-repeat")
	againData := templateData(t, decodeSuccess(t, again, http.StatusOK))
	if againData["id"] != id || againData["rev"] != rev {
		t.Errorf("PG repeat default seed = %#v, want id=%q rev=%v", againData, id, rev)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.template WHERE tenant_id = $1::uuid AND scope_key = $2::uuid AND type = $3::text`,
		h.tenantA, h.projA1, DefaultWorkflowTemplateType).Scan(&totalCount); err != nil {
		t.Fatalf("count PG default template rows after repeat: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("PG default template rows after repeat = %d, want 1", totalCount)
	}

	// Unauthorized caller is denied without writing rows or success audits.
	deniedRec := h.postDefaultTemplate(t, h.memberA, h.proj1Scope(), "pg-default-denied")
	assertError(t, deniedRec, http.StatusForbidden, CodeDenied)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.template WHERE tenant_id = $1::uuid AND scope_key = $2::uuid AND type = $3::text`,
		h.tenantA, h.projA1, DefaultWorkflowTemplateType).Scan(&totalCount); err != nil {
		t.Fatalf("count PG default template rows after denied call: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("PG default template rows after unauthorized call = %d, want 1", totalCount)
	}
	success, denied = templateCreateAuditRecords(h.audit.Records(), id)
	if success != 1 || denied != 1 {
		t.Errorf("PG template.create audits after unauthorized call success=%d denied=%d, want 1/1", success, denied)
	}
}
