package trace

import (
	"context"
	"fmt"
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
// readable objects may be returned. Calls are batched by kind.
type OptionLabelResolver interface {
	ResolveOptionLabels(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, kind string, ids []string) (map[string]OptionLabel, error)
}

// eventOptionEntityTypes is the closed set of entity kinds exposed by
// GET /events/options.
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

func shortOptionID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func joinOptionHints(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, " · ")
}

type optionCandidate struct {
	kind            string
	id              string
	label           string
	hint            string
	resolverKind    string
	resolverID      string
	useResolverHint bool
}

func newOptionCandidate(kind, id, fallbackLabel, fallbackHint, resolverKind, resolverID string, useResolverHint bool) optionCandidate {
	return optionCandidate{
		kind:            kind,
		id:              id,
		label:           fallbackLabel,
		hint:            fallbackHint,
		resolverKind:    resolverKind,
		resolverID:      resolverID,
		useResolverHint: useResolverHint,
	}
}

func sortOptionCandidates(candidates []optionCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].kind != candidates[j].kind {
			return candidates[i].kind < candidates[j].kind
		}
		return candidates[i].id < candidates[j].id
	})
}

func selectOptionCandidates(candidates []optionCandidate, page collabv1.Page, r *http.Request) ([]optionCandidate, string) {
	sortOptionCandidates(candidates)
	start := 0
	for start < len(candidates) && page.AfterKey != "" {
		it := candidates[start]
		if it.kind < page.AfterKey || (it.kind == page.AfterKey && it.id <= page.AfterID) {
			start++
			continue
		}
		break
	}
	if start > len(candidates) {
		start = len(candidates)
	}
	limit := page.Limit
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	end := start + limit
	nextCursor := ""
	if end < len(candidates) {
		nextCursor = collabv1.EncodeCursor(r, candidates[end-1].kind, candidates[end-1].id)
	} else {
		end = len(candidates)
	}
	return candidates[start:end], nextCursor
}

func writeOptionCandidates(w http.ResponseWriter, r *http.Request, candidates []optionCandidate, nextCursor string) {
	items := make([]OptionItem, 0, len(candidates))
	for _, c := range candidates {
		items = append(items, OptionItem{Kind: c.kind, ID: c.id, Label: c.label, Hint: c.hint})
	}
	collabv1.WriteList(w, r, items, nextCursor)
}

// applyOptionLabels resolves labels for the given candidates in one batched
// call per kind. It mutates candidates in place.
func (s *Service) applyOptionLabels(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, candidates []optionCandidate) {
	if s == nil || s.OptionLabels == nil || len(candidates) == 0 {
		return
	}
	byKind := map[string]map[string]bool{}
	for _, c := range candidates {
		if c.resolverKind == "" || c.resolverID == "" {
			continue
		}
		if byKind[c.resolverKind] == nil {
			byKind[c.resolverKind] = map[string]bool{}
		}
		byKind[c.resolverKind][c.resolverID] = true
	}
	resolved := map[string]OptionLabel{}
	for kind, idSet := range byKind {
		ids := make([]string, 0, len(idSet))
		for candidateID := range idSet {
			ids = append(ids, candidateID)
		}
		sort.Strings(ids)
		for candidateID, label := range s.resolveOptionLabelBatch(ctx, id, scope, kind, ids) {
			resolved[kind+"\x00"+candidateID] = label
		}
	}
	for i := range candidates {
		c := &candidates[i]
		if c.resolverKind == "" || c.resolverID == "" {
			continue
		}
		label, ok := resolved[c.resolverKind+"\x00"+c.resolverID]
		if !ok {
			continue
		}
		if strings.TrimSpace(label.Label) != "" {
			c.label = label.Label
		}
		if c.useResolverHint && strings.TrimSpace(label.Hint) != "" {
			c.hint = label.Hint
		}
	}
}

// finalizeOptionCandidates handles q matching and pagination:
//   - an exact UUID q is filtered before any label lookup;
//   - any other q is matched against resolved labels before pagination;
//   - an empty q paginates first and resolves labels only for the page.
func (s *Service) finalizeOptionCandidates(ctx context.Context, w http.ResponseWriter, r *http.Request, id collabv1.Identity, scope collabv1.Scope, candidates []optionCandidate, qText string, page collabv1.Page) {
	qText = strings.TrimSpace(qText)
	if qText != "" {
		exact := collabv1.IsCompleteUUID(qText)
		if exact {
			filtered := make([]optionCandidate, 0, 1)
			for _, c := range candidates {
				if strings.EqualFold(c.id, qText) {
					filtered = append(filtered, c)
				}
			}
			candidates = filtered
		}
		if len(candidates) == 0 {
			writeOptionCandidates(w, r, nil, "")
			return
		}
		s.applyOptionLabels(ctx, id, scope, candidates)
		if !exact {
			filtered := make([]optionCandidate, 0, len(candidates))
			for _, c := range candidates {
				if collabv1.MatchQueryText(qText, c.id, c.kind, c.label, c.hint) {
					filtered = append(filtered, c)
				}
			}
			candidates = filtered
			if len(candidates) == 0 {
				writeOptionCandidates(w, r, nil, "")
				return
			}
		}
		selected, nextCursor := selectOptionCandidates(candidates, page, r)
		writeOptionCandidates(w, r, selected, nextCursor)
		return
	}
	selected, nextCursor := selectOptionCandidates(candidates, page, r)
	s.applyOptionLabels(ctx, id, scope, selected)
	writeOptionCandidates(w, r, selected, nextCursor)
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
	type candidateMeta struct {
		kind      string
		id        string
		firstType string
		firstAt   string
	}
	metadata := map[string]*candidateMeta{}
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
					// System actors have no ID and produce no actor candidates.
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
			if existing, ok := metadata[key]; ok {
				if existing.firstAt == "" || ev.OccurredAt < existing.firstAt {
					existing.firstAt = ev.OccurredAt
					existing.firstType = ev.Type
				}
				continue
			}
			metadata[key] = &candidateMeta{kind: kind, id: entityID, firstType: ev.Type, firstAt: ev.OccurredAt}
		}
		if !more {
			break
		}
	}

	candidates := make([]optionCandidate, 0, len(metadata))
	for _, c := range metadata {
		prefix := "actor:"
		if field == "entity" {
			prefix = "entity:"
		}
		fallbackLabel := c.kind + " " + shortOptionID(c.id)
		fallbackHint := joinOptionHints(c.kind, c.firstType, c.firstAt)
		candidates = append(candidates, newOptionCandidate(c.kind, c.id, fallbackLabel, fallbackHint, prefix+c.kind, c.id, true))
	}
	s.finalizeOptionCandidates(r.Context(), w, r, id, scope, candidates, qText, page)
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
	type candidateMeta struct {
		kind      string
		id        string
		firstAt   string
		firstType string
	}
	metadata := map[string]*candidateMeta{}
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
			if existing, ok := metadata[key]; ok {
				if existing.firstAt == "" || entry.OccurredAt < existing.firstAt {
					existing.firstAt = entry.OccurredAt
					existing.firstType = entry.Action
				}
				continue
			}
			metadata[key] = &candidateMeta{kind: entryType, id: entryID, firstAt: entry.OccurredAt, firstType: entry.Action}
		}
		if !more {
			break
		}
	}
	candidates := make([]optionCandidate, 0, len(metadata))
	for _, c := range metadata {
		fallbackLabel := c.kind + " " + shortOptionID(c.id)
		fallbackHint := joinOptionHints(c.kind, c.firstType, c.firstAt)
		candidates = append(candidates, newOptionCandidate(c.kind, c.id, fallbackLabel, fallbackHint, "actor:"+c.kind, c.id, true))
	}
	s.finalizeOptionCandidates(r.Context(), w, r, id, scope, candidates, qText, page)
}

type contextRefBatchSource interface {
	ListContextRefsBatch(ctx context.Context, tenantID string, taskIDs []string, asOf time.Time) (map[string][]ContextRef, error)
}

func cacheScopeKey(scope collabv1.Scope) string {
	return fmt.Sprintf("%s|%s|%s|%s", scope.Kind, scope.TenantID, scope.WorkspaceID, scope.ProjectID)
}

func contextAssociationTarget(ref ContextRef) (string, string) {
	if !collabv1.ValidUUID(ref.ID) {
		return "", ""
	}
	var kind string
	switch ref.Permission {
	case collabv1.PermRequirementRead:
		kind = "requirement"
	case collabv1.PermSolutionRead:
		kind = "solution"
	case collabv1.PermAcceptanceRead:
		kind = "acceptance"
	case collabv1.PermChangeRead:
		kind = "change"
	case collabv1.PermHandoverRead:
		kind = "handover"
	case collabv1.PermGateRead:
		kind = "gate"
	case collabv1.PermEpicRead:
		kind = "epic"
	case collabv1.PermStoryRead:
		kind = "story"
	case collabv1.PermBaselineRead:
		kind = "baseline"
	default:
		return "", ""
	}
	return "context_ref:" + kind, ref.ID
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
	asOf := s.now().UTC()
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
	exactTaskID := ""
	if collabv1.IsCompleteUUID(qText) {
		exactTaskID = strings.ToLower(strings.TrimSpace(qText))
	}
	type taskCandidate struct {
		taskID    string
		firstType string
		firstAt   string
		refs      map[string]ContextRef
	}
	candidatesByTask := map[string]*taskCandidate{}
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
			taskIDs := eventTaskIDs(ev)
			if len(taskIDs) == 0 {
				continue
			}
			matchingTaskIDs := make([]string, 0, len(taskIDs))
			for _, taskID := range taskIDs {
				key := strings.ToLower(strings.TrimSpace(taskID))
				if key == "" || (exactTaskID != "" && key != exactTaskID) {
					continue
				}
				matchingTaskIDs = append(matchingTaskIDs, key)
			}
			if len(matchingTaskIDs) == 0 {
				continue
			}
			eventRefs := map[string]ContextRef{}
			collectContextRefsFromEvent(ev, eventRefs)
			for _, key := range matchingTaskIDs {
				c, ok := candidatesByTask[key]
				if !ok {
					c = &taskCandidate{taskID: strings.TrimSpace(key), firstType: ev.Type, firstAt: ev.OccurredAt, refs: map[string]ContextRef{}}
					candidatesByTask[key] = c
				} else if c.firstAt == "" || ev.OccurredAt < c.firstAt {
					c.firstAt = ev.OccurredAt
					c.firstType = ev.Type
				}
				for refKey, ref := range eventRefs {
					c.refs[refKey] = ref
				}
			}
		}
		if !more {
			break
		}
	}
	if s.ContextSource != nil && len(candidatesByTask) > 0 {
		taskIDs := make([]string, 0, len(candidatesByTask))
		for _, c := range candidatesByTask {
			taskIDs = append(taskIDs, c.taskID)
		}
		sort.Strings(taskIDs)
		sourceRefs := map[string][]ContextRef{}
		if batchSource, ok := s.ContextSource.(contextRefBatchSource); ok {
			refs, err := batchSource.ListContextRefsBatch(r.Context(), scope.TenantID, taskIDs, asOf)
			if err != nil {
				collabv1.WriteError(w, r, collabv1.ErrInternal())
				return
			}
			sourceRefs = refs
		} else {
			for _, taskID := range taskIDs {
				refs, err := s.ContextSource.ListContextRefs(r.Context(), scope.TenantID, taskID, asOf)
				if err != nil {
					collabv1.WriteError(w, r, collabv1.ErrInternal())
					return
				}
				sourceRefs[taskID] = refs
			}
		}
		for taskID, refs := range sourceRefs {
			c := candidatesByTask[strings.ToLower(strings.TrimSpace(taskID))]
			if c == nil {
				continue
			}
			for _, ref := range refs {
				normalized, ok := normalizeContextRef(ref, scope)
				if !ok || !collabv1.ScopeCovers(scope, normalized.Scope) {
					continue
				}
				c.refs[contextRefKey(normalized)] = normalized
			}
		}
	}
	authCache := map[string]bool{}
	authorizeRef := func(ref ContextRef) (bool, *collabv1.Error) {
		perm := ref.Permission
		if perm == "" {
			perm = contextPermissionForKind(ref.Kind)
		}
		key := string(perm) + "\x00" + cacheScopeKey(ref.Scope)
		if allowed, seen := authCache[key]; seen {
			return allowed, nil
		}
		allowed, err := s.Authorizer.CanAccessScope(r.Context(), id, perm, ref.Scope)
		if err != nil {
			return false, err
		}
		authCache[key] = allowed
		return allowed, nil
	}
	candidates := make([]optionCandidate, 0, len(candidatesByTask))
	for _, c := range candidatesByTask {
		allowedRefs := make([]ContextRef, 0, len(c.refs))
		for _, ref := range c.refs {
			allowed, authErr := authorizeRef(ref)
			if authErr != nil {
				collabv1.WriteError(w, r, collabv1.ErrInternal())
				return
			}
			if allowed {
				allowedRefs = append(allowedRefs, ref)
			}
		}
		if len(allowedRefs) == 0 {
			continue
		}
		sort.Slice(allowedRefs, func(i, j int) bool {
			if allowedRefs[i].Kind != allowedRefs[j].Kind {
				return allowedRefs[i].Kind < allowedRefs[j].Kind
			}
			if allowedRefs[i].ID != allowedRefs[j].ID {
				return allowedRefs[i].ID < allowedRefs[j].ID
			}
			return cacheScopeKey(allowedRefs[i].Scope) < cacheScopeKey(allowedRefs[j].Scope)
		})
		resolverKind, resolverID := contextAssociationTarget(allowedRefs[0])
		fallbackLabel := strings.TrimSpace(c.firstType)
		if fallbackLabel == "" {
			fallbackLabel = "task " + shortOptionID(c.taskID)
		}
		fallbackHint := joinOptionHints(shortOptionID(c.taskID), c.firstAt, c.firstType)
		candidates = append(candidates, newOptionCandidate("task", c.taskID, fallbackLabel, fallbackHint, resolverKind, resolverID, false))
	}
	s.finalizeOptionCandidates(r.Context(), w, r, id, scope, candidates, qText, page)
}

func eventTaskIDs(ev EventEnvelope) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 3)
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || !collabv1.ValidUUID(raw) || seen[strings.ToLower(raw)] {
			return
		}
		seen[strings.ToLower(raw)] = true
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

func (s *Service) resolveOptionLabelBatch(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, kind string, ids []string) map[string]OptionLabel {
	out := map[string]OptionLabel{}
	if s == nil || s.OptionLabels == nil || len(ids) == 0 {
		return out
	}
	labels, err := s.OptionLabels.ResolveOptionLabels(ctx, id, scope, kind, ids)
	if err != nil {
		return out
	}
	for key, label := range labels {
		out[key] = label
	}
	return out
}
