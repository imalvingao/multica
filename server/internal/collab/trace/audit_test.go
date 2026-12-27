package trace

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func (f *traceFixture) recordAudit(at time.Time, rec collabv1.AuditRecord) {
	rec.OccurredAt = at
	if rec.TenantID == "" {
		rec.TenantID = f.tenantA
	}
	if rec.Category == "" {
		rec.Category = collabv1.AuditCategoryCollab
	}
	if rec.ActorType == "" {
		rec.ActorType = "user"
	}
	if rec.Result == "" {
		rec.Result = "success"
	}
	if rec.Metadata == nil {
		rec.Metadata = map[string]any{}
	}
	f.audit.Record(context.Background(), rec)
}

func TestAuditQueryFiltersScopeOrderingAndPagination(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime
	f.recordAudit(base.Add(1*time.Minute), collabv1.AuditRecord{
		WorkspaceID: f.wsA1, ProjectID: f.projA, Action: "requirement.transition", ActorID: f.memberA,
		TargetType: "requirement", TargetID: f.reqA, RequestID: traceUUID(701),
		Metadata: map[string]any{"from": "draft", "to": "review"},
	})
	f.recordAudit(base.Add(2*time.Minute), collabv1.AuditRecord{
		WorkspaceID: f.wsA1, ProjectID: f.projA, Action: "template.update", ActorID: f.adminA,
		TargetType: "template", TargetID: f.gateA,
	})
	f.recordAudit(base.Add(3*time.Minute), collabv1.AuditRecord{
		WorkspaceID: f.wsA1, ProjectID: f.projPriv, Action: "policy.manage", ActorID: f.adminA,
		TargetType: "policy", TargetID: traceUUID(702),
	})
	f.recordAudit(base.Add(4*time.Minute), collabv1.AuditRecord{
		WorkspaceID: f.wsA1, ProjectID: f.projA, Action: "sync.failed", ActorType: "system",
		TargetType: "sync_event", TargetID: f.reqA, Result: "failure", ReasonCode: "SYNC_UNAVAILABLE",
	})
	f.recordAudit(base.Add(5*time.Minute), collabv1.AuditRecord{
		WorkspaceID: f.wsA1, ProjectID: f.projA, Action: "requirement.read", ActorID: f.memberA,
		TargetType: "requirement", TargetID: f.reqA, Result: "denied", ReasonCode: collabv1.CodeDenied,
		Metadata: map[string]any{"method": "GET"},
	})
	f.recordAudit(base.Add(6*time.Minute), collabv1.AuditRecord{
		TenantID: f.tenantB, WorkspaceID: f.wsB1, ProjectID: f.projB, Action: "requirement.transition",
		ActorID: f.outsiderB, TargetType: "requirement", TargetID: f.reqB,
	})
	// Platform security audit rows have no trusted tenant and must not appear in
	// tenant-scoped queries.
	f.audit.Record(ctx, collabv1.AuditRecord{
		OccurredAt: base.Add(7 * time.Minute), Category: collabv1.AuditCategoryCollabSecurity,
		Action: "collab.identity.resolve", Result: "denied", ReasonCode: "tenant_unresolved",
	})

	actions := func(entries []AuditEntry) []string {
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.Action)
		}
		return out
	}
	list := func(scope collabv1.Scope, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool) {
		t.Helper()
		got, more, err := f.svc.ListAudit(ctx, scope, filter, afterKey, afterID, limit)
		if err != nil {
			t.Fatalf("ListAudit() error = %v", err)
		}
		return got, more
	}

	page1, more := list(f.scopeTenantA(), AuditFilter{}, "", "", 2)
	if !more || len(page1) != 2 || page1[0].Action != "requirement.read" || page1[1].Action != "sync.failed" {
		t.Fatalf("page1 = %v more=%v", actions(page1), more)
	}
	page2, more := list(f.scopeTenantA(), AuditFilter{}, page1[1].OccurredAt, page1[1].ID, 2)
	if !more || len(page2) != 2 || page2[0].Action != "policy.manage" || page2[1].Action != "template.update" {
		t.Fatalf("page2 = %v more=%v", actions(page2), more)
	}
	page3, more := list(f.scopeTenantA(), AuditFilter{}, page2[1].OccurredAt, page2[1].ID, 2)
	if more || len(page3) != 1 || page3[0].Action != "requirement.transition" {
		t.Fatalf("page3 = %v more=%v", actions(page3), more)
	}
	for _, e := range append(append(page1, page2...), page3...) {
		if e.TenantID != f.tenantA {
			t.Errorf("tenant A query leaked tenant %q", e.TenantID)
		}
	}

	projectEntries, _ := list(f.scopeProjectA(), AuditFilter{}, "", "", 20)
	if got := actions(projectEntries); len(got) != 4 {
		t.Fatalf("project A audit = %v, want 4 entries (no projPriv/tenantB)", got)
	}
	for _, e := range projectEntries {
		if e.ProjectID != f.projA || e.WorkspaceID != f.wsA1 {
			t.Errorf("project scope leaked entry %+v", e)
		}
	}
	workspaceEntries, _ := list(f.scopeWorkspaceA(), AuditFilter{}, "", "", 20)
	if len(workspaceEntries) != 5 {
		t.Fatalf("workspace A audit len=%d, want 5", len(workspaceEntries))
	}

	filterCases := []struct {
		name   string
		filter AuditFilter
		want   []string
	}{
		{"action", AuditFilter{Action: "template.update"}, []string{"template.update"}},
		{"action prefix", AuditFilter{ActionPrefix: "requirement."}, []string{"requirement.read", "requirement.transition"}},
		{"actor type", AuditFilter{ActorType: "system"}, []string{"sync.failed"}},
		{"actor id", AuditFilter{ActorID: f.memberA}, []string{"requirement.read", "requirement.transition"}},
		{"target type", AuditFilter{TargetType: "requirement"}, []string{"requirement.read", "requirement.transition"}},
		{"target id", AuditFilter{TargetID: f.reqA}, []string{"requirement.read", "sync.failed", "requirement.transition"}},
		{"result denied", AuditFilter{Result: "denied"}, []string{"requirement.read"}},
		{"reason code", AuditFilter{ReasonCode: collabv1.CodeDenied}, []string{"requirement.read"}},
		{"category security in tenant query", AuditFilter{Category: collabv1.AuditCategoryCollabSecurity}, nil},
		{"from inclusive", AuditFilter{From: base.Add(4 * time.Minute)}, []string{"requirement.read", "sync.failed"}},
		{"to inclusive", AuditFilter{To: base.Add(1 * time.Minute)}, []string{"requirement.transition"}},
		{"window", AuditFilter{From: base.Add(2 * time.Minute), To: base.Add(4 * time.Minute)}, []string{"sync.failed", "policy.manage", "template.update"}},
	}
	for _, tc := range filterCases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := list(f.scopeTenantA(), tc.filter, "", "", 20)
			gotActions := actions(got)
			if len(gotActions) != len(tc.want) {
				t.Fatalf("actions = %v, want %v", gotActions, tc.want)
			}
			set := map[string]bool{}
			for _, a := range gotActions {
				set[a] = true
			}
			for _, a := range tc.want {
				if !set[a] {
					t.Fatalf("actions = %v, missing %q", gotActions, a)
				}
			}
		})
	}

	// Metadata survives recording and querying; request IDs are preserved.
	all, _ := list(f.scopeProjectA(), AuditFilter{Action: "requirement.transition"}, "", "", 10)
	if len(all) != 1 || all[0].Metadata["from"] != "draft" || all[0].Metadata["to"] != "review" || all[0].RequestID != traceUUID(701) {
		t.Errorf("metadata/request id not preserved: %+v", all)
	}
}

func TestAuditExportTruncationAndExportRecord(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		f.recordAudit(traceBaseTime.Add(time.Duration(i+1)*time.Minute), collabv1.AuditRecord{
			WorkspaceID: f.wsA1, ProjectID: f.projA, Action: "requirement.transition",
			ActorID: f.memberA, TargetType: "requirement", TargetID: f.reqA,
		})
	}
	limited, truncated, err := f.svc.ExportAudit(ctx, f.scopeProjectA(), AuditFilter{}, 2)
	if err != nil {
		t.Fatalf("ExportAudit() error = %v", err)
	}
	if len(limited) != 2 || !truncated {
		t.Fatalf("limited export len=%d truncated=%v, want 2,true", len(limited), truncated)
	}
	full, truncated, err := f.svc.ExportAudit(ctx, f.scopeProjectA(), AuditFilter{}, 10)
	if err != nil {
		t.Fatalf("ExportAudit(full) error = %v", err)
	}
	if len(full) != 4 || truncated {
		t.Fatalf("full export len=%d truncated=%v, want 4,false", len(full), truncated)
	}
	if full[0].OccurredAt <= full[len(full)-1].OccurredAt {
		t.Errorf("audit export must be most-recent first: %s ... %s", full[0].OccurredAt, full[len(full)-1].OccurredAt)
	}

	f.svc.RecordAuditExport(ctx, f.idAdminA, f.scopeProjectA(), traceUUID(750))
	found, _, err := f.svc.ListAudit(ctx, f.scopeProjectA(), AuditFilter{Action: string(collabv1.PermAuditExport)}, "", "", 10)
	if err != nil {
		t.Fatalf("ListAudit(audit.export) error = %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("audit.export records = %d, want 1", len(found))
	}
	rec := found[0]
	if rec.Result != "success" || rec.ActorID != f.adminA || rec.ActorType != "user" ||
		rec.RequestID != traceUUID(750) || rec.TargetType != "scope" || rec.TenantID != f.tenantA {
		t.Errorf("audit export record = %+v", rec)
	}
	if rec.Metadata["path"] != collabv1.APIPrefix+"/audit/export" || rec.Metadata["method"] != "GET" {
		t.Errorf("audit export metadata = %+v", rec.Metadata)
	}
	// Without a sink, recording is a safe no-op.
	svc := &Service{}
	svc.RecordAuditExport(ctx, f.idAdminA, f.scopeProjectA(), traceUUID(751))
	if _, _, err := svc.ListAudit(ctx, f.scopeProjectA(), AuditFilter{}, "", "", 10); err == nil {
		t.Error("ListAudit without audit query must error")
	}
}

func TestAuditCoverageChecklist(t *testing.T) {
	classes := []string{"status_transition", "config_change", "permission_change", "sync", "authorization_denial"}
	if len(AuditCoverageManifest) != len(classes) {
		t.Fatalf("manifest len = %d, want %d", len(AuditCoverageManifest), len(classes))
	}
	for i, cls := range classes {
		if AuditCoverageManifest[i].Class != cls {
			t.Errorf("manifest[%d].Class = %q, want %q", i, AuditCoverageManifest[i].Class, cls)
		}
	}
	entries := []AuditEntry{
		{Category: "collab", Action: "requirement.transition", Result: "success"},
		{Category: "collab", Action: "template.update", Result: "success"},
		{Category: "collab", Action: "policy.manage", Result: "success"},
		{Category: "collab", Action: "sync.failed", Result: "failure"},
		{Category: "collab", Action: "requirement.read", Result: "denied"},
		{Category: "other", Action: "other.denied", Result: "denied"},
	}
	results := CheckAuditCoverage(entries)
	byClass := map[string]AuditCoverageResult{}
	for _, res := range results {
		byClass[res.Class] = res
	}
	for _, cls := range classes {
		res, ok := byClass[cls]
		if !ok || !res.Covered || res.Count < 1 {
			t.Errorf("class %s = %+v, want covered", cls, res)
		}
	}
	if byClass["authorization_denial"].Count != 1 {
		t.Errorf("denial coverage must count only collab/collab_security denials: %+v", byClass["authorization_denial"])
	}
	empty := CheckAuditCoverage(nil)
	for _, res := range empty {
		if res.Covered {
			t.Errorf("empty audit must not cover %s", res.Class)
		}
	}
	security := CheckAuditCoverage([]AuditEntry{{Category: "collab_security", Action: "collab.identity.resolve", Result: "denied"}})
	for _, res := range security {
		if res.Class == "authorization_denial" && (!res.Covered || res.Count != 1) {
			t.Errorf("collab_security denial coverage = %+v", res)
		}
		if res.Class != "authorization_denial" && res.Covered {
			t.Errorf("security denial must not cover %s", res.Class)
		}
	}
}

func TestEventCoverageChecklist(t *testing.T) {
	f := newTraceFixture(t)
	events := make([]EventEnvelope, 0, len(EventCoverageManifest))
	for i, req := range EventCoverageManifest {
		if len(req.EventTypes) == 0 {
			t.Fatalf("manifest[%d] has no event types", i)
		}
		ev := f.appendEvent(EventInput{
			TenantID:     f.tenantA,
			Scope:        f.scopeProjectA(),
			Source:       SourceDemand,
			EntityType:   "requirement",
			EntityID:     f.reqA,
			Type:         req.EventTypes[0],
			Actor:        UserActor(f.memberA),
			OccurredAt:   traceBaseTime.Add(time.Duration(i) * time.Minute),
			Refs:         map[string]any{"requirement_id": f.reqA},
			Payload:      map[string]any{"index": i},
			BeforeRefs:   []string{f.reqA},
			AfterRefs:    []string{f.reqA},
			EvidenceRefs: []string{f.evidenceA},
		})
		if missing := MissingEventFields(ev); len(missing) != 0 {
			t.Errorf("%s missing fields %v", req.Class, missing)
		}
		events = append(events, ev)
	}
	results := CheckEventCoverage(events)
	if len(results) != len(EventCoverageManifest) {
		t.Fatalf("results len = %d, want %d", len(results), len(EventCoverageManifest))
	}
	for i, res := range results {
		if !res.Covered || res.Count != 1 || len(res.MissingFields) != 0 {
			t.Errorf("coverage[%s] = %+v, want covered", EventCoverageManifest[i].Class, res)
		}
	}

	broken := events[0]
	broken.Refs = map[string]any{RefKeyEntityID: f.reqA, RefKeyBefore: []any{}, RefKeyAfter: []any{}}
	brokenResults := CheckEventCoverage([]EventEnvelope{broken})
	if brokenResults[0].Covered || len(brokenResults[0].MissingFields) == 0 || brokenResults[0].MissingFields[0] != "refs.evidence" {
		t.Errorf("missing evidence should break coverage: %+v", brokenResults[0])
	}
	if got := MissingEventFields(EventEnvelope{}); len(got) < 8 {
		t.Errorf("empty envelope missing fields = %v", got)
	}
	if got := CheckEventCoverage(nil); len(got) != len(EventCoverageManifest) {
		t.Errorf("nil events coverage len = %d", len(got))
	} else {
		for _, res := range got {
			if res.Covered {
				t.Errorf("nil events must not cover %s", res.Class)
			}
		}
	}
}
