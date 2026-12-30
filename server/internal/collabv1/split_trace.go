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

// Trace returns the readable split graph around a requirement or epic: the
// source, its visible downstream epics and (for an epic) the visible
// requirement ancestor. Origins recorded at confirmation are merged with the
// authoritative relationship rows so legacy and manually created objects are
// traced without depending on split_origin. Every node is authorized
// individually; unauthorized neighbors are omitted rather than leaked.
func (s *SplitService) Trace(ctx context.Context, ident Identity, kind, sourceID, cursor string, limit int, requested Scope) (*SplitTraceResponse, *Error) {
	if s == nil || s.resolver == nil || s.guard == nil {
		return nil, ErrInternal()
	}
	kind = strings.TrimSpace(kind)
	sourceID = strings.TrimSpace(sourceID)
	if kind != SplitSourceRequirement && kind != SplitSourceEpic {
		return nil, ErrInvalidField("kind", "kind must be requirement or epic")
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
		// The epic root is already authorized through AuthorizeSourceRead.
		nodes = append(nodes, splitEpicTraceNode(epic))
		if ValidUUID(epic.RequirementID) {
			req, rerr := s.Requirements.GetByID(ctx, epic.RequirementID)
			if rerr != nil {
				if rerr.Status >= 500 {
					return nil, rerr
				}
			} else if req.Scope.TenantID == ident.TenantID {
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
	return &SplitTraceResponse{
		Nodes: nodes,
		Edges: visibleEdges,
		Progress: SplitTraceProgress{
			Value:      "pending",
			UpdatedAt:  formatTime(updatedAt),
			SyncStatus: SyncStatusPending,
		},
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
