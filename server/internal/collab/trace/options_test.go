package trace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

type fakeOptionLabels struct {
	labels map[string]OptionLabel
	calls  []string
}

func (f *fakeOptionLabels) ResolveOptionLabels(_ context.Context, _ collabv1.Identity, _ collabv1.Scope, kind string, ids []string) (map[string]OptionLabel, error) {
	f.calls = append(f.calls, kind+":"+strings.Join(ids, ","))
	out := map[string]OptionLabel{}
	for _, id := range ids {
		if label, ok := f.labels[kind+"|"+id]; ok {
			out[id] = label
		}
	}
	return out, nil
}

func decodeOptionItems(t *testing.T, rec *httptest.ResponseRecorder) (listEnvelope, []OptionItem) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var env listEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("options body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if env.TraceID == "" {
		t.Errorf("options response missing trace_id: %s", rec.Body.String())
	}
	items := make([]OptionItem, 0, len(env.Items))
	for _, raw := range env.Items {
		var item OptionItem
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatalf("option item is not JSON: %v raw=%s", err, raw)
		}
		items = append(items, item)
	}
	return env, items
}

func optionKeySet(items []OptionItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Kind+":"+item.ID)
	}
	sort.Strings(out)
	return out
}

func TestEventOptionsEntityAndActor(t *testing.T) {
	h := newHTTPHarness(t)
	h.seedHTTPEvents()
	// Duplicate event on the same requirement stream must be deduplicated and
	// keep the earliest event metadata.
	h.appendEvent(EventInput{
		EventID: traceUUID(2101), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime.Add(6 * time.Minute),
		Refs:    map[string]any{"requirement_id": h.reqA},
		Payload: map[string]any{},
	})
	base := "/api/collab/v1/events/options"

	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity", nil, nil), http.StatusUnauthorized, collabv1.CodeUnauthenticated)
	assertHTTPError(t, h.do(http.MethodGet, base, httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&entity_type=bogus", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor&entity_type=requirement", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor&actor_type=robot", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&q="+url.QueryEscape(strings.Repeat("e", 129)), httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&actor_type=robot", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&limit=0", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity", httpHuman(h.restrictedA), nil), http.StatusForbidden, collabv1.CodeDenied)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&tenant_id="+h.tenantB, httpHuman(h.memberA), nil), http.StatusNotFound, collabv1.CodeNotFound)

	// Member entity options only include readable entities; private project
	// and foreign tenant entities stay hidden.
	_, items := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity", httpHuman(h.memberA), nil))
	want := []string{"requirement:" + h.reqA, "story:" + h.storyA}
	if got := optionKeySet(items); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("member entity options = %v, want %v", got, want)
	}
	for _, item := range items {
		if item.Kind == "requirement" && item.ID == h.reqA {
			if !strings.Contains(item.Hint, "demand.requirement.updated") || !strings.Contains(item.Hint, formatTime(traceBaseTime.Add(time.Minute))) {
				t.Errorf("deduped requirement hint = %q", item.Hint)
			}
		}
		if item.Label == "" || item.Hint == "" {
			t.Errorf("option missing label/hint: %+v", item)
		}
	}

	// Admin additionally sees the private project entity.
	_, adminItems := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity", httpHuman(h.adminA), nil))
	wantAdmin := []string{"requirement:" + h.reqA, "requirement:" + h.reqPriv, "story:" + h.storyA}
	if got := optionKeySet(adminItems); strings.Join(got, ",") != strings.Join(wantAdmin, ",") {
		t.Fatalf("admin entity options = %v, want %v", got, wantAdmin)
	}

	// entity_type narrows the candidate set.
	_, storyOnly := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&entity_type=story", httpHuman(h.memberA), nil))
	if got := optionKeySet(storyOnly); len(got) != 1 || got[0] != "story:"+h.storyA {
		t.Fatalf("entity_type=story options = %v", got)
	}
	// actor_type narrows entities by event actor type.
	_, agentEntities := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&actor_type=agent", httpHuman(h.memberA), nil))
	if got := optionKeySet(agentEntities); len(got) != 1 || got[0] != "story:"+h.storyA {
		t.Fatalf("entity actor_type=agent options = %v", got)
	}

	// Actor options deduplicate by actor type and id; system actors have no ID.
	_, actorItems := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor", httpHuman(h.memberA), nil))
	wantActors := []string{"agent:" + h.agentA, "user:" + h.memberA}
	if got := optionKeySet(actorItems); strings.Join(got, ",") != strings.Join(wantActors, ",") {
		t.Fatalf("member actor options = %v, want %v", got, wantActors)
	}
	_, systemActors := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&actor_type=system", httpHuman(h.memberA), nil))
	if len(systemActors) != 0 {
		t.Fatalf("system actor options = %v, want empty", systemActors)
	}
	_, userActors := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&actor_type=user", httpHuman(h.adminA), nil))
	wantUsers := []string{"user:" + h.adminA, "user:" + h.memberA}
	if got := optionKeySet(userActors); strings.Join(got, ",") != strings.Join(wantUsers, ",") {
		t.Fatalf("admin user options = %v, want %v", got, wantUsers)
	}

	// Exact UUID search only matches that id.
	_, exact := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&q="+h.reqA, httpHuman(h.memberA), nil))
	if got := optionKeySet(exact); len(got) != 1 || got[0] != "requirement:"+h.reqA {
		t.Fatalf("entity exact uuid options = %v", got)
	}
	// Hidden exact id returns an empty list, not an error.
	_, hidden := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&q="+h.reqPriv, httpHuman(h.memberA), nil))
	if len(hidden) != 0 {
		t.Fatalf("hidden entity exact search leaked: %v", hidden)
	}

	// Pagination over the deduped set with cursor fingerprint binding.
	first := h.do(http.MethodGet, base+"?field=entity&limit=1", httpHuman(h.memberA), nil)
	env1, page1 := decodeOptionItems(t, first)
	if len(page1) != 1 || env1.NextCursor == "" {
		t.Fatalf("entity page1 = %+v cursor=%q", page1, env1.NextCursor)
	}
	env2, page2 := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&limit=1&cursor="+url.QueryEscape(env1.NextCursor), httpHuman(h.memberA), nil))
	if len(page2) != 1 || page2[0].Kind+":"+page2[0].ID == page1[0].Kind+":"+page1[0].ID {
		t.Fatalf("entity page2 = %+v", page2)
	}
	if env2.NextCursor != "" {
		t.Fatalf("entity page2 cursor = %q, want empty", env2.NextCursor)
	}
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity&q=story&limit=1&cursor="+url.QueryEscape(env1.NextCursor), httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)

	// Labels come from the resolver only for readable ids; unknown ids fall
	// back to metadata.
	fake := &fakeOptionLabels{labels: map[string]OptionLabel{
		"entity:requirement|" + h.reqA: {Label: "Audit export requirement", Hint: "requirement draft"},
		"actor:user|" + h.memberA:      {Label: "Member Alice", Hint: "user"},
	}}
	h.svc.OptionLabels = fake
	_, labeledEntities := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=entity&entity_type=requirement", httpHuman(h.memberA), nil))
	if len(labeledEntities) != 1 || labeledEntities[0].Label != "Audit export requirement" || labeledEntities[0].Hint != "requirement draft" {
		t.Fatalf("labeled entity = %+v", labeledEntities)
	}
	_, labeledActors := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&actor_type=user", httpHuman(h.memberA), nil))
	if len(labeledActors) != 1 || labeledActors[0].Label != "Member Alice" {
		t.Fatalf("labeled actor = %+v", labeledActors)
	}
}

func TestAuditOptionsActor(t *testing.T) {
	h := newHTTPHarness(t)
	record := func(tenant, ws, proj, actorType, actorID, action string) {
		h.audit.Record(context.Background(), collabv1.AuditRecord{
			TenantID: tenant, WorkspaceID: ws, ProjectID: proj,
			Category: "collab", Action: action, ActorType: actorType, ActorID: actorID,
			TargetType: "requirement", TargetID: h.reqA, Result: "allowed",
		})
	}
	record(h.tenantA, h.wsA1, h.projA, "user", h.memberA, "requirement.read")
	record(h.tenantA, h.wsA1, h.projA, "user", h.adminA, "requirement.update")
	record(h.tenantA, h.wsA1, h.projA, "agent", h.agentA, "requirement.read")
	record(h.tenantA, h.wsA1, h.projPriv, "user", h.adminA, "requirement.read")
	record(h.tenantA, h.wsA1, h.projA, "system", "", "requirement.sync")
	record(h.tenantB, h.wsB1, h.projB, "user", h.outsiderB, "requirement.read")

	base := "/api/collab/v1/audit/options"
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor", nil, nil), http.StatusUnauthorized, collabv1.CodeUnauthenticated)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor", httpHuman(h.memberA), nil), http.StatusForbidden, collabv1.CodeDenied)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=entity", httpHuman(h.adminA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor&actor_type=robot", httpHuman(h.adminA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor&q="+url.QueryEscape(strings.Repeat("a", 129)), httpHuman(h.adminA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?field=actor&limit=0", httpHuman(h.adminA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)

	_, items := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor", httpHuman(h.adminA), nil))
	want := []string{"agent:" + h.agentA, "user:" + h.adminA, "user:" + h.memberA}
	if got := optionKeySet(items); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit actor options = %v, want %v", got, want)
	}
	// Foreign tenant actor and system actor are excluded.
	for _, item := range items {
		if item.ID == h.outsiderB || item.Kind == "system" {
			t.Fatalf("audit options leaked actor: %+v", item)
		}
	}

	// Exact UUID filter.
	_, exact := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&q="+h.memberA, httpHuman(h.adminA), nil))
	if got := optionKeySet(exact); len(got) != 1 || got[0] != "user:"+h.memberA {
		t.Fatalf("audit exact actor options = %v", got)
	}
	// actor_type narrows.
	_, agents := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&actor_type=agent", httpHuman(h.adminA), nil))
	if got := optionKeySet(agents); len(got) != 1 || got[0] != "agent:"+h.agentA {
		t.Fatalf("audit agent options = %v", got)
	}
	// Pagination across the deduped actors.
	env1, page1 := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&limit=1", httpHuman(h.adminA), nil))
	if len(page1) != 1 || env1.NextCursor == "" {
		t.Fatalf("audit page1 = %+v cursor=%q", page1, env1.NextCursor)
	}
	env2, page2 := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&limit=1&cursor="+url.QueryEscape(env1.NextCursor), httpHuman(h.adminA), nil))
	if len(page2) != 1 || env2.NextCursor == "" {
		t.Fatalf("audit page2 = %+v cursor=%q", page2, env2.NextCursor)
	}
	_, page3 := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&limit=1&cursor="+url.QueryEscape(env2.NextCursor), httpHuman(h.adminA), nil))
	if len(page3) != 1 {
		t.Fatalf("audit page3 = %+v", page3)
	}
	// Resolver labels are used when present.
	fake := &fakeOptionLabels{labels: map[string]OptionLabel{
		"actor:user|" + h.memberA: {Label: "Member Alice", Hint: "user"},
	}}
	h.svc.OptionLabels = fake
	_, labeled := decodeOptionItems(t, h.do(http.MethodGet, base+"?field=actor&actor_type=user&q="+h.memberA, httpHuman(h.adminA), nil))
	if len(labeled) != 1 || labeled[0].Label != "Member Alice" {
		t.Fatalf("labeled audit actor = %+v", labeled)
	}
}

func TestContextOptionsVisibilityAndCutoff(t *testing.T) {
	h := newHTTPHarness(t)
	h.now = traceBaseTime.Add(20 * time.Minute)
	taskHidden := uuid.NewString()
	taskC := uuid.NewString()
	// Visible task A discovered through the actor binding and a requirement ref.
	h.appendEvent(EventInput{
		EventID: traceUUID(2301), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceExecution,
		EntityType: "story", EntityID: h.storyA, Type: "delivery.progress.changed",
		Actor: AgentActor(h.agentA, h.taskA), OccurredAt: traceBaseTime,
		Refs:    map[string]any{"task_id": h.taskA, "requirement_id": h.reqA},
		Payload: map[string]any{"task_id": h.taskA},
	})
	// Visible task B discovered only through refs.
	taskB := uuid.NewString()
	h.appendEvent(EventInput{
		EventID: traceUUID(2303), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime.Add(2 * time.Minute),
		Refs:    map[string]any{"task_id": taskB, "requirement_id": h.reqA},
		Payload: map[string]any{},
	})
	// Hidden private project task.
	h.appendEvent(EventInput{
		EventID: traceUUID(2304), TenantID: h.tenantA, Scope: h.scopeProjectPriv(), Source: SourceExecution,
		EntityType: "story", EntityID: h.storyA, Type: "delivery.progress.changed",
		Actor: AgentActor(h.agentA, taskHidden), OccurredAt: traceBaseTime.Add(3 * time.Minute),
		Refs:    map[string]any{"task_id": taskHidden, "requirement_id": h.reqPriv},
		Payload: map[string]any{"task_id": taskHidden},
	})
	// Later task used for the as_of cutoff.
	h.appendEvent(EventInput{
		EventID: traceUUID(2305), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime.Add(10 * time.Minute),
		Refs:    map[string]any{"task_id": taskC, "requirement_id": h.reqA},
		Payload: map[string]any{},
	})
	// A visible run event carrying only task_id has no supported context ref,
	// so its task must not be offered even though the event is visible.
	taskNoContext := uuid.NewString()
	h.appendEvent(EventInput{
		EventID: traceUUID(2306), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceExecution,
		EntityType: "run", EntityID: uuid.NewString(), Type: "run.started",
		Actor: AgentActor(h.agentA, taskNoContext), OccurredAt: traceBaseTime.Add(4 * time.Minute),
		Refs:    map[string]any{"task_id": taskNoContext},
		Payload: map[string]any{},
	})
	// Future task: excluded by default (as_of defaults to the service clock).
	taskFuture := uuid.NewString()
	h.appendEvent(EventInput{
		EventID: traceUUID(2307), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime.Add(40 * time.Minute),
		Refs:    map[string]any{"task_id": taskFuture, "requirement_id": h.reqA},
		Payload: map[string]any{},
	})
	base := "/api/collab/v1/context/options"

	assertHTTPError(t, h.do(http.MethodGet, base, nil, nil), http.StatusUnauthorized, collabv1.CodeUnauthenticated)
	assertHTTPError(t, h.do(http.MethodGet, base+"?as_of=not-a-time", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?q="+url.QueryEscape(strings.Repeat("c", 129)), httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?limit=0", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)

	_, memberItems := decodeOptionItems(t, h.do(http.MethodGet, base, httpHuman(h.memberA), nil))
	want := []string{
		"task:" + sortThree(h.taskA, taskB, taskC)[0],
		"task:" + sortThree(h.taskA, taskB, taskC)[1],
		"task:" + sortThree(h.taskA, taskB, taskC)[2],
	}
	if got := optionKeySet(memberItems); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("member context options = %v, want %v", got, want)
	}
	for _, item := range memberItems {
		if item.ID == taskHidden {
			t.Fatalf("context options leaked hidden task: %+v", item)
		}
		if item.Label == "" || item.Hint == "" {
			t.Errorf("context option missing label/hint: %+v", item)
		}
	}

	// Exact hidden task UUID yields an empty list and does not reveal existence.
	_, hidden := decodeOptionItems(t, h.do(http.MethodGet, base+"?q="+taskHidden, httpHuman(h.memberA), nil))
	if len(hidden) != 0 {
		t.Fatalf("hidden context task leaked via q: %v", hidden)
	}
	// A task with only task_id (no supported refs) is absent from both the
	// list and exact-UUID lookup.
	_, noContext := decodeOptionItems(t, h.do(http.MethodGet, base+"?q="+taskNoContext, httpHuman(h.memberA), nil))
	if len(noContext) != 0 {
		t.Fatalf("task without visible context association leaked: %v", noContext)
	}
	for _, item := range memberItems {
		if item.ID == taskNoContext {
			t.Fatalf("task without visible context association listed: %+v", item)
		}
	}
	// Events after the default service clock are excluded without an explicit
	// as_of, and both list and exact q stay empty for the future task.
	_, future := decodeOptionItems(t, h.do(http.MethodGet, base+"?q="+taskFuture, httpHuman(h.memberA), nil))
	if len(future) != 0 {
		t.Fatalf("future task leaked without as_of: %v", future)
	}
	futureCutoff := formatTime(traceBaseTime.Add(60 * time.Minute))
	_, withFuture := decodeOptionItems(t, h.do(http.MethodGet, base+"?q="+taskFuture+"&as_of="+url.QueryEscape(futureCutoff), httpHuman(h.memberA), nil))
	if len(withFuture) != 1 || withFuture[0].ID != taskFuture {
		t.Fatalf("future task under explicit as_of = %v", withFuture)
	}

	// as_of cuts off later events/tasks.
	cutoff := formatTime(traceBaseTime.Add(5 * time.Minute))
	_, cutoffItems := decodeOptionItems(t, h.do(http.MethodGet, base+"?as_of="+url.QueryEscape(cutoff), httpHuman(h.memberA), nil))
	for _, item := range cutoffItems {
		if item.ID == taskC || item.ID == taskFuture || item.ID == taskNoContext {
			t.Fatalf("as_of cutoff included later/unqualified task: %+v", item)
		}
	}
	if len(cutoffItems) != 2 {
		t.Fatalf("as_of cutoff items = %+v, want 2", cutoffItems)
	}

	// Admin can see the private project task as well.
	_, adminItems := decodeOptionItems(t, h.do(http.MethodGet, base, httpHuman(h.adminA), nil))
	foundHidden := false
	for _, item := range adminItems {
		if item.ID == taskHidden {
			foundHidden = true
		}
	}
	if !foundHidden {
		t.Fatalf("admin context options missing visible private task: %+v", adminItems)
	}

	// Label resolver supplies visible association titles.
	fake := &fakeOptionLabels{labels: map[string]OptionLabel{
		"context_ref:requirement|" + h.reqA: {Label: "Audit export requirement"},
	}}
	h.svc.OptionLabels = fake
	_, labeled := decodeOptionItems(t, h.do(http.MethodGet, base, httpHuman(h.memberA), nil))
	for _, item := range labeled {
		if item.ID == h.taskA || item.ID == taskB || item.ID == taskC {
			if item.Label != "Audit export requirement" {
				t.Fatalf("labeled context option = %+v", item)
			}
		}
	}

	// Pagination with q and cursor binding.
	env1, page1 := decodeOptionItems(t, h.do(http.MethodGet, base+"?limit=1", httpHuman(h.memberA), nil))
	if len(page1) != 1 || env1.NextCursor == "" {
		t.Fatalf("context page1 = %+v cursor=%q", page1, env1.NextCursor)
	}
	env2, page2 := decodeOptionItems(t, h.do(http.MethodGet, base+"?limit=1&cursor="+url.QueryEscape(env1.NextCursor), httpHuman(h.memberA), nil))
	if len(page2) != 1 || env2.NextCursor == "" || page2[0].ID == page1[0].ID {
		t.Fatalf("context page2 = %+v cursor=%q", page2, env2.NextCursor)
	}
	env3, page3 := decodeOptionItems(t, h.do(http.MethodGet, base+"?limit=1&cursor="+url.QueryEscape(env2.NextCursor), httpHuman(h.memberA), nil))
	if len(page3) != 1 || env3.NextCursor != "" || page3[0].ID == page1[0].ID || page3[0].ID == page2[0].ID {
		t.Fatalf("context page3 = %+v cursor=%q", page3, env3.NextCursor)
	}
	assertHTTPError(t, h.do(http.MethodGet, base+"?q=audit&limit=1&cursor="+url.QueryEscape(env1.NextCursor), httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
}

type mapContextSource struct {
	refs  map[string][]ContextRef
	calls []string
	asOf  time.Time
}

func (s *mapContextSource) ListContextRefs(_ context.Context, _, taskID string, asOf time.Time) ([]ContextRef, error) {
	s.calls = append(s.calls, taskID)
	s.asOf = asOf
	return s.refs[taskID], nil
}

func TestContextOptionsRequiresAuthorizedAssociation(t *testing.T) {
	h := newHTTPHarness(t)
	taskDenied := uuid.NewString()
	taskSourceAllowed := uuid.NewString()
	taskSourceDenied := uuid.NewString()
	// Visible events with task_id but refs the caller cannot read must not
	// qualify the task.
	h.appendEvent(EventInput{
		EventID: traceUUID(2401), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime,
		Refs:    map[string]any{"task_id": taskDenied, "requirement_id": h.reqA},
		Payload: map[string]any{},
	})
	// Visible events carrying only task_id are qualified by a visible
	// ContextSource association when one exists.
	h.appendEvent(EventInput{
		EventID: traceUUID(2402), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceExecution,
		EntityType: "run", EntityID: uuid.NewString(), Type: "run.started",
		Actor: AgentActor(h.agentA, taskSourceAllowed), OccurredAt: traceBaseTime.Add(time.Minute),
		Refs:    map[string]any{"task_id": taskSourceAllowed},
		Payload: map[string]any{},
	})
	h.appendEvent(EventInput{
		EventID: traceUUID(2403), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceExecution,
		EntityType: "run", EntityID: uuid.NewString(), Type: "run.started",
		Actor: AgentActor(h.agentA, taskSourceDenied), OccurredAt: traceBaseTime.Add(2 * time.Minute),
		Refs:    map[string]any{"task_id": taskSourceDenied},
		Payload: map[string]any{},
	})
	h.denyUser(h.memberA, collabv1.PermRequirementRead, h.scopeProjectA())
	source := &mapContextSource{refs: map[string][]ContextRef{
		taskSourceAllowed: {{Kind: ContextKindSolutionVersion, ID: h.solutionA, Scope: h.scopeProjectA(), Version: "v1"}},
		taskSourceDenied:  {{Kind: ContextKindRequirementBackground, ID: h.reqA, Scope: h.scopeProjectA()}},
	}}
	h.svc.ContextSource = source
	h.now = traceBaseTime.Add(10 * time.Minute)
	base := "/api/collab/v1/context/options"

	_, items := decodeOptionItems(t, h.do(http.MethodGet, base, httpHuman(h.memberA), nil))
	want := []string{"task:" + taskSourceAllowed}
	if got := optionKeySet(items); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("context options = %v, want %v", got, want)
	}
	if !source.asOf.Equal(h.now) {
		t.Fatalf("ContextSource as_of = %s, want default service now %s", source.asOf, h.now)
	}
	for _, denied := range []string{taskDenied, taskSourceDenied} {
		_, exact := decodeOptionItems(t, h.do(http.MethodGet, base+"?q="+denied, httpHuman(h.memberA), nil))
		if len(exact) != 0 {
			t.Fatalf("task without authorized association leaked: %v", exact)
		}
	}
}

func TestAuditOptionsLargeCandidateSetCrossPage(t *testing.T) {
	h := newHTTPHarness(t)
	const total = 520
	wantIDs := make([]string, 0, total)
	for i := 0; i < total; i++ {
		actorID := uuid.NewString()
		wantIDs = append(wantIDs, actorID)
		h.audit.Record(context.Background(), collabv1.AuditRecord{
			TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA,
			Category: "collab", Action: "requirement.read", ActorType: "user", ActorID: actorID,
			TargetType: "requirement", TargetID: h.reqA, Result: "allowed",
		})
	}
	fake := &fakeOptionLabels{labels: map[string]OptionLabel{}}
	h.svc.OptionLabels = fake
	base := "/api/collab/v1/audit/options?field=actor&actor_type=user&limit=50"
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	totalCalls := 0
	resolvedIDs := map[string]bool{}
	for {
		path := base
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		fake.calls = nil
		env, page := decodeOptionItems(t, h.do(http.MethodGet, path, httpHuman(h.adminA), nil))
		pages++
		for _, item := range page {
			if seen[item.ID] {
				t.Fatalf("duplicate actor across pages: %s", item.ID)
			}
			seen[item.ID] = true
		}
		// Each page resolves labels in one batch for the returned page,
		// never one call per candidate or for candidates outside the page.
		totalCalls += len(fake.calls)
		if len(page) > 0 {
			if len(fake.calls) != 1 {
				t.Fatalf("page %d resolver calls = %v, want one batch", pages, fake.calls)
			}
			parts := strings.Split(fake.calls[0], ":")
			if len(parts) != 3 {
				t.Fatalf("unexpected resolver call %q", fake.calls[0])
			}
			ids := strings.Split(parts[2], ",")
			if len(ids) != len(page) {
				t.Fatalf("page %d resolver ids=%d, want %d", pages, len(ids), len(page))
			}
			for _, resolvedID := range ids {
				resolvedIDs[resolvedID] = true
			}
		}
		cursor = env.NextCursor
		if cursor == "" {
			break
		}
	}
	if pages < 2 || len(seen) != total {
		t.Fatalf("pages=%d distinct=%d, want multiple pages and %d distinct", pages, len(seen), total)
	}
	for _, wantID := range wantIDs {
		if !seen[wantID] {
			t.Fatalf("candidate %s missing from paged results", wantID)
		}
	}
	if totalCalls != pages {
		t.Fatalf("resolver called %d times across %d pages, want one batch per page", totalCalls, pages)
	}
	if len(resolvedIDs) != total {
		t.Fatalf("resolved %d distinct candidates, want %d", len(resolvedIDs), total)
	}

	// Exact UUID prefilter resolves and returns only the requested candidate.
	fake.calls = nil
	target := wantIDs[17]
	_, exact := decodeOptionItems(t, h.do(http.MethodGet, "/api/collab/v1/audit/options?field=actor&q="+target+"&limit=1", httpHuman(h.adminA), nil))
	if len(exact) != 1 || exact[0].ID != target {
		t.Fatalf("exact actor = %+v", exact)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "actor:user:"+target {
		t.Fatalf("exact lookup resolver calls = %v, want one call with only target", fake.calls)
	}
}

func sortThree(a, b, c string) []string {
	out := []string{a, b, c}
	sort.Strings(out)
	return out
}
