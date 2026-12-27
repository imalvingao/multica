package trace

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

type staticContextSource struct {
	refs []ContextRef
	err  error
	asOf time.Time
}

func (s *staticContextSource) ListContextRefs(_ context.Context, _, _ string, asOf time.Time) ([]ContextRef, error) {
	s.asOf = asOf
	return s.refs, s.err
}

func TestContextPackBuildsPermissionPrefilteredRefsAndRelations(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	f.denyUser(f.memberA, collabv1.PermAttachmentRead, f.scopeProjectA())

	// Event-derived references for the task: a visible project event carrying
	// standard ref keys, then a hidden project event whose refs must not leak.
	taskActor := UserActor(f.memberA)
	taskActor.TaskID = f.taskA
	f.appendEvent(EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqA,
		Type:       "demand.requirement.updated",
		Actor:      taskActor,
		OccurredAt: traceBaseTime,
		Refs: map[string]any{
			"task_id":             f.taskA,
			"requirement_id":      f.reqA,
			"solution_version_id": f.solutionA,
			"baseline_id":         f.baselineA,
			"review_id":           f.acceptanceA,
			"handover_id":         f.handoverA,
			"gate_id":             f.gateA,
			"epic_id":             f.epicA,
			"story_id":            f.storyA,
			"evidence":            []any{f.evidenceA},
		},
		Payload: map[string]any{},
	})
	hiddenActor := SystemActor()
	hiddenActor.TaskID = f.taskA
	f.appendEvent(EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectPriv(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqPriv,
		Type:       "demand.requirement.updated",
		Actor:      hiddenActor,
		OccurredAt: traceBaseTime.Add(time.Minute),
		Refs:       map[string]any{"task_id": f.taskA, "requirement_id": f.reqPriv, "solution_id": traceUUID(500)},
		Payload:    map[string]any{},
	})
	// Event for a different task must not contribute refs.
	f.appendEvent(EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   traceUUID(501),
		Type:       "demand.requirement.updated",
		Actor:      SystemActor(),
		OccurredAt: traceBaseTime.Add(2 * time.Minute),
		Refs:       map[string]any{"task_id": traceUUID(502), "requirement_id": traceUUID(501)},
		Payload:    map[string]any{},
	})

	contextSource := &staticContextSource{refs: []ContextRef{
		{Kind: ContextKindRequirementBackground, ID: f.reqA, Scope: f.scopeProjectA(), Title: "Requirement A", Version: "v1"},
		{Kind: ContextKindSolutionVersion, ID: f.solutionA, Scope: f.scopeProjectA(), Title: "Solution A", Version: "v2"},
		{Kind: ContextKindRequirementBackground, ID: f.reqPriv, Scope: f.scopeProjectPriv(), Title: "hidden"},
		// Explicit permission override is honored for pre-filtering.
		{Kind: ContextKindEvidence, ID: traceUUID(503), Scope: f.scopeProjectA(), Permission: collabv1.PermAttachmentRead},
		// Cross-tenant candidate is dropped.
		{Kind: ContextKindRequirementBackground, ID: f.reqB, Scope: f.scopeProjectB(), Title: "other tenant"},
		// Malformed candidates are ignored.
		{Kind: ContextKindRequirementBackground, ID: "not-a-uuid", Scope: f.scopeProjectA()},
		{Kind: "", ID: f.reqA, Scope: f.scopeProjectA()},
	}}
	f.svc.ContextSource = contextSource
	base := traceBaseTime
	// Future visible event for the same task must be excluded when as_of is
	// earlier and only appear when as_of reaches its occurrence time.
	futureRef := traceUUID(504)
	futureActor := SystemActor()
	futureActor.TaskID = f.taskA
	f.appendEvent(EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqA,
		Type:       "demand.requirement.updated",
		Actor:      futureActor,
		OccurredAt: traceBaseTime.Add(3 * time.Minute),
		Refs:       map[string]any{"task_id": f.taskA, "requirement_id": futureRef},
		Payload:    map[string]any{},
	})
	relVisible, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "solution", DstID: f.solutionA,
		Kind: "implemented_by", ValidFrom: base.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("add visible relation: %v", err)
	}
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "requirement", DstID: f.reqPriv,
		Kind: "depends_on", ValidFrom: base.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("add hidden endpoint relation: %v", err)
	}
	expiredTo := base.Add(-1 * time.Hour)
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "baseline", DstID: f.baselineA,
		Kind: "expired_edge", ValidFrom: base.Add(-2 * time.Hour), ValidTo: &expiredTo,
	}); err != nil {
		t.Fatalf("add expired relation: %v", err)
	}
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "gate", DstID: f.gateA,
		Kind: "future_edge", ValidFrom: base.Add(time.Hour),
	}); err != nil {
		t.Fatalf("add future relation: %v", err)
	}
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectPriv(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "gate", DstID: f.gateA,
		Kind: "hidden_scope_edge", ValidFrom: base.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("add hidden scope relation: %v", err)
	}
	relTask, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "task", SrcID: f.taskA, DstKind: "solution", DstID: f.solutionA,
		Kind: "task_context", ValidFrom: base.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("add task relation: %v", err)
	}

	pack, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, base)
	if apiErr != nil {
		t.Fatalf("ContextPack() error = %+v", apiErr)
	}
	if pack.ValidAt != formatTime(base) {
		t.Errorf("valid_at = %q, want %q", pack.ValidAt, formatTime(base))
	}
	if contextSource.asOf != base {
		t.Errorf("ContextSource asOf = %s, want %s", formatTime(contextSource.asOf), formatTime(base))
	}
	if pack.Principal.ActorType != "user" || pack.Principal.ActorID != f.memberA ||
		pack.Principal.UserID != f.memberA || pack.Principal.EffectiveUserID != f.memberA ||
		pack.Principal.TenantID != f.tenantA {
		t.Errorf("principal = %+v", pack.Principal)
	}

	kindsByID := map[string]map[string]bool{}
	for _, ref := range pack.Refs {
		if kindsByID[ref.ID] == nil {
			kindsByID[ref.ID] = map[string]bool{}
		}
		kindsByID[ref.ID][ref.Kind] = true
		if ref.ID == f.reqPriv || ref.ID == f.reqB || ref.ID == traceUUID(501) || ref.ID == traceUUID(503) || ref.ID == futureRef {
			t.Errorf("unauthorized or future ref leaked: %+v", ref)
		}
		if ref.Scope.TenantID != f.tenantA {
			t.Errorf("ref scope tenant = %q, want %q", ref.Scope.TenantID, f.tenantA)
		}
		if ref.Kind == ContextKindRequirementBackground && ref.ID == f.reqA && (ref.Title != "Requirement A" || ref.Version != "v1") {
			t.Errorf("context source metadata lost: %+v", ref)
		}
	}
	wantRefs := map[string][]string{
		f.reqA:        {ContextKindRequirementBackground},
		f.solutionA:   {ContextKindSolutionVersion},
		f.baselineA:   {ContextKindAcceptanceCriteria},
		f.acceptanceA: {ContextKindDecision},
		f.handoverA:   {ContextKindHandover},
		f.gateA:       {ContextKindCheck},
		f.epicA:       {ContextKindEpic},
		f.storyA:      {ContextKindStory},
	}
	for id, kinds := range wantRefs {
		for _, kind := range kinds {
			if !kindsByID[id][kind] {
				t.Errorf("missing ref %s kind %s in %v", id, kind, kindsByID)
			}
		}
	}
	if kindsByID[f.evidenceA][ContextKindEvidence] {
		t.Errorf("evidence ref with denied attachment.read must be pre-filtered: %v", kindsByID[f.evidenceA])
	}

	if len(pack.Relations) != 2 {
		t.Fatalf("relations = %+v, want visible + task relations only", pack.Relations)
	}
	relIDs := map[string]bool{}
	for _, rel := range pack.Relations {
		relIDs[rel.ID] = true
	}
	if !relIDs[relVisible.ID] || !relIDs[relTask.ID] {
		t.Errorf("missing expected relations: %v", relIDs)
	}
	for _, rel := range pack.Relations {
		if rel.Kind == "depends_on" || rel.Kind == "expired_edge" || rel.Kind == "future_edge" || rel.Kind == "hidden_scope_edge" {
			t.Errorf("unexpected relation returned: %+v", rel)
		}
	}

	// as_of before any relation's validity must drop the visible relation.
	early, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, base.Add(-3*time.Hour))
	if apiErr != nil {
		t.Fatalf("ContextPack(early) error = %+v", apiErr)
	}
	for _, rel := range early.Relations {
		if rel.ID == relVisible.ID {
			t.Error("relation not yet valid must be excluded")
		}
	}
	// as_of after the expired relation's valid_to must also exclude it while
	// keeping the open visible relation.
	late, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, base.Add(-30*time.Minute))
	if apiErr != nil {
		t.Fatalf("ContextPack(late) error = %+v", apiErr)
	}
	lateIDs := map[string]bool{}
	for _, rel := range late.Relations {
		lateIDs[rel.ID] = true
	}
	if !lateIDs[relVisible.ID] {
		t.Error("open relation should be valid at later as_of")
	}
	for _, rel := range late.Relations {
		if rel.Kind == "expired_edge" {
			t.Error("expired relation must stay excluded")
		}
	}
	// At as_of >= the future event's occurrence time, its reference appears.
	atFuture, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, base.Add(3*time.Minute))
	if apiErr != nil {
		t.Fatalf("ContextPack(at future) error = %+v", apiErr)
	}
	foundFuture := false
	for _, ref := range atFuture.Refs {
		if ref.ID == futureRef && ref.Kind == ContextKindRequirementBackground {
			foundFuture = true
		}
	}
	if !foundFuture {
		t.Errorf("future event ref missing at its occurrence time: %+v", atFuture.Refs)
	}
	if contextSource.asOf != base.Add(3*time.Minute) {
		t.Errorf("ContextSource asOf = %s, want %s", formatTime(contextSource.asOf), formatTime(base.Add(3*time.Minute)))
	}

	f.denyUser(f.memberA, collabv1.PermContextRead, f.scopeProjectA())
	denied, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, base)
	if apiErr != nil {
		t.Fatalf("ContextPack(denied relations) error = %+v", apiErr)
	}
	if len(denied.Relations) != 0 {
		t.Errorf("relations must be dropped when context.read denied at relation scope: %+v", denied.Relations)
	}
}

func TestContextPackAgentPrincipalAndValidation(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	f.appendEvent(EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceExecution,
		EntityType: "story",
		EntityID:   f.storyA,
		Type:       "delivery.progress.changed",
		Actor:      AgentActor(f.agentA, f.taskA),
		OccurredAt: traceBaseTime,
		Refs:       map[string]any{"task_id": f.taskA, "requirement_id": f.reqA, "story_id": f.storyA},
		Payload:    map[string]any{},
	})
	pack, apiErr := f.svc.ContextPack(ctx, f.idAgentA, f.scopeProjectA(), f.taskA, time.Time{})
	if apiErr != nil {
		t.Fatalf("ContextPack(agent) error = %+v", apiErr)
	}
	if pack.Principal.ActorType != "agent" || pack.Principal.ActorID != f.agentA ||
		pack.Principal.AgentID != f.agentA || pack.Principal.EffectiveUserID != f.memberA ||
		pack.Principal.TaskID != f.taskA || pack.Principal.TenantID != f.tenantA {
		t.Errorf("agent principal = %+v", pack.Principal)
	}
	if pack.ValidAt != formatTime(f.now) {
		t.Errorf("valid_at = %q, want service now %q", pack.ValidAt, formatTime(f.now))
	}
	if _, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), "bad-id", time.Time{}); apiErr == nil || apiErr.Field != "task_id" {
		t.Errorf("invalid task id error = %+v", apiErr)
	}

	f.svc.ContextSource = &staticContextSource{err: context.DeadlineExceeded}
	if _, apiErr := f.svc.ContextPack(ctx, f.idMemberA, f.scopeTenantA(), f.taskA, traceBaseTime); apiErr == nil || apiErr.Code == "" {
		t.Errorf("context source failure must map to internal error, got %+v", apiErr)
	}
}

func TestRelationStoreExplicitWritesAndValidity(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime
	from := base.Add(-time.Hour)
	to := base.Add(time.Hour)
	rel, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA,
		Kind: "implemented_by", ValidFrom: from, ValidTo: &to,
	})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if rel.Rev != 1 || rel.ValidTo == nil || *rel.ValidTo != formatTime(to) {
		t.Errorf("relation = %+v", rel)
	}
	// A closed interval and an open interval for the same edge can coexist;
	// only a second open edge conflicts.
	open, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA,
		Kind: "implemented_by", ValidFrom: from,
	})
	if err != nil {
		t.Fatalf("Add(open) error = %v", err)
	}
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA,
		Kind: "implemented_by", ValidFrom: from,
	}); err != ErrRelationConflict {
		t.Errorf("second open edge error = %v, want ErrRelationConflict", err)
	}

	closed, err := f.relations.Close(ctx, f.tenantA, open.ID, f.adminA, base)
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if closed.Rev != 2 || closed.ValidTo == nil || *closed.ValidTo != formatTime(base) {
		t.Errorf("closed relation = %+v", closed)
	}
	if _, err := f.relations.Close(ctx, f.tenantA, open.ID, f.adminA, base.Add(time.Minute)); err != ErrRelationNotFound {
		t.Errorf("closing a closed relation error = %v, want ErrRelationNotFound", err)
	}
	// Once closed, the same edge kind can be opened again.
	if _, err := f.relations.Add(ctx, RelationInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA,
		SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA,
		Kind: "implemented_by", ValidFrom: base,
	}); err != nil {
		t.Fatalf("Add after close error = %v", err)
	}

	listAt := func(at time.Time) []Relation {
		t.Helper()
		out, err := f.relations.List(ctx, RelationFilter{TenantID: f.tenantA, Scope: ptrScope(f.scopeProjectA()), At: at})
		if err != nil {
			t.Fatalf("List(at=%s) error = %v", at, err)
		}
		return out
	}
	if got := listAt(from); len(got) != 2 {
		t.Fatalf("relations at valid_from = %d, want 2 (rel + closed open edge): %+v", len(got), got)
	}
	atBase := listAt(base)
	if len(atBase) != 2 {
		t.Fatalf("relations at base = %d, want 2 (rel + reopened): %+v", len(atBase), atBase)
	}
	for _, r := range atBase {
		if r.ID == open.ID {
			t.Errorf("relation with valid_to == at must be excluded: %+v", r)
		}
	}
	if got := listAt(to); len(got) != 1 || got[0].ID == rel.ID {
		t.Errorf("relations at valid_to = %+v, want only reopened relation", got)
	}
	afterTo := listAt(to.Add(time.Minute))
	for _, r := range afterTo {
		if r.ID == rel.ID {
			t.Error("relation past valid_to must be excluded")
		}
	}
	validOnly, err := f.relations.List(ctx, RelationFilter{TenantID: f.tenantA, Scope: ptrScope(f.scopeProjectA()), ValidOnly: true})
	if err != nil {
		t.Fatalf("List(validOnly) error = %v", err)
	}
	if len(validOnly) != 1 {
		t.Fatalf("validOnly len=%d, want 1; %+v", len(validOnly), validOnly)
	}
	// Scope and tenant filters never leak.
	if got, _ := f.relations.List(ctx, RelationFilter{TenantID: f.tenantA, Scope: ptrScope(f.scopeProjectPriv())}); len(got) != 0 {
		t.Errorf("project prive scope leaked relations: %+v", got)
	}
	if got, _ := f.relations.List(ctx, RelationFilter{TenantID: f.tenantB}); len(got) != 0 {
		t.Errorf("tenant B leaked relations: %+v", got)
	}

	invalid := []RelationInput{
		{TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA, SrcKind: "requirement", SrcID: f.reqA, DstKind: "requirement", DstID: f.reqA, Kind: "self"},
		{TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA, SrcKind: "requirement", SrcID: "bad", DstKind: "story", DstID: f.storyA, Kind: "k"},
		{TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: "", SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA, Kind: "k"},
		{TenantID: f.tenantA, Scope: f.scopeProjectA(), ActorID: f.adminA, SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA, Kind: "k", ValidFrom: base, ValidTo: &base},
		{TenantID: f.tenantA, Scope: f.scopeProjectB(), ActorID: f.adminA, SrcKind: "requirement", SrcID: f.reqA, DstKind: "story", DstID: f.storyA, Kind: "k"},
	}
	for i, in := range invalid {
		if _, err := f.relations.Add(ctx, in); err == nil {
			t.Errorf("invalid relation case %d accepted", i)
		}
	}
	if _, err := f.relations.Close(ctx, f.tenantA, "bad", f.adminA, base); err == nil {
		t.Error("invalid close id accepted")
	}
}

func TestRelationsAreNotExtractedAutomaticallyFromEvents(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(f.memberA), OccurredAt: traceBaseTime,
		Refs: map[string]any{"requirement_id": f.reqA, "solution_id": f.solutionA},
	})
	f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceExecution,
		EntityType: "solution", EntityID: f.solutionA, Type: "delivery.solution.activated",
		Actor: UserActor(f.memberA), OccurredAt: traceBaseTime.Add(time.Minute),
		Refs: map[string]any{"requirement_id": f.reqA, "solution_id": f.solutionA},
	})
	relations, err := f.relations.List(ctx, RelationFilter{TenantID: f.tenantA})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(relations) != 0 {
		t.Fatalf("events must not auto-create relations: %+v", relations)
	}
}
