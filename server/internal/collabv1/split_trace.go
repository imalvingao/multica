package collabv1

import (
	"context"
	"fmt"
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
	case SplitTraceKindRun:
		return 4
	default:
		return 5
	}
}

// Trace returns the readable split graph around a requirement, epic, story or
// issue: the source, visible downstream epics/stories/issues and the visible
// ancestor chain. Origins recorded at confirmation are merged with the
// authoritative relationship rows so legacy and manually created objects are
// traced without depending on split_origin. For an issue root the chain runs
// issue -> work_link -> story -> epic -> requirement, which identifies the
// fixed baseline pinned by the story. Every node is authorized individually;
// unauthorized neighbors are omitted rather than leaked.
func (s *SplitService) Trace(ctx context.Context, ident Identity, kind, sourceID, cursor string, limit int, requested Scope) (*SplitTraceResponse, *Error) {
	if s == nil || s.resolver == nil || s.guard == nil {
		return nil, ErrInternal()
	}
	kind = strings.TrimSpace(kind)
	sourceID = strings.TrimSpace(sourceID)
	if kind != SplitSourceRequirement && kind != SplitSourceEpic && kind != SplitSourceStory && kind != SplitKindIssue {
		return nil, ErrInvalidField("kind", "kind must be requirement, epic, story or issue")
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
	if kind != SplitKindIssue {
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
		if issueErr := s.appendStoryIssueTrace(ctx, ident, story, &nodes, &edges, ""); issueErr != nil {
			return nil, issueErr
		}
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
	case SplitKindIssue:
		if s.Issues == nil || s.Stories == nil {
			return nil, ErrInternal()
		}
		issue, ierr := s.Issues.LookupIssue(ctx, ident.TenantID, sourceID)
		if ierr != nil {
			if ierr.Code == CodeNotFound {
				s.guard.AuditMissingSource(ctx, ident, kind, sourceID)
			}
			return nil, ierr
		}
		if issue.ID != sourceID || issue.TenantID != ident.TenantID {
			s.guard.AuditMissingSource(ctx, ident, kind, sourceID)
			return nil, withNotFoundField(ErrNotFound(), "issue")
		}
		if err := s.authorizeTraceIssue(ctx, ident, issue, requested); err != nil {
			return nil, err
		}
		links, linkErr := s.issueLinks(ctx, ident, issue)
		if linkErr != nil {
			return nil, linkErr
		}
		rootKind := SplitKindIssue
		hasPrimary := false
		for _, link := range links {
			if link.Primary {
				hasPrimary = true
				break
			}
		}
		if len(links) > 0 && !hasPrimary {
			rootKind = SplitKindSubIssue
		}
		nodes = append(nodes, splitIssueTraceNode(issue, rootKind))
		for _, link := range links {
			story, ok, serr := s.visibleTraceStoryForIssue(ctx, ident, issue, link)
			if serr != nil {
				return nil, serr
			}
			if !ok {
				continue
			}
			nodes = append(nodes, splitStoryTraceNode(story))
			edges = append(edges, SplitTraceEdge{
				From:    splitTraceNodeKey(rootKind, issue.ID),
				To:      splitTraceNodeKey(SplitKindStory, story.ID),
				Type:    "work_link",
				Primary: link.Primary,
			})
			if issueErr := s.appendStoryIssueTrace(ctx, ident, story, &nodes, &edges, issue.ID); issueErr != nil {
				return nil, issueErr
			}
			epic, eerr := s.Epics.GetByID(ctx, story.EpicID)
			if eerr != nil {
				if eerr.Status >= 500 {
					return nil, eerr
				}
				continue
			}
			if epic.Scope.TenantID != ident.TenantID {
				continue
			}
			allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermEpicRead, epicResourceMeta(epic))
			if authErr != nil {
				return nil, authErr
			}
			if !allowed {
				continue
			}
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
					reqAllowed, reqAuthErr := s.resolver.authorizeExistingTarget(ctx, ident, PermRequirementRead, splitRequirementResourceMeta(req))
					if reqAuthErr != nil {
						return nil, reqAuthErr
					}
					if reqAllowed {
						updatedAt = req.UpdatedAt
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

	nodes = dedupeTraceNodes(nodes)
	edges = dedupeTraceEdges(edges)
	if runErr := s.appendTraceRuns(ctx, ident, &nodes, &edges); runErr != nil {
		return nil, runErr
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

func splitIssueTraceNode(issue StoryIssue, kind string) SplitTraceNode {
	code := strings.TrimSpace(issue.Code)
	if code == "" {
		code = fmt.Sprintf("ISSUE-%d", issue.Number)
	}
	return SplitTraceNode{
		Kind:   kind,
		ID:     issue.ID,
		Code:   code,
		Title:  issue.Title,
		Rev:    issue.Rev,
		Status: issue.Status,
		URL:    "/issues/" + code,
	}
}

type splitIssueLinkLister interface {
	ListIssueLinks(ctx context.Context, tenantID, issueID string) ([]WorkLinkRecord, *Error)
}

// splitIssueRunLister resolves visible execution runs attached to issues. The
// upstream execution records are read-only summaries: trace never writes run,
// issue or requirement state back.
type splitIssueRunLister interface {
	ListEvidenceForIssues(ctx context.Context, tenantID string, issueIDs []string) (StoryUpstreamEvidence, *Error)
}

// appendTraceRuns attaches read-only run summary nodes to every visible issue
// or sub-issue node in the graph. Runs carry the issue URL, status and a
// synthetic RUN-... code so clients can render them without a second lookup;
// the edge type is "run" and never primary.
func (s *SplitService) appendTraceRuns(ctx context.Context, ident Identity, nodes *[]SplitTraceNode, edges *[]SplitTraceEdge) *Error {
	if s == nil || s.Issues == nil || nodes == nil || edges == nil {
		return nil
	}
	lister, ok := s.Issues.(splitIssueRunLister)
	if !ok || lister == nil {
		return nil
	}
	issueNodes := map[string]SplitTraceNode{}
	issueIDs := make([]string, 0)
	for _, node := range *nodes {
		if node.Kind != SplitKindIssue && node.Kind != SplitKindSubIssue {
			continue
		}
		if !ValidUUID(node.ID) {
			continue
		}
		if _, seen := issueNodes[node.ID]; seen {
			continue
		}
		issueNodes[node.ID] = node
		issueIDs = append(issueIDs, node.ID)
	}
	if len(issueIDs) == 0 {
		return nil
	}
	sort.Strings(issueIDs)
	evidence, lerr := lister.ListEvidenceForIssues(ctx, ident.TenantID, issueIDs)
	if lerr != nil {
		if lerr.Status >= 500 {
			return lerr
		}
		return nil
	}
	seenRuns := map[string]bool{}
	for _, run := range evidence.Runs {
		if !ValidUUID(run.ID) || seenRuns[run.ID] || run.TenantID != ident.TenantID {
			continue
		}
		parent, visible := issueNodes[run.IssueID]
		if !visible {
			continue
		}
		seenRuns[run.ID] = true
		*nodes = append(*nodes, SplitTraceNode{
			Kind:   SplitTraceKindRun,
			ID:     run.ID,
			Code:   splitTraceRunCode(run.ID),
			Title:  "run " + run.Status,
			Rev:    1,
			Status: run.Status,
			URL:    parent.URL,
		})
		*edges = append(*edges, SplitTraceEdge{
			From:    splitTraceNodeKey(parent.Kind, parent.ID),
			To:      splitTraceNodeKey(SplitTraceKindRun, run.ID),
			Type:    "run",
			Primary: false,
		})
	}
	return nil
}

func splitTraceRunCode(runID string) string {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(runID), "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "RUN-" + clean
}

// authorizeTraceIssue authorizes reading the issue root under the story read
// permission used for execution targets, including any requested scope check.
func (s *SplitService) authorizeTraceIssue(ctx context.Context, ident Identity, issue StoryIssue, requested Scope) *Error {
	if s == nil || s.guard == nil || s.guard.Authz == nil {
		return ErrInternal()
	}
	meta := storyIssueResourceMeta(issue)
	if requested.Kind == "" && requested.TenantID == "" && requested.WorkspaceID == "" && requested.ProjectID == "" {
		requested = meta.Scope
	}
	_, err := s.guard.Authz.AuthorizeObject(ctx, ident, PermStoryRead, requested, meta)
	return err
}

// issueLinks returns the authoritative work_link rows for an issue. The
// relation is read from the existing story_link table rather than copied.
func (s *SplitService) issueLinks(ctx context.Context, ident Identity, issue StoryIssue) ([]WorkLinkRecord, *Error) {
	lister, ok := s.Stories.(splitIssueLinkLister)
	if !ok || lister == nil {
		return []WorkLinkRecord{}, nil
	}
	links, err := lister.ListIssueLinks(ctx, ident.TenantID, issue.ID)
	if err != nil {
		return nil, err
	}
	out := make([]WorkLinkRecord, 0, len(links))
	for _, link := range links {
		if link.Scope.TenantID != ident.TenantID || link.IssueID != issue.ID || !ValidUUID(link.StoryID) {
			continue
		}
		out = append(out, link)
	}
	return out, nil
}

// visibleTraceStoryForIssue loads and authorizes the story behind one issue
// work_link edge without leaking hidden or out-of-scope stories.
func (s *SplitService) visibleTraceStoryForIssue(ctx context.Context, ident Identity, issue StoryIssue, link WorkLinkRecord) (StoryRecord, bool, *Error) {
	story, err := s.Stories.GetByID(ctx, link.StoryID)
	if err != nil {
		if err.Status >= 500 {
			return StoryRecord{}, false, err
		}
		return StoryRecord{}, false, nil
	}
	if story.Scope.TenantID != ident.TenantID || !ScopeCovers(story.Scope, issue.Scope()) {
		return StoryRecord{}, false, nil
	}
	allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermStoryRead, storyResourceMeta(story))
	if authErr != nil {
		return StoryRecord{}, false, authErr
	}
	return story, allowed, nil
}

// appendStoryIssueTrace adds visible linked issues and work_link edges under
// one visible story. skipIssueID excludes the issue already appended as the
// trace root so it is not duplicated.
func (s *SplitService) appendStoryIssueTrace(ctx context.Context, ident Identity, story StoryRecord, nodes *[]SplitTraceNode, edges *[]SplitTraceEdge, skipIssueID string) *Error {
	if s.Issues == nil || s.Stories == nil {
		return nil
	}
	lister, ok := s.Stories.(splitStoryLinkLister)
	if !ok || lister == nil {
		return nil
	}
	links, err := lister.ListLinks(ctx, story.Scope.TenantID, story.ID)
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.IssueID == "" || !ValidUUID(link.IssueID) {
			continue
		}
		if skipIssueID != "" && link.IssueID == skipIssueID {
			continue
		}
		issue, lookErr := s.Issues.LookupIssue(ctx, story.Scope.TenantID, link.IssueID)
		if lookErr != nil {
			if lookErr.Status >= 500 {
				return lookErr
			}
			continue
		}
		if issue.ID != link.IssueID || issue.TenantID != story.Scope.TenantID {
			continue
		}
		if !ScopeCovers(story.Scope, issue.Scope()) {
			continue
		}
		allowed, authErr := s.resolver.authorizeExistingTarget(ctx, ident, PermStoryRead, storyIssueResourceMeta(issue))
		if authErr != nil {
			return authErr
		}
		if !allowed {
			continue
		}
		issueKind := SplitKindSubIssue
		if link.Primary {
			issueKind = SplitKindIssue
		}
		*nodes = append(*nodes, splitIssueTraceNode(issue, issueKind))
		*edges = append(*edges, SplitTraceEdge{
			From:    splitTraceNodeKey(issueKind, issue.ID),
			To:      splitTraceNodeKey(SplitKindStory, story.ID),
			Type:    "work_link",
			Primary: link.Primary,
		})
	}
	return nil
}

func dedupeTraceNodes(in []SplitTraceNode) []SplitTraceNode {
	seen := make(map[string]bool, len(in))
	out := make([]SplitTraceNode, 0, len(in))
	for _, node := range in {
		key := splitTraceNodeKey(node.Kind, node.ID)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, node)
	}
	return out
}

func dedupeTraceEdges(in []SplitTraceEdge) []SplitTraceEdge {
	seen := make(map[string]bool, len(in))
	out := make([]SplitTraceEdge, 0, len(in))
	for _, edge := range in {
		key := edge.From + "|" + edge.To + "|" + edge.Type
		if edge.Primary {
			key += "|primary"
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, edge)
	}
	return out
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
		if issueErr := s.appendStoryIssueTrace(ctx, ident, story, nodes, edges, ""); issueErr != nil {
			return issueErr
		}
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
