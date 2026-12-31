package collabv1

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	splitTraceDefaultLimit = 50
	splitTraceMaxLimit     = 500
)

func splitTraceNodeKey(kind, id string) string { return kind + "/" + id }

func splitTraceKindRank(kind string) int {
	switch kind {
	case SplitSourceRequirement:
		return 0
	case SplitKindEpic:
		return 1
	case SplitKindStory:
		return 2
	case SplitKindIssue, SplitKindSubIssue:
		return 3
	default:
		return 4
	}
}

// Trace returns the readable split graph around a requirement, epic or story:
// the source, its visible downstream epics/stories and the visible ancestor
// chain. Origins recorded at confirmation are merged with the authoritative
// relationship rows so legacy and manually created objects are traced without
// depending on split_origin. Every node is authorized individually;
// unauthorized neighbors are omitted rather than leaked.
func (s *SplitService) Trace(ctx context.Context, ident Identity, kind, sourceID, cursor string, limit int, requested Scope) (*SplitTraceResponse, *Error) {
	if s == nil || s.resolver == nil || s.guard == nil {
		return nil, ErrInternal()
	}
	kind = strings.TrimSpace(kind)
	sourceID = strings.TrimSpace(sourceID)
	if kind != SplitSourceRequirement && kind != SplitSourceEpic && kind != SplitSourceStory {
		return nil, ErrInvalidField("kind", "kind must be requirement, epic or story")
	}
	if sourceID == "" {
		return nil, ErrInvalidField("id", "id must be a UUID")
	}
	if !ValidUUID(sourceID) {
		return nil, ErrInvalidField("id", "id must be a UUID")
	}
	cursor = strings.TrimSpace(cursor)
	offset := 0
	if cursor != "" {
		parsed, perr := strconv.Atoi(cursor)
		if perr != nil || parsed < 0 {
			return nil, ErrInvalidField("cursor", "cursor is invalid")
		}
		offset = parsed
	}
	if limit <= 0 {
		limit = splitTraceDefaultLimit
	}
	if limit > splitTraceMaxLimit {
		limit = splitTraceMaxLimit
	}
	base, err := s.resolver.LoadBase(ctx, ident, kind, sourceID)
	if err != nil {
		if err.Code == CodeNotFound {
			s.guard.AuditMissingSource(ctx, ident, kind, sourceID)
		}
		return nil, err
	}
	if err := s.guard.AuthorizeSourceRead(ctx, ident, &base, requested); err != nil {
		return nil, err
	}

	nodes := []SplitTraceNode{}
	edges := []SplitTraceEdge{}
	var updatedAt time.Time
	progressKind, progressSubject, progressBaseline, progressTemplateID := "", "", "", ""
	switch kind {
	case SplitSourceRequirement:
		if s.Requirements == nil || s.Epics == nil {
			return nil, ErrInternal()
		}
		req, rerr := s.Requirements.GetByID(ctx, sourceID)
		if rerr != nil {
			return nil, rerr
		}
		if req.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		updatedAt = req.UpdatedAt
		progressKind, progressSubject, progressBaseline, progressTemplateID = SplitSourceRequirement, req.ID, req.CurrentBaseline, req.TemplateID
		nodes = append(nodes, splitRequirementTraceNode(req))
		epics, eerr := s.visibleRequirementEpics(ctx, ident, req)
		if eerr != nil {
			return nil, eerr
		}
		for _, epic := range epics {
			nodes = append(nodes, splitEpicTraceNode(epic))
			edges = append(edges, SplitTraceEdge{
				From:    splitTraceNodeKey(SplitKindEpic, epic.ID),
				To:      splitTraceNodeKey(SplitSourceRequirement, req.ID),
				Type:    "requirement_epic",
				Primary: true,
			})
			if storyErr := s.appendEpicStoryTrace(ctx, ident, epic, &nodes, &edges, ""); storyErr != nil {
				return nil, storyErr
			}
		}
	case SplitSourceEpic:
		if s.Epics == nil || s.Requirements == nil {
			return nil, ErrInternal()
		}
		epic, eerr := s.Epics.GetByID(ctx, sourceID)
		if eerr != nil {
			return nil, eerr
		}
		if epic.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		updatedAt = epic.UpdatedAt
		progressKind, progressSubject, progressBaseline = SplitKindEpic, epic.ID, epic.BaselineID
		// The epic root is already authorized through AuthorizeSourceRead.
		nodes = append(nodes, splitEpicTraceNode(epic))
		if storyErr := s.appendEpicStoryTrace(ctx, ident, epic, &nodes, &edges, ""); storyErr != nil {
			return nil, storyErr
		}
		if ValidUUID(epic.RequirementID) {
			req, rerr := s.Requirements.GetByID(ctx, epic.RequirementID)
			if rerr != nil {
				if rerr.Status >= 500 {
					return nil, rerr
				}
			} else if req.Scope.TenantID == ident.TenantID {
				progressTemplateID = req.TemplateID
				allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermRequirementRead, splitRequirementResourceMeta(req))
				if authErr != nil {
					return nil, authErr
				}
				if allowed {
					nodes = append(nodes, splitRequirementTraceNode(req))
					epics, listErr := s.visibleRequirementEpics(ctx, ident, req)
					if listErr != nil {
						return nil, listErr
					}
					for _, sibling := range epics {
						if sibling.ID == epic.ID {
							continue
						}
						nodes = append(nodes, splitEpicTraceNode(sibling))
						edges = append(edges, SplitTraceEdge{
							From:    splitTraceNodeKey(SplitKindEpic, sibling.ID),
							To:      splitTraceNodeKey(SplitSourceRequirement, req.ID),
							Type:    "requirement_epic",
							Primary: true,
						})
					}
					edges = append(edges, SplitTraceEdge{
						From:    splitTraceNodeKey(SplitKindEpic, epic.ID),
						To:      splitTraceNodeKey(SplitSourceRequirement, req.ID),
						Type:    "requirement_epic",
						Primary: true,
					})
				}
			}
		}
	case SplitSourceStory:
		if s.Stories == nil || s.Epics == nil || s.Requirements == nil {
			return nil, ErrInternal()
		}
		story, serr := s.Stories.GetByID(ctx, sourceID)
		if serr != nil {
			return nil, serr
		}
		if story.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		updatedAt = story.UpdatedAt
		// The story root is already authorized through AuthorizeSourceRead.
		nodes = append(nodes, splitStoryTraceNode(story))
		epic, eerr := s.Epics.GetByID(ctx, story.EpicID)
		if eerr != nil {
			if eerr.Status >= 500 {
				return nil, eerr
			}
		} else if epic.Scope.TenantID == ident.TenantID {
			progressKind, progressSubject, progressBaseline = SplitKindEpic, epic.ID, epic.BaselineID
			allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermEpicRead, epicResourceMeta(epic))
			if authErr != nil {
				return nil, authErr
			}
			if allowed {
				nodes = append(nodes, splitEpicTraceNode(epic))
				edges = append(edges, SplitTraceEdge{
					From:    splitTraceNodeKey(SplitKindStory, story.ID),
					To:      splitTraceNodeKey(SplitKindEpic, epic.ID),
					Type:    "epic_story",
					Primary: true,
				})
				if storyErr := s.appendEpicStoryTrace(ctx, ident, epic, &nodes, &edges, story.ID); storyErr != nil {
					return nil, storyErr
				}
				if ValidUUID(epic.RequirementID) {
					req, rerr := s.Requirements.GetByID(ctx, epic.RequirementID)
					if rerr != nil {
						if rerr.Status >= 500 {
							return nil, rerr
						}
					} else if req.Scope.TenantID == ident.TenantID {
						progressTemplateID = req.TemplateID
						reqAllowed, reqAuthErr := s.resolver.authorizeExistingTarget(ctx, ident, PermRequirementRead, splitRequirementResourceMeta(req))
						if reqAuthErr != nil {
							return nil, reqAuthErr
						}
						if reqAllowed {
							nodes = append(nodes, splitRequirementTraceNode(req))
							edges = append(edges, SplitTraceEdge{
								From:    splitTraceNodeKey(SplitKindEpic, epic.ID),
								To:      splitTraceNodeKey(SplitSourceRequirement, req.ID),
								Type:    "requirement_epic",
								Primary: true,
							})
						}
					}
				}
			}
		}
	}

	sort.Slice(nodes, func(i, j int) bool {
		ri, rj := splitTraceKindRank(nodes[i].Kind), splitTraceKindRank(nodes[j].Kind)
		if ri != rj {
			return ri < rj
		}
		return nodes[i].ID < nodes[j].ID
	})
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		return edges[i].Type < edges[j].Type
	})

	// Edges are already restricted to authorized nodes while the graph is
	// built. Pagination slices nodes; an edge stays visible on every page that
	// contains either endpoint so cross-page edges (for example an epic whose
	// requirement anchor is on an earlier page, or an edge incident to the
	// requirement on the first page) are never dropped.
	authorized := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		authorized[splitTraceNodeKey(node.Kind, node.ID)] = true
	}
	nextCursor := ""
	if offset >= len(nodes) {
		nodes = []SplitTraceNode{}
	} else {
		end := offset + limit
		if end < len(nodes) {
			nextCursor = strconv.Itoa(end)
			nodes = nodes[offset:end]
		} else {
			nodes = nodes[offset:]
		}
	}
	onPage := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		onPage[splitTraceNodeKey(node.Kind, node.ID)] = true
	}
	visibleEdges := make([]SplitTraceEdge, 0, len(edges))
	for _, edge := range edges {
		if !authorized[edge.From] || !authorized[edge.To] {
			continue
		}
		if onPage[edge.From] || onPage[edge.To] {
			visibleEdges = append(visibleEdges, edge)
		}
	}
	if updatedAt.IsZero() {
		updatedAt = splitNow(s.Now)
	}
	progress := SplitTraceProgress{
		Value:      SplitProgressPending,
		UpdatedAt:  formatTime(updatedAt),
		SyncStatus: SyncStatusPending,
	}
	policyDisabled := false
	if s.Policies != nil && progressKind != "" && ValidUUID(progressTemplateID) {
		_, cfg, perr := s.Policies.LatestPolicy(ctx, ident.TenantID, progressTemplateID)
		if perr != nil {
			return nil, perr
		}
		if !splitResolvePolicy(cfg).Enabled {
			policyDisabled = true
			progress.SyncStatus = SplitSyncStatusDisabled
		}
	}
	if s.Progress != nil && progressKind != "" && ValidUUID(progressSubject) && ValidUUID(progressBaseline) {
		rec, ok, perr := s.Progress.GetProgress(ctx, ident.TenantID, progressKind, progressSubject, progressBaseline)
		if perr != nil {
			return nil, perr
		}
		if ok {
			progress.Value = rec.Value
			progress.UpdatedAt = formatTime(rec.UpdatedAt)
			if !policyDisabled {
				progress.SyncStatus = SyncStatusSuccess
			}
		}
	}
	return &SplitTraceResponse{
		Nodes:      nodes,
		Edges:      visibleEdges,
		Progress:   progress,
		NextCursor: nextCursor,
	}, nil
}

func splitRequirementResourceMeta(rec RequirementRecord) *ResourceMeta {
	state := rec.State
	if rec.Archived() {
		state = "archived"
	}
	return &ResourceMeta{ID: rec.ID, Kind: SplitSourceRequirement, Subtype: rec.Type, Scope: rec.Scope, State: state, Rev: rec.Rev}
}

func splitRequirementTraceNode(rec RequirementRecord) SplitTraceNode {
	status := rec.State
	if rec.Archived() {
		status = "archived"
	}
	return SplitTraceNode{
		Kind:   SplitSourceRequirement,
		ID:     rec.ID,
		Code:   splitRequirementCodeForID(rec.ID),
		Title:  rec.Title,
		Rev:    rec.Rev,
		Status: status,
		URL:    "/collab/requirements/" + rec.ID,
	}
}

func splitEpicTraceNode(rec EpicRecord) SplitTraceNode {
	status := rec.State
	if rec.Archived() {
		status = "archived"
	}
	code := rec.Code
	if strings.TrimSpace(code) == "" {
		code = epicCodeForID(rec.ID)
	}
	return SplitTraceNode{
		Kind:   SplitKindEpic,
		ID:     rec.ID,
		Code:   code,
		Title:  rec.Title,
		Rev:    rec.Rev,
		Status: status,
		URL:    "/collab/epics/" + rec.ID,
	}
}

func splitStoryTraceNode(rec StoryRecord) SplitTraceNode {
	status := rec.State
	if rec.Archived() {
		status = "archived"
	}
	return SplitTraceNode{
		Kind:   SplitKindStory,
		ID:     rec.ID,
		Code:   storyCodeForID(rec.ID),
		Title:  rec.Title,
		Rev:    rec.Rev,
		Status: status,
		URL:    "/collab/stories/" + rec.ID,
	}
}

// appendEpicStoryTrace adds the visible stories under one epic and their
// epic_story edges. skipStoryID excludes a story already appended as the trace
// root so it is not duplicated.
func (s *SplitService) appendEpicStoryTrace(ctx context.Context, ident Identity, epic EpicRecord, nodes *[]SplitTraceNode, edges *[]SplitTraceEdge, skipStoryID string) *Error {
	stories, err := s.visibleEpicStories(ctx, ident, epic)
	if err != nil {
		return err
	}
	for _, story := range stories {
		if skipStoryID != "" && story.ID == skipStoryID {
			continue
		}
		*nodes = append(*nodes, splitStoryTraceNode(story))
		*edges = append(*edges, SplitTraceEdge{
			From:    splitTraceNodeKey(SplitKindStory, story.ID),
			To:      splitTraceNodeKey(SplitKindEpic, epic.ID),
			Type:    "epic_story",
			Primary: true,
		})
	}
	return nil
}

// visibleEpicStories merges split origins with the authoritative story
// relation rows and filters each story through the caller's read permission.
func (s *SplitService) visibleEpicStories(ctx context.Context, ident Identity, epic EpicRecord) ([]StoryRecord, *Error) {
	if s.Stories == nil {
		return []StoryRecord{}, nil
	}
	byID := map[string]StoryRecord{}
	if reader, ok := s.Batches.(SplitOriginReader); ok && reader != nil {
		origins, oerr := reader.ListOrigins(ctx, SplitOriginQuery{
			Scope:      epic.Scope,
			ParentKind: SplitKindEpic,
			ParentID:   epic.ID,
			Kind:       SplitKindStory,
			Limit:      splitTraceMaxLimit,
		})
		if oerr != nil {
			return nil, oerr
		}
		for _, origin := range origins {
			if !ValidUUID(origin.TargetID) {
				continue
			}
			if _, seen := byID[origin.TargetID]; seen {
				continue
			}
			story, gerr := s.Stories.GetByID(ctx, origin.TargetID)
			if gerr != nil {
				if gerr.Status >= 500 {
					return nil, gerr
				}
				continue
			}
			if story.Scope.TenantID != ident.TenantID || story.EpicID != epic.ID {
				continue
			}
			byID[story.ID] = story
		}
	}
	legacy, lerr := s.Stories.List(ctx, epic.Scope.TenantID, epic.Scope, StoryFilter{EpicID: epic.ID})
	if lerr != nil {
		return nil, lerr
	}
	for _, story := range legacy {
		if story.Scope.TenantID != ident.TenantID {
			continue
		}
		if _, seen := byID[story.ID]; seen {
			continue
		}
		byID[story.ID] = story
	}
	out := make([]StoryRecord, 0, len(byID))
	for _, story := range byID {
		allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermStoryRead, storyResourceMeta(story))
		if authErr != nil {
			return nil, authErr
		}
		if allowed {
			out = append(out, story)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// visibleRequirementEpics merges split origins with the authoritative epic
// relation rows and filters each epic through the caller's read permission.
func (s *SplitService) visibleRequirementEpics(ctx context.Context, ident Identity, req RequirementRecord) ([]EpicRecord, *Error) {
	byID := map[string]EpicRecord{}
	if reader, ok := s.Batches.(SplitOriginReader); ok && reader != nil {
		origins, oerr := reader.ListOrigins(ctx, SplitOriginQuery{
			Scope:      req.Scope,
			ParentKind: SplitSourceRequirement,
			ParentID:   req.ID,
			Kind:       SplitKindEpic,
			Limit:      splitTraceMaxLimit,
		})
		if oerr != nil {
			return nil, oerr
		}
		for _, origin := range origins {
			if !ValidUUID(origin.TargetID) {
				continue
			}
			if _, seen := byID[origin.TargetID]; seen {
				continue
			}
			epic, gerr := s.Epics.GetByID(ctx, origin.TargetID)
			if gerr != nil {
				if gerr.Status >= 500 {
					return nil, gerr
				}
				continue
			}
			if epic.Scope.TenantID != ident.TenantID || epic.RequirementID != req.ID {
				continue
			}
			byID[epic.ID] = epic
		}
	}
	legacy, lerr := s.Epics.List(ctx, req.Scope.TenantID, req.Scope, EpicFilter{RequirementID: req.ID})
	if lerr != nil {
		return nil, lerr
	}
	for _, epic := range legacy {
		if epic.Scope.TenantID != ident.TenantID {
			continue
		}
		if _, seen := byID[epic.ID]; seen {
			continue
		}
		byID[epic.ID] = epic
	}
	out := make([]EpicRecord, 0, len(byID))
	for _, epic := range byID {
		allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermEpicRead, epicResourceMeta(epic))
		if authErr != nil {
			return nil, authErr
		}
		if allowed {
			out = append(out, epic)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
