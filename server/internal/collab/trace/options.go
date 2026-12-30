package trace

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

// OptionItem is one selectable candidate returned by the trace option lookup
// endpoints (/events/options, /audit/options, /context/options).
type OptionItem struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
}

// OptionLabel carries display text for one candidate. Implementations must
// only populate fields the caller is already allowed to see; missing entries
// fall back to public event/audit metadata.
type OptionLabel struct {
	Label string
	Hint  string
}

// OptionLabelResolver resolves display labels for option candidates. Kind is
// "entity:<object_type>" for entity options, "actor:<actor_type>" for actor
// options and "context_ref:<object_type>" for context task labels. Only
// readable objects may be returned.
type OptionLabelResolver interface {
	ResolveOptionLabels(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, kind string, ids []string) (map[string]OptionLabel, error)
}

// eventOptionEntityTypes is the closed set of entity kinds exposed by
// GET /events/options (t06/events.ts).
var eventOptionEntityTypes = map[string]bool{
	"requirement": true,
	"epic":        true,
	"story":       true,
	"iteration":   true,
	"release":     true,
	"acceptance":  true,
	"handover":    true,
	"baseline":    true,
	"issue":       true,
	"run":         true,
	"pr":          true,
}

// contextRefKinds maps event ref keys to entity kinds for task context labels.
var contextRefKinds = map[string]string{
	"requirement_id": "requirement",
	"epic_id":        "epic",
	"story_id":       "story",
	"iteration_id":   "iteration",
	"release_id":     "release",
	"acceptance_id":  "acceptance",
	"handover_id":    "handover",
	"baseline_id":    "baseline",
	"issue_id":       "issue",
}

func shortOptionID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// HandleEventOptions implements GET /events/options?field=entity|actor.
func (s *Service) HandleEventOptions(w http.ResponseWriter, r *http.Request) {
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
	query := r.URL.Query()
	field := strings.TrimSpace(query.Get("field"))
	entityType := strings.TrimSpace(query.Get("entity_type"))
	actorType := strings.TrimSpace(query.Get("actor_type"))
	switch field {
	case "entity":
		if entityType != "" && !eventOptionEntityTypes[entityType] {
			collabv1.WriteError(w, r, collabv1.ErrInvalidField("entity_type", "entity_type is not a supported entity type"))
			return
		}
	case "actor":
		if entityType != "" {
			collabv1.WriteError(w, r, collabv1.ErrInvalidField("entity_type", "entity_type is only valid with field=entity"))
			return
		}
		if actorType != "" && actorType != "user" && actorType != "agent" && actorType != "system" {
			collabv1.WriteError(w, r, collabv1.ErrInvalidField("actor_type", "actor_type must be user, agent or system"))
			return
		}
	default:
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("field", "field must be entity or actor"))
		return
	}
	if field == "entity" && actorType != "" && actorType != "user" && actorType != "agent" && actorType != "system" {
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("actor_type", "actor_type must be user, agent or system"))
		return
	}
	qText, _, qErr := collabv1.ParseQ(r)
	if qErr != nil {
		collabv1.WriteError(w, r, qErr)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}

	filter := EventFilter{ActorType: actorType}
	type candidate struct {
		kind      string
		id        string
		firstType string
		firstAt   string
	}
	candidates := map[string]*candidate{}
	scanKey, scanID := "", ""
	for {
		batch, more, err := s.ListAuthorizedEvents(r.Context(), id, scope, filter, scanKey, scanID, collabv1.MaxPageSize)
		if err != nil {
			collabv1.WriteError(w, r, collabv1.ErrInternal())
			return
		}
		for _, ev := range batch {
			scanKey, scanID = ev.OccurredAt, ev.EventID
			kind, entityID := "", ""
			switch field {
			case "entity":
				streamType, streamID, parseErr := ParseStreamID(ev.StreamID)
				if parseErr != nil || !eventOptionEntityTypes[streamType] {
					continue
				}
				if entityType != "" && streamType != entityType {
					continue
				}
				kind, entityID = streamType, streamID
			case "actor":
				actorTypeValue := ev.Actor.Type
				if actorTypeValue != "user" && actorTypeValue != "agent" {
					// System actors have no ID; they are filtered by actor_type only.
					continue
				}
				if actorType != "" && actorTypeValue != actorType {
					continue
				}
				if ev.Actor.ID == nil || strings.TrimSpace(*ev.Actor.ID) == "" {
					continue
				}
				kind, entityID = actorTypeValue, strings.TrimSpace(*ev.Actor.ID)
			}
			key := kind + "\x00" + entityID
			if existing, ok := candidates[key]; ok {
				if existing.firstAt == "" || ev.OccurredAt < existing.firstAt {
					existing.firstAt = ev.OccurredAt
				}
				continue
			}
			candidates[key] = &candidate{kind: kind, id: entityID, firstType: ev.Type, firstAt: ev.OccurredAt}
		}
		if !more {
			break
		}
	}

	byKind := map[string][]string{}
	for _, c := range candidates {
		resolverKind := "actor:" + c.kind
		if field == "entity" {
			resolverKind = "entity:" + c.kind
		}
		byKind[resolverKind] = append(byKind[resolverKind], c.id)
	}
	resolved := map[string]OptionLabel{}
	for resolverKind, ids := range byKind {
		for id, label := range s.resolveOptionLabelBatch(r.Context(), id, scope, resolverKind, ids) {
			resolved[resolverKind+"\x00"+id] = label
		}
	}
	items := make([]OptionItem, 0, len(candidates))
	for _, c := range candidates {
		resolverKind := "actor:" + c.kind
		if field == "entity" {
			resolverKind = "entity:" + c.kind
		}
		item := OptionItem{Kind: c.kind, ID: c.id}
		if label, ok := resolved[resolverKind+"\x00"+c.id]; ok {
			item.Label = label.Label
			item.Hint = label.Hint
		}
		if item.Label == "" {
			item.Label = c.kind + " " + shortOptionID(c.id)
		}
		if item.Hint == "" {
			parts := []string{c.kind}
			if c.firstType != "" {
				parts = append(parts, c.firstType)
			}
			if c.firstAt != "" {
				parts = append(parts, c.firstAt)
			}
			item.Hint = strings.Join(parts, " · ")
		}
		if !collabv1.MatchQueryText(qText, item.ID, item.Kind, item.Label, item.Hint) {
			continue
		}
		items = append(items, item)
	}
	s.writeOptionPage(w, r, items, page)
}

// HandleAuditOptions implements GET /audit/options?field=actor.
func (s *Service) HandleAuditOptions(w http.ResponseWriter, r *http.Request) {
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
	query := r.URL.Query()
	if strings.TrimSpace(query.Get("field")) != "actor" {
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("field", "field must be actor"))
		return
	}
	actorType := strings.TrimSpace(query.Get("actor_type"))
	if actorType != "" && actorType != "user" && actorType != "agent" && actorType != "system" {
		collabv1.WriteError(w, r, collabv1.ErrInvalidField("actor_type", "actor_type must be user, agent or system"))
		return
	}
	category := strings.TrimSpace(query.Get("category"))
	qText, _, qErr := collabv1.ParseQ(r)
	if qErr != nil {
		collabv1.WriteError(w, r, qErr)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	if s.Audit == nil {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	filter := AuditFilter{TenantID: scope.TenantID, Scope: &scope, Category: category, ActorType: actorType}
	type candidate struct {
		kind      string
		id        string
		firstAt   string
		firstType string
	}
	candidates := map[string]*candidate{}
	scanKey, scanID := "", ""
	for {
		batch, more, err := s.Audit.ListAudit(r.Context(), filter, scanKey, scanID, collabv1.MaxPageSize)
		if err != nil {
			collabv1.WriteError(w, r, collabv1.ErrInternal())
			return
		}
		for _, entry := range batch {
			scanKey, scanID = entry.OccurredAt, entry.ID
			entryType := entry.ActorType
			if entryType != "user" && entryType != "agent" {
				continue
			}
			if actorType != "" && entryType != actorType {
				continue
			}
			entryID := strings.TrimSpace(entry.ActorID)
			if entryID == "" {
				continue
			}
			key := entryType + "\x00" + entryID
			if existing, ok := candidates[key]; ok {
				if existing.firstAt == "" || entry.OccurredAt < existing.firstAt {
					existing.firstAt = entry.OccurredAt
				}
				continue
			}
			candidates[key] = &candidate{kind: entryType, id: entryID, firstAt: entry.OccurredAt, firstType: entry.Action}
		}
		if !more {
			break
		}
	}
	byKind := map[string][]string{}
	for _, c := range candidates {
		byKind["actor:"+c.kind] = append(byKind["actor:"+c.kind], c.id)
	}
	resolved := map[string]OptionLabel{}
	for resolverKind, ids := range byKind {
		for entryID, label := range s.resolveOptionLabelBatch(r.Context(), id, scope, resolverKind, ids) {
			resolved[resolverKind+"\x00"+entryID] = label
		}
	}
	items := make([]OptionItem, 0, len(candidates))
	for _, c := range candidates {
		key := "actor:" + c.kind
		item := OptionItem{Kind: c.kind, ID: c.id}
		if label, ok := resolved[key+"\x00"+c.id]; ok {
			item.Label = label.Label
			item.Hint = label.Hint
		}
		if item.Label == "" {
			item.Label = c.kind + " " + shortOptionID(c.id)
		}
		if item.Hint == "" {
			parts := []string{c.kind}
			if c.firstType != "" {
				parts = append(parts, c.firstType)
			}
			if c.firstAt != "" {
				parts = append(parts, c.firstAt)
			}
			item.Hint = strings.Join(parts, " · ")
		}
		if !collabv1.MatchQueryText(qText, item.ID, item.Kind, item.Label, item.Hint) {
			continue
		}
		items = append(items, item)
	}
	s.writeOptionPage(w, r, items, page)
}

// HandleContextOptions implements GET /context/options?as_of=...
func (s *Service) HandleContextOptions(w http.ResponseWriter, r *http.Request) {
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
	var asOf time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("as_of")); raw != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, raw)
		if parseErr != nil {
			collabv1.WriteError(w, r, collabv1.ErrInvalidField("as_of", "as_of must be an RFC3339 timestamp"))
			return
		}
		asOf = parsed.UTC()
	}
	qText, _, qErr := collabv1.ParseQ(r)
	if qErr != nil {
		collabv1.WriteError(w, r, qErr)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	if s.Authorizer == nil {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	type candidate struct {
		taskID    string
		firstType string
		firstAt   string
		refKind   string
		refID     string
	}
	candidates := map[string]*candidate{}
	filter := EventFilter{Until: asOf}
	scanKey, scanID := "", ""
	for {
		batch, more, err := s.ListAuthorizedEvents(r.Context(), id, scope, filter, scanKey, scanID, collabv1.MaxPageSize)
		if err != nil {
			collabv1.WriteError(w, r, collabv1.ErrInternal())
			return
		}
		for _, ev := range batch {
			scanKey, scanID = ev.OccurredAt, ev.EventID
			allowed, authErr := s.Authorizer.CanAccessScope(r.Context(), id, collabv1.PermContextRead, ev.Scope)
			if authErr != nil {
				collabv1.WriteError(w, r, collabv1.ErrInternal())
				return
			}
			if !allowed {
				continue
			}
			taskIDs := eventTaskIDs(ev)
			if len(taskIDs) == 0 {
				continue
			}
			refKind, refID := eventContextRef(ev)
			for _, taskID := range taskIDs {
				c, ok := candidates[taskID]
				if !ok {
					candidates[taskID] = &candidate{taskID: taskID, firstType: ev.Type, firstAt: ev.OccurredAt, refKind: refKind, refID: refID}
					continue
				}
				if ev.OccurredAt < c.firstAt {
					c.firstAt = ev.OccurredAt
					if c.firstType == "" {
						c.firstType = ev.Type
					}
				}
				if c.refID == "" && refID != "" {
					c.refKind, c.refID = refKind, refID
				}
			}
		}
		if !more {
			break
		}
	}
	byKind := map[string][]string{}
	for _, c := range candidates {
		if c.refKind != "" && c.refID != "" {
			kind := "context_ref:" + c.refKind
			byKind[kind] = append(byKind[kind], c.refID)
		}
	}
	resolved := map[string]OptionLabel{}
	for resolverKind, ids := range byKind {
		for refID, label := range s.resolveOptionLabelBatch(r.Context(), id, scope, resolverKind, ids) {
			resolved[resolverKind+"\x00"+refID] = label
		}
	}
	items := make([]OptionItem, 0, len(candidates))
	for _, c := range candidates {
		item := OptionItem{Kind: "task", ID: c.taskID}
		if c.refKind != "" && c.refID != "" {
			if label, ok := resolved["context_ref:"+c.refKind+"\x00"+c.refID]; ok && label.Label != "" {
				item.Label = label.Label
			}
		}
		if item.Label == "" {
			if c.firstType != "" {
				item.Label = c.firstType
			} else {
				item.Label = "task " + shortOptionID(c.taskID)
			}
		}
		hintParts := []string{shortOptionID(c.taskID)}
		if c.firstAt != "" {
			hintParts = append(hintParts, c.firstAt)
		}
		if c.firstType != "" {
			hintParts = append(hintParts, c.firstType)
		}
		item.Hint = strings.Join(hintParts, " · ")
		if !collabv1.MatchQueryText(qText, item.ID, item.Kind, item.Label, item.Hint) {
			continue
		}
		items = append(items, item)
	}
	s.writeOptionPage(w, r, items, page)
}

func eventTaskIDs(ev EventEnvelope) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 3)
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || !collabv1.ValidUUID(raw) || seen[raw] {
			return
		}
		seen[raw] = true
		out = append(out, raw)
	}
	add(ev.Actor.TaskID)
	if raw, ok := ev.Refs["task_id"].(string); ok {
		add(raw)
	}
	if raw, ok := ev.Payload["task_id"].(string); ok {
		add(raw)
	}
	return out
}

func eventContextRef(ev EventEnvelope) (string, string) {
	keys := make([]string, 0, len(ev.Refs))
	for key := range ev.Refs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		kind, ok := contextRefKinds[key]
		if !ok {
			continue
		}
		raw, ok := ev.Refs[key].(string)
		if !ok {
			continue
		}
		if collabv1.ValidUUID(raw) {
			return kind, raw
		}
	}
	return "", ""
}

func (s *Service) resolveOptionLabelBatch(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, kind string, ids []string) map[string]OptionLabel {
	out := map[string]OptionLabel{}
	if s == nil || s.OptionLabels == nil || len(ids) == 0 {
		return out
	}
	const chunkSize = 100
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		labels, err := s.OptionLabels.ResolveOptionLabels(ctx, id, scope, kind, ids[start:end])
		if err != nil {
			continue
		}
		for key, label := range labels {
			out[key] = label
		}
	}
	return out
}

func (s *Service) writeOptionPage(w http.ResponseWriter, r *http.Request, items []OptionItem, page collabv1.Page) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].ID < items[j].ID
	})
	start := 0
	for start < len(items) && page.AfterKey != "" {
		it := items[start]
		if it.Kind < page.AfterKey || (it.Kind == page.AfterKey && it.ID <= page.AfterID) {
			start++
			continue
		}
		break
	}
	if start > len(items) {
		start = len(items)
	}
	end := start + page.Limit
	nextCursor := ""
	if page.Limit > 0 && end < len(items) {
		nextCursor = collabv1.EncodeCursor(r, items[end-1].Kind, items[end-1].ID)
	} else {
		end = len(items)
	}
	out := items[start:end]
	if out == nil {
		out = []OptionItem{}
	}
	collabv1.WriteList(w, r, out, nextCursor)
}
