package collabv1

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type pgEventObservation struct {
	State      string
	Title      string
	Rev        int64
	ArchivedAt *time.Time
}

type pgRecordingRequirementEventAppender struct {
	mu           sync.Mutex
	events       []RequirementEvent
	observations []pgEventObservation
	fail         bool
}

func (a *pgRecordingRequirementEventAppender) AppendRequirementEventTx(ctx context.Context, tx pgx.Tx, ev RequirementEvent) (RequirementEventReceipt, error) {
	a.mu.Lock()
	fail := a.fail
	a.mu.Unlock()
	if fail {
		return RequirementEventReceipt{}, errors.New("simulated requirement event append failure")
	}
	var obs pgEventObservation
	if tx != nil && ValidUUID(ev.Requirement.ID) {
		if err := tx.QueryRow(ctx, `SELECT state, title, rev, archived_at FROM collab.requirement WHERE id = $1::uuid`, ev.Requirement.ID).Scan(&obs.State, &obs.Title, &obs.Rev, &obs.ArchivedAt); err != nil {
			return RequirementEventReceipt{}, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ev.ChangedFields = append([]string(nil), ev.ChangedFields...)
	a.events = append(a.events, ev)
	a.observations = append(a.observations, obs)
	return RequirementEventReceipt{EventID: uuid.NewString()}, nil
}

func (a *pgRecordingRequirementEventAppender) DeliverRequirementEvent(context.Context, RequirementEventReceipt) {
}

func (a *pgRecordingRequirementEventAppender) Events() []RequirementEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]RequirementEvent, len(a.events))
	copy(out, a.events)
	return out
}

func (a *pgRecordingRequirementEventAppender) Observations() []pgEventObservation {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]pgEventObservation, len(a.observations))
	copy(out, a.observations)
	return out
}

func (a *pgRecordingRequirementEventAppender) SetFail(fail bool) {
	a.mu.Lock()
	a.fail = fail
	a.mu.Unlock()
}

func TestRequirementPostgresHTTPLifecycleEventsAndRollback(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	base := newTemplateHarness(t)
	templates := NewPGTemplateStore(pool)
	reqStore := NewPGRequirementStore(pool)
	noteStore := NewPGNoteStore(pool)
	events := &pgRecordingRequirementEventAppender{}
	handoverStore := NewPGHandoverStore(pool)
	handoverSvc := RegisterHandoverRoutes(base.rt, HandoverDeps{
		Handovers:    handoverStore,
		Requirements: reqStore,
		Templates:    templates,
		Notes:        noteStore,
		Events:       events,
	})
	svc := RegisterRequirementRoutes(base.rt, RequirementDeps{
		Requirements: reqStore,
		Templates:    templates,
		Notes:        noteStore,
		Attachments:  NewPGAttachmentStore(pool),
		Reviews:      NewPGReviewStore(pool),
		Handover:     handoverSvc,
		Events:       events,
	})
	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: base.proj1Scope(), Type: "workflow", Name: "PG event workflow"}
	rec.ApplyTemplateConfig(requirementWorkflowConfig())
	createdTpl, err := templates.Create(ctx, rec, base.adminA, seedTime)
	if err != nil {
		t.Fatalf("seed template: %+v", err)
	}
	if _, err := templates.UpdateState(ctx, base.tenantA, createdTpl.ID, createdTpl.Rev, TemplateVersionDraft, TemplateVersionActive, base.adminA, seedTime.Add(time.Second)); err != nil {
		t.Fatalf("activate template: %+v", err)
	}
	tick := 0
	clock := seedTime.Add(10 * time.Minute)
	clockFn := func() time.Time {
		tick++
		return clock.Add(time.Duration(tick) * time.Second)
	}
	svc.Now = clockFn
	handoverSvc.Now = clockFn

	h := &reqHarness{templateHarness: base, reqSvc: svc, handoverSvc: handoverSvc}

	// A failed create must roll back the PostgreSQL insert with the event.
	events.SetFail(true)
	failedCreate := h.postRequirement(t, h.memberA, h.nextKey("pg-create-fail"), map[string]any{
		"scope": h.proj1Scope(), "type": "workflow", "title": "PG failed create",
		"owner": h.memberA, "priority": "p1", "values": map[string]any{"goal": "should roll back"},
	})
	assertError(t, failedCreate, http.StatusInternalServerError, CodeInternal)
	events.SetFail(false)
	var failedRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.requirement WHERE title = $1`, "PG failed create").Scan(&failedRows); err != nil {
		t.Fatalf("count failed requirement rows: %v", err)
	}
	if failedRows != 0 {
		t.Errorf("failed create persisted requirement rows = %d, want 0", failedRows)
	}
	if got := len(events.Events()); got != 0 {
		t.Errorf("failed create recorded events = %d, want 0", got)
	}

	// Create, patch, transition, and archive each emit events after the row
	// write is visible in the same transaction.
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "workflow", "title": "PG lifecycle item",
		"owner": h.memberA, "priority": "p1", "values": map[string]any{"goal": "start"},
	})
	id, _ := created["id"].(string)
	if !ValidUUID(id) {
		t.Fatalf("created id = %#v", created["id"])
	}
	if got := len(events.Events()); got != 1 {
		t.Fatalf("events after create = %d, want 1", got)
	}
	if obs := events.Observations(); len(obs) != 1 || obs[0].State != "draft" || obs[0].Rev != 1 || obs[0].Title != "PG lifecycle item" {
		t.Errorf("create transaction observation = %+v", obs)
	}
	if ev := events.Events()[0]; ev.Action != RequirementActionCreated || ev.Requirement.ID != id || ev.ToState != "draft" {
		t.Errorf("create event = %+v", ev)
	}

	recPatch := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"PG lifecycle renamed"}`, "1")
	decodeSuccess(t, recPatch, http.StatusOK)
	evList := events.Events()
	if len(evList) != 2 || evList[1].Action != RequirementActionUpdated || !containsEventField(evList[1].ChangedFields, "title") {
		t.Fatalf("patch events = %+v", evList)
	}
	if obs := events.Observations(); len(obs) != 2 || obs[1].Title != "PG lifecycle renamed" || obs[1].Rev != 2 {
		t.Errorf("patch transaction observation = %+v", obs)
	}

	// Illegal transition emits no event and leaves the row unchanged.
	recIllegal := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"approved"}`, "2")
	assertError(t, recIllegal, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if len(events.Events()) != 2 {
		t.Fatalf("illegal transition emitted event: %d", len(events.Events()))
	}

	recTransition := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "reviewing", "values": map[string]any{"owner": h.memberA, "goal": "ship workflow"}}), "2")
	transitioned := requirementData(t, decodeSuccess(t, recTransition, http.StatusOK))
	if transitioned["state"] != "reviewing" {
		t.Fatalf("transitioned = %#v", transitioned)
	}
	rev := "3"
	evList = events.Events()
	if len(evList) != 3 {
		t.Fatalf("events after transition = %d, want 3", len(evList))
	}
	if evList[2].Type != RequirementEventTransitioned || evList[2].FromState != "draft" || evList[2].ToState != "reviewing" {
		t.Errorf("transition event = %+v", evList[2])
	}
	if obs := events.Observations(); obs[2].State != "reviewing" || obs[2].Rev != 3 {
		t.Errorf("transition transaction observation = %+v", obs[2])
	}

	recApprove := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "approved", "comment": "approved in PG"}), rev)
	decodeSuccess(t, recApprove, http.StatusOK)
	rev = "4"
	if got := len(events.Events()); got != 4 {
		t.Fatalf("events after approve = %d, want 4", got)
	}

	recArchive := h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", rev)
	archived := requirementData(t, decodeSuccess(t, recArchive, http.StatusOK))
	if archived["archived"] != true {
		t.Fatalf("archived = %#v", archived)
	}
	evList = events.Events()
	if len(evList) != 5 || evList[4].Action != RequirementActionArchived || !evList[4].Requirement.Archived() {
		t.Fatalf("archive event = %+v", evList)
	}
	if obs := events.Observations(); obs[4].ArchivedAt == nil {
		t.Errorf("archive transaction observation = %+v", obs[4])
	}

	// A failed event append rolls back the requirement update and transition
	// note in PostgreSQL.
	second := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "workflow", "title": "PG rollback item",
		"owner": h.memberA, "priority": "p1", "values": map[string]any{"goal": "rollback"},
	})
	secondID := second["id"].(string)
	beforeFailure := len(events.Events())
	events.SetFail(true)
	recFail := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+secondID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "reviewing", "comment": "rollback note", "values": map[string]any{"owner": h.memberA, "goal": "rollback"}}), "1")
	assertError(t, recFail, http.StatusInternalServerError, CodeInternal)
	events.SetFail(false)
	afterFailure := requirementData(t, h.getRequirement(t, h.memberA, secondID))
	if afterFailure["state"] != "draft" || afterFailure["rev"] != float64(1) {
		t.Errorf("failed transition persisted state = %#v", afterFailure)
	}
	recNotes := h.do(http.MethodGet, APIPrefix+"/requirements/"+secondID+"/notes", h.memberA, "", nil)
	if notes := listItems(t, decodeSuccess(t, recNotes, http.StatusOK)); len(notes) != 0 {
		t.Errorf("failed transition persisted notes = %#v", notes)
	}
	if got := len(events.Events()); got != beforeFailure {
		t.Errorf("failed transition recorded events = %d, want %d", got, beforeFailure)
	}

	// Retry succeeds after the event store recovers.
	recRetry := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+secondID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "reviewing", "comment": "rollback note", "values": map[string]any{"owner": h.memberA, "goal": "rollback"}}), "1")
	decodeSuccess(t, recRetry, http.StatusOK)
	if got := len(events.Events()); got != beforeFailure+1 {
		t.Fatalf("successful retry events = %d, want %d", got, beforeFailure+1)
	}
	last := events.Events()[len(events.Events())-1]
	if last.Type != RequirementEventTransitioned || last.FromState != "draft" || last.ToState != "reviewing" || last.NoteID == "" {
		t.Errorf("retry transition event = %+v", last)
	}
}

func TestRequirementPostgresStoreJoinsServiceEventTransaction(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	store := NewPGRequirementStore(pool)
	scope := pgTemplateScope(ScopeKindProject, 1, 10, 20)
	actor := pgActor(100)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	events := &pgRecordingRequirementEventAppender{}
	svc := NewRequirementService(RequirementDeps{
		Requirements: store,
		Templates:    NewPGTemplateStore(pool),
		Notes:        NewPGNoteStore(pool),
		Events:       events,
	})
	if svc.Tx == nil {
		t.Fatalf("requirement service did not derive transaction starter from PG store")
	}
	tx, err := svc.Tx.Begin(ctx)
	if err != nil {
		t.Fatalf("begin outer tx: %v", err)
	}
	txCtx := withContextTx(ctx, tx)
	created, cerr := store.Create(txCtx, RequirementRecord{
		Scope: scope, Type: "workflow", TemplateID: pgActor(200), TemplateVersion: 1, TemplateRev: 1,
		Title: "Outer transaction requirement", Owner: actor, Priority: "p1", State: "draft",
	}, actor, now)
	if cerr != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("create in outer tx: %+v", cerr)
	}
	if _, aerr := appendRequirementEvent(txCtx, events, tx, newRequirementCreatedEvent(created, Identity{TenantID: scope.TenantID, UserID: actor, EffectiveUserID: actor, ActorType: "user"}, "", now)); aerr != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("append event in outer tx: %+v", aerr)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback outer tx: %v", err)
	}
	if _, getErr := store.GetByID(ctx, created.ID); getErr == nil || getErr.Status != http.StatusNotFound {
		t.Errorf("rolled back requirement get = %+v, want 404", getErr)
	}
	// The recorder captured the in-tx observation to prove the event saw the
	// row before rollback; the requirement itself must not persist.
	if obs := events.Observations(); len(obs) != 1 || obs[0].Title != "Outer transaction requirement" {
		t.Errorf("rolled back transaction observation = %+v", obs)
	}

	// Commit path persists both the row and visible event observation.
	tx, err = svc.Tx.Begin(ctx)
	if err != nil {
		t.Fatalf("begin commit tx: %v", err)
	}
	txCtx = withContextTx(ctx, tx)
	created, cerr = store.Create(txCtx, RequirementRecord{
		Scope: scope, Type: "workflow", TemplateID: pgActor(201), TemplateVersion: 1, TemplateRev: 1,
		Title: "Committed transaction requirement", Owner: actor, Priority: "p1", State: "draft",
	}, actor, now)
	if cerr != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("create committed: %+v", cerr)
	}
	if _, aerr := appendRequirementEvent(txCtx, events, tx, newRequirementCreatedEvent(created, Identity{TenantID: scope.TenantID, UserID: actor, EffectiveUserID: actor, ActorType: "user"}, "", now)); aerr != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("append committed event: %+v", aerr)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	loaded, getErr := store.GetByID(ctx, created.ID)
	if getErr != nil || loaded.Title != "Committed transaction requirement" {
		t.Errorf("committed requirement = %+v err=%+v", loaded, getErr)
	}
	if got := len(events.Events()); got != 2 {
		t.Errorf("committed recorder events = %d, want 2 (one rolled back, one committed)", got)
	}
	if obs := events.Observations(); len(obs) != 2 || obs[1].Title != "Committed transaction requirement" || obs[1].State != "draft" {
		t.Errorf("committed observation = %+v", obs)
	}
}
