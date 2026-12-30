package trace

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

const maxExportRows = 2000

// RegisterHandlers mounts the trace endpoints on the collaboration v1 router.
// The contract catalog already defines permission and scope metadata for each
// route, so the guard performs unified identity, tenant, scope and permission
// checks before these handlers run.
func RegisterHandlers(rt *collabv1.Router, svc *Service) {
	if rt == nil {
		panic("trace: router is required")
	}
	if svc == nil {
		panic("trace: service is required")
	}
	if svc.Authorizer == nil {
		svc.Authorizer = rt.Authorizer()
	}
	rt.RegisterEndpoint(http.MethodGet, "/events", nil, nil, svc.HandleEvents)
	rt.RegisterEndpoint(http.MethodGet, "/context", nil, nil, svc.HandleContext)
	rt.RegisterEndpoint(http.MethodGet, "/audit", nil, nil, svc.HandleAudit)
	rt.RegisterEndpoint(http.MethodGet, "/audit/export", nil, nil, svc.HandleAuditExport)
	rt.RegisterEndpoint(http.MethodGet, "/events/options", nil, nil, svc.HandleEventOptions)
	rt.RegisterEndpoint(http.MethodGet, "/audit/options", nil, nil, svc.HandleAuditOptions)
	rt.RegisterEndpoint(http.MethodGet, "/context/options", nil, nil, svc.HandleContextOptions)
}

// HandleEvents implements GET /events?entity&since&format=json|csv.
func (s *Service) HandleEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := collabv1.IdentityFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrUnauthenticated("authentication required"))
		return
	}
	scope, ok := collabv1.ScopeFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	format, err := parseFormat(r)
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	filter, err := parseEventFilter(r)
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	if format == "csv" {
		if _, pageErr := collabv1.PageFromRequest(r); pageErr != nil {
			collabv1.WriteError(w, r, pageErr)
			return
		}
		events, truncated, exportErr := s.ExportAuthorizedEvents(r.Context(), id, scope, filter, maxExportRows)
		if exportErr != nil {
			collabv1.WriteError(w, r, collabv1.ErrInternal())
			return
		}
		writeEventCSV(w, r, events, truncated)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	events, hasMore, listErr := s.ListAuthorizedEvents(r.Context(), id, scope, filter, page.AfterKey, page.AfterID, page.Limit)
	if listErr != nil {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	next := ""
	if hasMore && len(events) > 0 {
		last := events[len(events)-1]
		next = collabv1.EncodeCursor(r, last.OccurredAt, last.EventID)
	}
	collabv1.WriteList(w, r, events, next)
}

// HandleContext implements GET /context?task_id&as_of.
func (s *Service) HandleContext(w http.ResponseWriter, r *http.Request) {
	id, ok := collabv1.IdentityFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrUnauthenticated("authentication required"))
		return
	}
	scope, ok := collabv1.ScopeFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	taskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	if taskID == "" {
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("task_id", "task_id is required"))
		return
	}
	if !collabv1.ValidUUID(taskID) {
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("task_id", "task_id must be a UUID"))
		return
	}
	var asOf time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("as_of")); raw != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, raw)
		if parseErr != nil {
			collabv1.WriteError(w, r, collabv1.ErrInvalidField("as_of", "as_of must be an RFC3339 timestamp"))
			return
		}
		asOf = parsed.UTC()
	}
	pack, packErr := s.ContextPack(r.Context(), id, scope, taskID, asOf)
	if packErr != nil {
		collabv1.WriteError(w, r, packErr)
		return
	}
	collabv1.WriteData(w, r, http.StatusOK, pack, []string{})
}

// HandleAudit implements GET /audit.
func (s *Service) HandleAudit(w http.ResponseWriter, r *http.Request) {
	scope, ok := collabv1.ScopeFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	filter, err := parseAuditFilter(r)
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	entries, hasMore, listErr := s.ListAudit(r.Context(), scope, filter, page.AfterKey, page.AfterID, page.Limit)
	if listErr != nil {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	next := ""
	if hasMore && len(entries) > 0 {
		last := entries[len(entries)-1]
		next = collabv1.EncodeCursor(r, last.OccurredAt, last.ID)
	}
	collabv1.WriteList(w, r, entries, next)
}

// HandleAuditExport implements GET /audit/export.
func (s *Service) HandleAuditExport(w http.ResponseWriter, r *http.Request) {
	id, ok := collabv1.IdentityFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrUnauthenticated("authentication required"))
		return
	}
	scope, ok := collabv1.ScopeFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	filter, err := parseAuditFilter(r)
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	if _, pageErr := collabv1.PageFromRequest(r); pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	entries, truncated, exportErr := s.ExportAudit(r.Context(), scope, filter, maxExportRows)
	if exportErr != nil {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	writeAuditCSV(w, r, entries, truncated)
	s.RecordAuditExport(r.Context(), id, scope, collabv1.TraceID(r))
}

func parseFormat(r *http.Request) (string, *collabv1.Error) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		return "", collabv1.ErrInvalidField("format", "format must be json or csv")
	}
	return format, nil
}

func parseEventFilter(r *http.Request) (EventFilter, *collabv1.Error) {
	q := r.URL.Query()
	filter := EventFilter{}
	if entity := strings.TrimSpace(q.Get("entity")); entity != "" {
		kind, id, err := ParseEntityRef(entity)
		if err != nil {
			return filter, collabv1.ErrInvalidField("entity", "entity must be <object_type>:<uuid>")
		}
		filter.EntityType, filter.EntityID = kind, id
	} else {
		entityType := strings.TrimSpace(q.Get("entity_type"))
		entityID := strings.TrimSpace(q.Get("entity_id"))
		if entityType != "" || entityID != "" {
			if entityType == "" || entityID == "" {
				return filter, collabv1.ErrInvalidField("entity", "entity_type and entity_id are both required")
			}
			if !collabv1.ValidUUID(entityID) {
				return filter, collabv1.ErrInvalidField("entity_id", "entity_id must be a UUID")
			}
			filter.EntityType, filter.EntityID = entityType, entityID
		}
	}
	for _, raw := range q["type"] {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				filter.Types = append(filter.Types, part)
			}
		}
	}
	if source := strings.TrimSpace(q.Get("source")); source != "" {
		if source != SourceDemand && source != SourceExecution {
			return filter, collabv1.ErrInvalidField("source", "source must be demand or execution")
		}
		filter.Source = source
	}
	if actorType := strings.TrimSpace(q.Get("actor_type")); actorType != "" {
		switch actorType {
		case "user", "agent", "system":
			filter.ActorType = actorType
		default:
			return filter, collabv1.ErrInvalidField("actor_type", "actor_type must be user, agent or system")
		}
	}
	if actorID := strings.TrimSpace(q.Get("actor_id")); actorID != "" {
		if !collabv1.ValidUUID(actorID) {
			return filter, collabv1.ErrInvalidField("actor_id", "actor_id must be a UUID")
		}
		filter.ActorID = actorID
	}
	if taskID := strings.TrimSpace(q.Get("task_id")); taskID != "" {
		if !collabv1.ValidUUID(taskID) {
			return filter, collabv1.ErrInvalidField("task_id", "task_id must be a UUID")
		}
		filter.TaskID = taskID
	}
	if failureKind := strings.TrimSpace(q.Get("failure_kind")); failureKind != "" {
		if _, ok := FailureEventType(failureKind); !ok {
			return filter, collabv1.ErrInvalidField("failure_kind", "unknown failure kind")
		}
		filter.FailureKind = failureKind
	}
	if since := strings.TrimSpace(q.Get("since")); since != "" {
		parsed, err := time.Parse(time.RFC3339Nano, since)
		if err != nil {
			return filter, collabv1.ErrInvalidField("since", "since must be an RFC3339 timestamp")
		}
		filter.Since = parsed.UTC()
	}
	if until := strings.TrimSpace(q.Get("until")); until != "" {
		parsed, err := time.Parse(time.RFC3339Nano, until)
		if err != nil {
			return filter, collabv1.ErrInvalidField("until", "until must be an RFC3339 timestamp")
		}
		filter.Until = parsed.UTC()
	}
	return filter, nil
}

func parseAuditFilter(r *http.Request) (AuditFilter, *collabv1.Error) {
	q := r.URL.Query()
	filter := AuditFilter{
		Category:     strings.TrimSpace(q.Get("category")),
		Action:       strings.TrimSpace(q.Get("action")),
		ActionPrefix: strings.TrimSpace(q.Get("action_prefix")),
		ActorType:    strings.TrimSpace(q.Get("actor_type")),
		ActorID:      strings.TrimSpace(q.Get("actor_id")),
		TargetType:   strings.TrimSpace(q.Get("target_type")),
		TargetID:     strings.TrimSpace(q.Get("target_id")),
		Result:       strings.TrimSpace(q.Get("result")),
		ReasonCode:   strings.TrimSpace(q.Get("reason_code")),
	}
	if filter.ActorID != "" && !collabv1.ValidUUID(filter.ActorID) {
		return filter, collabv1.ErrInvalidField("actor_id", "actor_id must be a UUID")
	}
	if filter.TargetID != "" && !collabv1.ValidUUID(filter.TargetID) {
		return filter, collabv1.ErrInvalidField("target_id", "target_id must be a UUID")
	}
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return filter, collabv1.ErrInvalidField("from", "from must be an RFC3339 timestamp")
		}
		filter.From = parsed.UTC()
	} else if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return filter, collabv1.ErrInvalidField("since", "since must be an RFC3339 timestamp")
		}
		filter.From = parsed.UTC()
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return filter, collabv1.ErrInvalidField("to", "to must be an RFC3339 timestamp")
		}
		filter.To = parsed.UTC()
	} else if raw := strings.TrimSpace(q.Get("until")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return filter, collabv1.ErrInvalidField("until", "until must be an RFC3339 timestamp")
		}
		filter.To = parsed.UTC()
	}
	return filter, nil
}

func writeEventCSV(w http.ResponseWriter, r *http.Request, events []EventEnvelope, truncated bool) {
	setCSVHeaders(w, r, "events.csv", truncated)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"event_id", "tenant_id", "scope_kind", "workspace_id", "project_id",
		"source", "stream_id", "seq", "schema_version", "type",
		"actor_type", "actor_id", "actor_task_id", "occurred_at", "trace_id",
		"refs", "payload",
	})
	for _, ev := range events {
		actorID := ""
		if ev.Actor.ID != nil {
			actorID = *ev.Actor.ID
		}
		refsJSON, _ := json.Marshal(ev.Refs)
		payloadJSON, _ := json.Marshal(ev.Payload)
		_ = cw.Write([]string{
			ev.EventID, ev.TenantID, string(ev.Scope.Kind), ev.Scope.WorkspaceID, ev.Scope.ProjectID,
			ev.Source, ev.StreamID, strconv.FormatInt(ev.Seq, 10), ev.SchemaVersion, ev.Type,
			ev.Actor.Type, actorID, ev.Actor.TaskID, ev.OccurredAt, ev.TraceID,
			string(refsJSON), string(payloadJSON),
		})
	}
	cw.Flush()
}

func writeAuditCSV(w http.ResponseWriter, r *http.Request, entries []AuditEntry, truncated bool) {
	setCSVHeaders(w, r, "audit.csv", truncated)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"id", "occurred_at", "tenant_id", "workspace_id", "project_id",
		"category", "action", "actor_type", "actor_id", "target_type", "target_id",
		"result", "reason_code", "metadata", "request_id", "ip",
	})
	for _, entry := range entries {
		metadataJSON, _ := json.Marshal(entry.Metadata)
		_ = cw.Write([]string{
			entry.ID, entry.OccurredAt, entry.TenantID, entry.WorkspaceID, entry.ProjectID,
			entry.Category, entry.Action, entry.ActorType, entry.ActorID, entry.TargetType, entry.TargetID,
			entry.Result, entry.ReasonCode, string(metadataJSON), entry.RequestID, entry.IP,
		})
	}
	cw.Flush()
}

func setCSVHeaders(w http.ResponseWriter, r *http.Request, filename string, truncated bool) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set(collabv1.HeaderTraceID, collabv1.TraceID(r))
	if truncated {
		w.Header().Set("X-Export-Truncated", "true")
	}
	w.WriteHeader(http.StatusOK)
}
