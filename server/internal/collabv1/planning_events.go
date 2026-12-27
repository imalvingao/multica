package collabv1

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

const (
	PlanningSourceDemand          = "demand"
	PlanningEventIterationChanged = "planning.iteration.changed"
	PlanningEventReleaseChanged   = "planning.release.changed"
	// PlanningEventSchemaVersion is the planning event payload schema version.
	PlanningEventSchemaVersion = "v0.1"
	// PlanningOutboxDestination is the outbox delivery destination consumed by
	// the execution-side projection worker.
	PlanningOutboxDestination = "execution"

	PlanningActionCreated      = "created"
	PlanningActionUpdated      = "updated"
	PlanningActionScopeChanged = "scope_changed"
	PlanningActionStateChanged = "state_changed"
	PlanningActionArchived     = "archived"
)

// EventActor is the actor object written into collab.event.actor.
type EventActor struct {
	Type   string
	ID     uuid.UUID
	TaskID *uuid.UUID
}

func eventActorFromIdentity(id Identity, actor uuid.UUID) EventActor {
	actorObj := EventActor{Type: "user", ID: actor}
	if id.IsAgent() {
		actorObj.Type = "agent"
		if id.TaskID != "" {
			if taskID, err := uuid.Parse(id.TaskID); err == nil {
				actorObj.TaskID = &taskID
			}
		}
	}
	return actorObj
}

func (a EventActor) jsonObject() map[string]any {
	actorType := a.Type
	if actorType == "" {
		actorType = "user"
	}
	out := map[string]any{"type": actorType}
	if a.ID == uuid.Nil {
		out["id"] = nil
	} else {
		out["id"] = a.ID.String()
	}
	if actorType == "agent" && a.TaskID != nil {
		out["task_id"] = a.TaskID.String()
	}
	return out
}

// PlanningEventSpec carries the mutation action and actor for the immutable
// event and outbox row appended in the same transaction as the master write.
type PlanningEventSpec struct {
	Action  string
	Actor   EventActor
	TraceID string
}

func eventScope(meta shared.RecordMeta) Scope {
	return contractScopeFromShared(shared.Scope{
		Kind:        shared.ScopeKind(meta.ScopeKind),
		TenantID:    meta.TenantID,
		WorkspaceID: meta.WorkspaceID,
		ProjectID:   meta.ProjectID,
		ScopeKey:    meta.ScopeKey,
	})
}

func iterationMasterForEvent(iter Iteration) map[string]any {
	reqIDs := make([]string, 0, len(iter.RequirementIDs))
	for _, id := range iter.RequirementIDs {
		reqIDs = append(reqIDs, id.String())
	}
	var archivedAt any
	if iter.ArchivedAt != nil {
		archivedAt = iter.ArchivedAt.UTC().Format(RFC3339)
	}
	return map[string]any{
		"id":              iter.ID.String(),
		"scope":           eventScope(iter.RecordMeta),
		"name":            iter.Name,
		"goal":            iter.Goal,
		"requirement_ids": reqIDs,
		"start_at":        iter.StartAt.UTC().Format(RFC3339),
		"end_at":          iter.EndAt.UTC().Format(RFC3339),
		"state":           iter.State,
		"source_version":  iter.SourceVersion,
		"source":          PlanningSourceDemand,
		"created_by":      iter.CreatedBy.String(),
		"updated_at":      iter.UpdatedAt.UTC().Format(RFC3339),
		"archived_at":     archivedAt,
	}
}

func iterationEventRefs(iter Iteration) map[string]any {
	return map[string]any{"iteration_id": iter.ID.String()}
}

func iterationEventPayload(action string, iter Iteration) map[string]any {
	return map[string]any{
		"action": action,
		"parent_refs": map[string]any{
			"release":    nil,
			"baselines":  []string{},
			"changes":    []string{},
			"iterations": []string{},
			"stories":    []string{},
		},
		"master":         iterationMasterForEvent(iter),
		"schema_version": PlanningEventSchemaVersion,
	}
}

func releaseContentForEvent(content []ReleaseContent) []map[string]any {
	out := make([]map[string]any, 0, len(content))
	for _, ref := range content {
		out = append(out, map[string]any{"kind": ref.Kind, "id": ref.ID.String()})
	}
	return out
}

func releaseMasterForEvent(rel Release) map[string]any {
	var parent any
	if rel.ParentID != nil {
		parent = rel.ParentID.String()
	}
	var publishedAt, closedAt, archivedAt any
	if rel.PublishedAt != nil {
		publishedAt = rel.PublishedAt.UTC().Format(RFC3339)
	}
	if rel.ClosedAt != nil {
		closedAt = rel.ClosedAt.UTC().Format(RFC3339)
	}
	if rel.ArchivedAt != nil {
		archivedAt = rel.ArchivedAt.UTC().Format(RFC3339)
	}
	return map[string]any{
		"id":             rel.ID.String(),
		"scope":          eventScope(rel.RecordMeta),
		"number":         rel.Number,
		"name":           rel.Name,
		"kind":           rel.Kind,
		"parent":         parent,
		"main":           rel.Main,
		"target":         rel.Target,
		"must_merge":     rel.MustMerge,
		"content":        releaseContentForEvent(rel.Content),
		"state":          rel.State,
		"published_at":   publishedAt,
		"closed_at":      closedAt,
		"source_version": rel.SourceVersion,
		"source":         PlanningSourceDemand,
		"created_by":     rel.CreatedBy.String(),
		"updated_at":     rel.UpdatedAt.UTC().Format(RFC3339),
		"archived_at":    archivedAt,
	}
}

func releaseEventRefs(rel Release) map[string]any {
	refs := map[string]any{"release_id": rel.ID.String()}
	if rel.ParentID != nil {
		refs["parent_release_id"] = rel.ParentID.String()
	} else {
		refs["parent_release_id"] = nil
	}
	return refs
}

func releaseParentRefs(rel Release) map[string]any {
	var parent any
	if rel.ParentID != nil {
		parent = rel.ParentID.String()
	}
	baselines := []string{}
	changes := []string{}
	iterations := []string{}
	stories := []string{}
	for _, ref := range rel.Content {
		switch ref.Kind {
		case "baseline":
			baselines = append(baselines, ref.ID.String())
		case "change":
			changes = append(changes, ref.ID.String())
		case "iteration":
			iterations = append(iterations, ref.ID.String())
		case "story":
			stories = append(stories, ref.ID.String())
		}
	}
	return map[string]any{
		"release":    parent,
		"baselines":  baselines,
		"changes":    changes,
		"iterations": iterations,
		"stories":    stories,
	}
}

func releaseEventPayload(action string, rel Release) map[string]any {
	return map[string]any{
		"action":         action,
		"master":         releaseMasterForEvent(rel),
		"parent_refs":    releaseParentRefs(rel),
		"schema_version": PlanningEventSchemaVersion,
	}
}

type planningEventRecord struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	Scope         shared.Scope
	Stream        string
	Source        string
	Seq           int64
	Type          string
	ObjectType    string
	ObjectID      uuid.UUID
	SourceVersion int64
	Actor         []byte
	Refs          []byte
	Payload       []byte
	At            time.Time
	CreatedBy     uuid.UUID
	TraceID       string
}

func marshalJSONBytes(value any) ([]byte, *Error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, ErrInternal()
	}
	return data, nil
}

func newIterationEventRecord(iter Iteration, spec PlanningEventSpec, seq int64) (planningEventRecord, *Error) {
	actor, aerr := marshalJSONBytes(spec.Actor.jsonObject())
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	refs, aerr := marshalJSONBytes(iterationEventRefs(iter))
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	payload, aerr := marshalJSONBytes(iterationEventPayload(spec.Action, iter))
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	return planningEventRecord{
		ID:            uuid.New(),
		TenantID:      iter.TenantID,
		Scope:         shared.Scope{Kind: shared.ScopeKind(iter.ScopeKind), TenantID: iter.TenantID, WorkspaceID: iter.WorkspaceID, ProjectID: iter.ProjectID, ScopeKey: iter.ScopeKey},
		Stream:        "iteration:" + iter.ID.String(),
		Source:        PlanningSourceDemand,
		Seq:           seq,
		Type:          PlanningEventIterationChanged,
		ObjectType:    "iteration",
		ObjectID:      iter.ID,
		SourceVersion: iter.SourceVersion,
		Actor:         actor,
		Refs:          refs,
		Payload:       payload,
		At:            iter.UpdatedAt,
		CreatedBy:     spec.Actor.ID,
		TraceID:       spec.TraceID,
	}, nil
}

func newReleaseEventRecord(rel Release, spec PlanningEventSpec, seq int64) (planningEventRecord, *Error) {
	actor, aerr := marshalJSONBytes(spec.Actor.jsonObject())
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	refs, aerr := marshalJSONBytes(releaseEventRefs(rel))
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	payload, aerr := marshalJSONBytes(releaseEventPayload(spec.Action, rel))
	if aerr != nil {
		return planningEventRecord{}, aerr
	}
	return planningEventRecord{
		ID:            uuid.New(),
		TenantID:      rel.TenantID,
		Scope:         shared.Scope{Kind: shared.ScopeKind(rel.ScopeKind), TenantID: rel.TenantID, WorkspaceID: rel.WorkspaceID, ProjectID: rel.ProjectID, ScopeKey: rel.ScopeKey},
		Stream:        "release:" + rel.ID.String(),
		Source:        PlanningSourceDemand,
		Seq:           seq,
		Type:          PlanningEventReleaseChanged,
		ObjectType:    "release",
		ObjectID:      rel.ID,
		SourceVersion: rel.SourceVersion,
		Actor:         actor,
		Refs:          refs,
		Payload:       payload,
		At:            rel.UpdatedAt,
		CreatedBy:     spec.Actor.ID,
		TraceID:       spec.TraceID,
	}, nil
}

// StoredPlanningEvent is the in-memory event record captured by
// MemoryPlanningStore for assertions.
type StoredPlanningEvent struct {
	ID        uuid.UUID
	TenantID  uuid.UUID
	Stream    string
	Seq       int64
	Type      string
	Actor     map[string]any
	Refs      map[string]any
	Payload   map[string]any
	At        time.Time
	CreatedBy uuid.UUID
	TraceID   string
}

// StoredOutboxRow is the in-memory outbox row captured by MemoryPlanningStore.
type StoredOutboxRow struct {
	EventID     uuid.UUID
	Destination string
	Status      string
	Attempt     int
	NextAt      time.Time
}
