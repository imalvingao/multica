package trace

import (
	"context"
	"testing"
	"time"
)

func TestListAuthorizedEventsPrefiltersBeforePagination(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	hidden1 := f.appendEvent(f.eventInput("requirement", f.reqPriv, "demand.requirement.updated", f.scopeProjectPriv(), traceBaseTime.Add(1*time.Minute)))
	visible1 := f.appendEvent(f.eventInput("requirement", f.reqA, "demand.requirement.updated", f.scopeProjectA(), traceBaseTime.Add(2*time.Minute)))
	hidden2 := f.appendEvent(f.eventInput("requirement", f.reqPriv, "demand.requirement.updated", f.scopeProjectPriv(), traceBaseTime.Add(3*time.Minute)))
	visible2 := f.appendEvent(f.eventInput("requirement", f.reqA, "demand.requirement.transitioned", f.scopeProjectA(), traceBaseTime.Add(4*time.Minute)))
	otherTenant := f.appendEvent(f.eventInput("requirement", f.reqB, "demand.requirement.updated", f.scopeProjectB(), traceBaseTime.Add(5*time.Minute)))

	auditBefore := len(f.audit.Entries())
	page1, more, err := f.svc.ListAuthorizedEvents(ctx, f.idMemberA, f.scopeTenantA(), EventFilter{}, "", "", 1)
	if err != nil {
		t.Fatalf("ListAuthorizedEvents() error = %v", err)
	}
	if len(page1) != 1 || page1[0].EventID != visible1.EventID || !more {
		t.Fatalf("page1 = %+v more=%v, want [%s],true", page1, more, visible1.EventID)
	}
	if len(f.audit.Entries()) != auditBefore {
		t.Fatalf("per-item filtering must not append audit noise: before=%d after=%d", auditBefore, len(f.audit.Entries()))
	}
	page2, more, err := f.svc.ListAuthorizedEvents(ctx, f.idMemberA, f.scopeTenantA(), EventFilter{}, page1[0].OccurredAt, page1[0].EventID, 1)
	if err != nil {
		t.Fatalf("ListAuthorizedEvents(page2) error = %v", err)
	}
	if len(page2) != 1 || page2[0].EventID != visible2.EventID || more {
		t.Fatalf("page2 = %+v more=%v, want [%s],false", page2, more, visible2.EventID)
	}

	adminEvents, _, err := f.svc.ListAuthorizedEvents(ctx, f.idAdminA, f.scopeTenantA(), EventFilter{}, "", "", 10)
	if err != nil {
		t.Fatalf("admin ListAuthorizedEvents() error = %v", err)
	}
	if len(adminEvents) != 4 {
		t.Fatalf("admin sees %d events, want 4 tenant A events", len(adminEvents))
	}
	seen := map[string]bool{}
	for _, ev := range adminEvents {
		seen[ev.EventID] = true
	}
	for _, ev := range []EventEnvelope{hidden1, visible1, hidden2, visible2} {
		if !seen[ev.EventID] {
			t.Errorf("admin missing event %s", ev.EventID)
		}
	}
	if seen[otherTenant.EventID] {
		t.Error("admin must not see another tenant's event")
	}

	guestEvents, _, err := f.svc.ListAuthorizedEvents(ctx, f.idGuestA, f.scopeTenantA(), EventFilter{}, "", "", 10)
	if err != nil {
		t.Fatalf("guest ListAuthorizedEvents() error = %v", err)
	}
	if len(guestEvents) != 2 {
		t.Fatalf("guest sees %d events, want 2 authorized project events", len(guestEvents))
	}
	for _, ev := range guestEvents {
		if ev.EventID == hidden1.EventID || ev.EventID == hidden2.EventID {
			t.Errorf("guest received hidden project event %s", ev.EventID)
		}
	}

	restricted, _, err := f.svc.ListAuthorizedEvents(ctx, f.idRestricted, f.scopeTenantA(), EventFilter{}, "", "", 10)
	if err != nil {
		t.Fatalf("restricted ListAuthorizedEvents() error = %v", err)
	}
	if len(restricted) != 0 {
		t.Fatalf("restricted guest sees %d events, want 0", len(restricted))
	}
	platform, _, err := f.svc.ListAuthorizedEvents(ctx, f.idPlatform, f.scopeTenantA(), EventFilter{}, "", "", 10)
	if err != nil {
		t.Fatalf("platform ListAuthorizedEvents() error = %v", err)
	}
	if len(platform) != 0 {
		t.Fatalf("platform admin must not gain event.read: got %d", len(platform))
	}
}

func TestListAuthorizedEventsDenyPolicyWins(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	f.appendEvent(f.eventInput("requirement", f.reqA, "demand.requirement.updated", f.scopeProjectA(), traceBaseTime))
	f.denyUser(f.guestA, "event.read", f.scopeProjectA())
	events, _, err := f.svc.ListAuthorizedEvents(ctx, f.idGuestA, f.scopeTenantA(), EventFilter{}, "", "", 10)
	if err != nil {
		t.Fatalf("ListAuthorizedEvents() error = %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("deny policy must win over guest default: got %d events", len(events))
	}
	exists, err := f.svc.ExistsEventAny(ctx, f.idGuestA, f.scopeTenantA(), EventFilter{})
	if err != nil || exists {
		t.Fatalf("ExistsEventAny() = %v,%v, want false,nil", exists, err)
	}
}

func TestExportAuthorizedEventsAndTruncation(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		f.appendEvent(f.eventInput("requirement", f.reqA, "demand.requirement.updated", f.scopeProjectA(), traceBaseTime.Add(time.Duration(i+1)*time.Minute)))
	}
	f.appendEvent(f.eventInput("requirement", f.reqPriv, "demand.requirement.updated", f.scopeProjectPriv(), traceBaseTime.Add(4*time.Minute)))

	limited, truncated, err := f.svc.ExportAuthorizedEvents(ctx, f.idMemberA, f.scopeTenantA(), EventFilter{}, 2)
	if err != nil {
		t.Fatalf("ExportAuthorizedEvents() error = %v", err)
	}
	if len(limited) != 2 || !truncated {
		t.Fatalf("limited export len=%d truncated=%v, want 2,true", len(limited), truncated)
	}
	all, truncated, err := f.svc.ExportAuthorizedEvents(ctx, f.idMemberA, f.scopeTenantA(), EventFilter{}, 10)
	if err != nil {
		t.Fatalf("ExportAuthorizedEvents() error = %v", err)
	}
	if len(all) != 3 || truncated {
		t.Fatalf("full export len=%d truncated=%v, want 3,false", len(all), truncated)
	}
	adminAll, truncated, err := f.svc.ExportAuthorizedEvents(ctx, f.idAdminA, f.scopeTenantA(), EventFilter{}, 10)
	if err != nil {
		t.Fatalf("admin ExportAuthorizedEvents() error = %v", err)
	}
	if len(adminAll) != 4 || truncated {
		t.Fatalf("admin export len=%d truncated=%v, want 4,false", len(adminAll), truncated)
	}
	filtered, _, err := f.svc.ExportAuthorizedEvents(ctx, f.idAdminA, f.scopeTenantA(), EventFilter{Types: []string{"demand.requirement.transitioned"}}, 10)
	if err != nil {
		t.Fatalf("filtered export error = %v", err)
	}
	if len(filtered) != 0 {
		t.Fatalf("filtered export len=%d, want 0", len(filtered))
	}
}

func TestReadFDMSameTenantAndPermissionsNoWidening(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	demandVisible := f.eventInput("requirement", f.reqA, "demand.requirement.updated", f.scopeProjectA(), traceBaseTime.Add(1*time.Minute))
	demandVisible.Source = SourceDemand
	f.appendEvent(demandVisible)
	execVisible := f.eventInput("story", f.storyA, "delivery.progress.changed", f.scopeProjectA(), traceBaseTime.Add(2*time.Minute))
	execVisible.Source = SourceExecution
	execVisible.Refs = map[string]any{"requirement_id": f.reqA, "story_id": f.storyA}
	f.appendEvent(execVisible)
	hidden := f.eventInput("requirement", f.reqPriv, "demand.requirement.updated", f.scopeProjectPriv(), traceBaseTime.Add(3*time.Minute))
	hidden.Source = SourceDemand
	f.appendEvent(hidden)
	tenantLevel := f.eventInput("requirement", f.reqA, "demand.requirement.transitioned", f.scopeTenantA(), traceBaseTime.Add(4*time.Minute))
	tenantLevel.Source = SourceDemand
	f.appendEvent(tenantLevel)
	otherTenant := f.eventInput("requirement", f.reqB, "demand.requirement.updated", f.scopeProjectB(), traceBaseTime.Add(5*time.Minute))
	otherTenant.Source = SourceExecution
	f.appendEvent(otherTenant)

	result, apiErr := f.svc.ReadFDM(ctx, f.idMemberA, f.scopeProjectA(), EventFilter{}, 100)
	if apiErr != nil {
		t.Fatalf("ReadFDM() error = %+v", apiErr)
	}
	if result.TenantID != f.tenantA || result.Scope != f.scopeProjectA() {
		t.Errorf("result identity = %s %+v", result.TenantID, result.Scope)
	}
	if len(result.Demand) != 1 || len(result.Execution) != 1 {
		t.Fatalf("FDM counts demand=%d execution=%d, want 1,1; result=%+v", len(result.Demand), len(result.Execution), result)
	}
	if result.Demand[0].StreamID != "requirement:"+f.reqA || result.Execution[0].StreamID != "story:"+f.storyA {
		t.Errorf("unexpected FDM events: demand=%+v execution=%+v", result.Demand, result.Execution)
	}
	if result.Counts[SourceDemand] != 1 || result.Counts[SourceExecution] != 1 || len(result.Counts) != 2 {
		t.Errorf("counts = %v", result.Counts)
	}

	tenantResult, apiErr := f.svc.ReadFDM(ctx, f.idMemberA, f.scopeTenantA(), EventFilter{}, 100)
	if apiErr != nil {
		t.Fatalf("ReadFDM(tenant) error = %+v", apiErr)
	}
	if len(tenantResult.Demand) != 2 {
		t.Fatalf("tenant demand len=%d, want 2 (project + tenant events, hidden project filtered)", len(tenantResult.Demand))
	}
	for _, ev := range append(append([]EventEnvelope{}, tenantResult.Demand...), tenantResult.Execution...) {
		if ev.EventID == hidden.EventID {
			t.Error("FDM leaked hidden project event")
		}
		if ev.TenantID != f.tenantA {
			t.Errorf("FDM leaked cross-tenant event %s", ev.EventID)
		}
		if otherTenant.EventID == ev.EventID {
			t.Error("FDM leaked other tenant event")
		}
	}

	if _, apiErr := f.svc.ReadFDM(ctx, f.idMemberA, f.scopeProjectPriv(), EventFilter{}, 100); apiErr == nil {
		t.Error("ReadFDM must authorize collection scope and deny unauthorized project")
	}
	if _, apiErr := f.svc.ReadFDM(ctx, f.idOutsiderB, f.scopeTenantA(), EventFilter{}, 100); apiErr == nil {
		t.Error("ReadFDM must not allow cross-tenant read")
	}
	if _, apiErr := f.svc.ReadFDM(ctx, f.idPlatform, f.scopeTenantA(), EventFilter{}, 100); apiErr == nil {
		t.Error("ReadFDM must not allow platform admin without event.read")
	}
	f.denyUser(f.memberA, "event.read", f.scopeProjectA())
	if _, apiErr := f.svc.ReadFDM(ctx, f.idMemberA, f.scopeProjectA(), EventFilter{}, 100); apiErr == nil {
		t.Error("ReadFDM must deny when event.read is denied")
	}
}
