package handler

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// collabSplitIssuePort adapts the execution-side IssueService.CreateIssueTx
// port to the collabv1 split and legacy generate_issue paths. It never calls
// the self-committing IssueService.Create method.
type collabSplitIssuePort struct {
	h *Handler
}

func newCollabSplitIssuePort(h *Handler) *collabSplitIssuePort {
	return &collabSplitIssuePort{h: h}
}

func splitIssueParseUUID(field, raw string) (pgtype.UUID, *collabv1.Error) {
	raw = strings.TrimSpace(raw)
	id, err := util.ParseUUID(raw)
	if err != nil {
		return pgtype.UUID{}, collabv1.ErrInvalidField(field, field+" must be a UUID")
	}
	return id, nil
}

func splitIssueError(err error) *collabv1.Error {
	if err == nil {
		return nil
	}
	var tooLong *fieldlimit.TooLongError
	if errors.As(err, &tooLong) {
		return collabv1.ErrInvalidField("description", err.Error())
	}
	var propertyErr *service.IssuePropertyValidationError
	if errors.As(err, &propertyErr) {
		return collabv1.ErrInvalidField("properties", propertyErr.Message)
	}
	switch {
	case errors.Is(err, service.ErrActiveDuplicate):
		return collabv1.ErrSplitAlreadyLinked("an active issue with the same title already exists", "title")
	case errors.Is(err, service.ErrParentIssueNotFound):
		return collabv1.ErrInvalidField("parent_issue_id", "parent issue not found in this workspace")
	case errors.Is(err, service.ErrProjectNotFound):
		return collabv1.ErrInvalidField("project_id", "project not found in this workspace")
	case errors.Is(err, service.ErrProjectArchived):
		return collabv1.ErrInvalidEdge("project is archived; restore it before adding issues")
	case errors.Is(err, service.ErrIssueLabelNotFound):
		return collabv1.ErrInvalidField("labels", "issue label not found in this workspace")
	case errors.Is(err, service.ErrIssuePropertiesTooLarge):
		return collabv1.ErrInvalidField("properties", err.Error())
	case errors.Is(err, service.ErrIssueStatusUnavailable):
		return collabv1.ErrRevConflict("issue status is no longer available")
	default:
		return collabv1.ErrInternal()
	}
}

// createIssueTx applies the existing issue-creation transaction body inside
// the caller's open transaction, then attaches validated follower suggestions
// and resolves the workspace-scoped human-readable issue code.
func (p *collabSplitIssuePort) createIssueTx(ctx context.Context, tx pgx.Tx, req collabv1.SplitIssueCreateRequest) (collabv1.SplitIssueCreateResult, *collabv1.Error) {
	if p == nil || p.h == nil || p.h.IssueService == nil || tx == nil {
		return collabv1.SplitIssueCreateResult{}, collabv1.ErrSplitPortUnavailable(collabv1.SplitKindIssue)
	}
	wsID, perr := splitIssueParseUUID("workspace_id", req.WorkspaceID)
	if perr != nil {
		return collabv1.SplitIssueCreateResult{}, perr
	}
	creatorID, perr := splitIssueParseUUID("creator_id", req.CreatorID)
	if perr != nil {
		return collabv1.SplitIssueCreateResult{}, perr
	}
	var projectID pgtype.UUID
	if strings.TrimSpace(req.ProjectID) != "" {
		projectID, perr = splitIssueParseUUID("project_id", req.ProjectID)
		if perr != nil {
			return collabv1.SplitIssueCreateResult{}, perr
		}
	}
	var assigneeID pgtype.UUID
	var assigneeType pgtype.Text
	if strings.TrimSpace(req.AssigneeType) != "" || strings.TrimSpace(req.AssigneeID) != "" {
		assignee := ""
		switch req.AssigneeType {
		case collabv1.SplitOwnerTypeUser:
			// Split nodes call human owners "user"; the issue table stores the
			// workspace-member assignee as "member".
			assignee = "member"
		case collabv1.SplitOwnerTypeAgent:
			assignee = "agent"
		default:
			return collabv1.SplitIssueCreateResult{}, collabv1.ErrInvalidField("assignee_type", "assignee type must be user or agent")
		}
		assigneeType = pgtype.Text{String: assignee, Valid: true}
		if strings.TrimSpace(req.AssigneeID) != "" {
			assigneeID, perr = splitIssueParseUUID("assignee_id", req.AssigneeID)
			if perr != nil {
				return collabv1.SplitIssueCreateResult{}, perr
			}
		}
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "todo"
	}
	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = "none"
	}
	description := pgtype.Text{String: req.Description, Valid: req.Description != ""}
	res, err := p.h.IssueService.CreateIssueTx(ctx, tx, service.IssueCreateParams{
		WorkspaceID:  wsID,
		Title:        req.Title,
		Description:  description,
		Status:       status,
		Priority:     priority,
		AssigneeType: assigneeType,
		AssigneeID:   assigneeID,
		CreatorType:  "member",
		CreatorID:    creatorID,
		ProjectID:    projectID,
	}, service.IssueCreateOpts{SuppressRun: true})
	if err != nil {
		return collabv1.SplitIssueCreateResult{}, splitIssueError(err)
	}
	issue := res.Issue
	for _, follower := range req.Followers {
		followerID, ferr := splitIssueParseUUID("followers", follower)
		if ferr != nil {
			return collabv1.SplitIssueCreateResult{}, ferr
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.issue_subscriber (issue_id, user_type, user_id, reason)
			VALUES ($1::uuid, 'member', $2::uuid, 'manual')
			ON CONFLICT (issue_id, user_type, user_id) DO NOTHING`, issue.ID, followerID); err != nil {
			return collabv1.SplitIssueCreateResult{}, collabv1.ErrInternal()
		}
	}
	var prefix, name string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(issue_prefix, ''), COALESCE(name, '')
		FROM public.workspace WHERE id = $1::uuid`, issue.WorkspaceID).Scan(&prefix, &name); err != nil {
		return collabv1.SplitIssueCreateResult{}, collabv1.ErrInternal()
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = legacyIssuePrefixFromName(name)
	}
	result := collabv1.SplitIssueCreateResult{
		ID:          uuidToString(issue.ID),
		Code:        prefix + "-" + itoa32(issue.Number),
		Number:      int(issue.Number),
		WorkspaceID: uuidToString(issue.WorkspaceID),
		Title:       issue.Title,
		Status:      issue.Status,
		Priority:    issue.Priority,
		Rev:         issue.Revision,
	}
	if issue.ProjectID.Valid {
		result.ProjectID = uuidToString(issue.ProjectID)
	}
	if issue.AssigneeType.Valid {
		result.AssigneeType = issue.AssigneeType.String
	}
	if issue.AssigneeID.Valid {
		result.AssigneeID = uuidToString(issue.AssigneeID)
	}
	if issue.ParentIssueID.Valid {
		result.ParentIssueID = uuidToString(issue.ParentIssueID)
	}
	return result, nil
}

func itoa32(n int32) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// CreateIssueTx implements collabv1.SplitIssueTxPort inside an outer split
// confirmation transaction.
func (p *collabSplitIssuePort) CreateIssueTx(ctx context.Context, tx pgx.Tx, req collabv1.SplitIssueCreateRequest) (collabv1.SplitIssueCreateResult, *collabv1.Error) {
	req.SuppressRun = true
	return p.createIssueTx(ctx, tx, req)
}

func splitStoryIssueFromCreate(tenantID string, created collabv1.SplitIssueCreateResult) collabv1.StoryIssue {
	return collabv1.StoryIssue{
		ID:           created.ID,
		TenantID:     tenantID,
		WorkspaceID:  created.WorkspaceID,
		ProjectID:    created.ProjectID,
		Title:        created.Title,
		Status:       created.Status,
		Number:       created.Number,
		Code:         created.Code,
		Rev:          created.Rev,
		AssigneeType: created.AssigneeType,
		AssigneeID:   created.AssigneeID,
	}
}

// CreateUnassignedIssueTx implements the transaction-aware legacy
// generate_issue creator inside the caller's story dispatch transaction.
func (p *collabSplitIssuePort) CreateUnassignedIssueTx(ctx context.Context, tx pgx.Tx, tenantID, actorID string, scope collabv1.Scope, title, description string) (collabv1.StoryIssue, *collabv1.Error) {
	if p == nil || p.h == nil || p.h.IssueService == nil || tx == nil {
		return collabv1.StoryIssue{}, collabv1.ErrSplitPortUnavailable(collabv1.SplitKindIssue)
	}
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(tenantID) != strings.TrimSpace(scope.TenantID) {
		return collabv1.StoryIssue{}, collabv1.ErrScopeMismatch("issue creation is outside the story tenant")
	}
	created, cerr := p.CreateIssueTx(ctx, tx, collabv1.SplitIssueCreateRequest{
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Title:       title,
		Description: description,
		Status:      "todo",
		Priority:    "none",
		CreatorID:   actorID,
	})
	if cerr != nil {
		return collabv1.StoryIssue{}, cerr
	}
	return splitStoryIssueFromCreate(tenantID, created), nil
}

// CreateUnassignedIssue implements the legacy generate_issue creator on top
// of the same transactional CreateIssueTx port, inside its own transaction
// when no outer story transaction context is available.
func (p *collabSplitIssuePort) CreateUnassignedIssue(ctx context.Context, tenantID, actorID string, scope collabv1.Scope, title, description string) (collabv1.StoryIssue, *collabv1.Error) {
	if p == nil || p.h == nil || p.h.IssueService == nil || p.h.TxStarter == nil {
		return collabv1.StoryIssue{}, collabv1.ErrSplitPortUnavailable(collabv1.SplitKindIssue)
	}
	tx, err := p.h.TxStarter.Begin(ctx)
	if err != nil {
		return collabv1.StoryIssue{}, collabv1.ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, cerr := p.CreateUnassignedIssueTx(ctx, tx, tenantID, actorID, scope, title, description)
	if cerr != nil {
		return collabv1.StoryIssue{}, cerr
	}
	if err := tx.Commit(ctx); err != nil {
		return collabv1.StoryIssue{}, collabv1.ErrInternal()
	}
	return created, nil
}

// collabStoryUpstream bundles the read-only upstream projection with the safe
// generate_issue creator port so legacy dispatch uses the same CreateIssueTx
// path without calling the self-committing Create method.
type collabStoryUpstream struct {
	*collabv1.PGStoryUpstreamPort
	creator *collabSplitIssuePort
}

func (u *collabStoryUpstream) CreateUnassignedIssue(ctx context.Context, tenantID, actorID string, scope collabv1.Scope, title, description string) (collabv1.StoryIssue, *collabv1.Error) {
	if u == nil || u.creator == nil {
		return collabv1.StoryIssue{}, collabv1.ErrSplitPortUnavailable(collabv1.SplitKindIssue)
	}
	return u.creator.CreateUnassignedIssue(ctx, tenantID, actorID, scope, title, description)
}

func (u *collabStoryUpstream) CreateUnassignedIssueTx(ctx context.Context, tx pgx.Tx, tenantID, actorID string, scope collabv1.Scope, title, description string) (collabv1.StoryIssue, *collabv1.Error) {
	if u == nil || u.creator == nil {
		return collabv1.StoryIssue{}, collabv1.ErrSplitPortUnavailable(collabv1.SplitKindIssue)
	}
	return u.creator.CreateUnassignedIssueTx(ctx, tx, tenantID, actorID, scope, title, description)
}

var (
	_ collabv1.StoryIssueCreator      = (*collabSplitIssuePort)(nil)
	_ collabv1.StoryIssueCreatorTx    = (*collabSplitIssuePort)(nil)
	_ collabv1.StoryIssueCreator      = (*collabStoryUpstream)(nil)
	_ collabv1.StoryIssueCreatorTx    = (*collabStoryUpstream)(nil)
	_ collabv1.SplitIssueTxPort       = (*collabSplitIssuePort)(nil)
	_ collabv1.SplitIssueProjectGuard = (*collabSplitIssueProjectGuard)(nil)
)

// collabSplitIssueProjectGuard checks issue project permission and scope
// containment during split write authorization. It never widens the source
// scope and hides projects the actor cannot see.
type collabSplitIssueProjectGuard struct {
	h *Handler
}

func newCollabSplitIssueProjectGuard(h *Handler) *collabSplitIssueProjectGuard {
	return &collabSplitIssueProjectGuard{h: h}
}

func (g *collabSplitIssueProjectGuard) AuthorizeIssueTarget(ctx context.Context, ident collabv1.Identity, source collabv1.SplitResolvedSource, projectID string) *collabv1.Error {
	if g == nil || g.h == nil || g.h.DB == nil || g.h.Queries == nil {
		return collabv1.ErrInternal()
	}
	tenantID := strings.TrimSpace(source.Scope.TenantID)
	workspaceID := strings.TrimSpace(source.Scope.WorkspaceID)
	if !collabv1.ValidUUID(tenantID) || !collabv1.ValidUUID(workspaceID) {
		return collabv1.ErrInvalidField("scope", "valid scope is required")
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return collabv1.ErrInvalidField("scope", "valid scope is required")
	}
	var wsTenant string
	err = g.h.DB.QueryRow(ctx, `SELECT tenant_id::text FROM public.workspace WHERE id = $1::uuid`, wsUUID).Scan(&wsTenant)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && wsTenant != tenantID) {
		return collabv1.ErrNotFound()
	}
	if err != nil {
		return collabv1.ErrInternal()
	}
	targetProject := strings.TrimSpace(projectID)
	if targetProject == "" && source.Scope.Kind == collabv1.ScopeKindProject {
		targetProject = strings.TrimSpace(source.Scope.ProjectID)
	}
	if targetProject == "" {
		return nil
	}
	if !collabv1.ValidUUID(targetProject) {
		return collabv1.ErrInvalidField("project_id", "project id must be a UUID")
	}
	if source.Scope.Kind == collabv1.ScopeKindProject && source.Scope.ProjectID != "" && targetProject != source.Scope.ProjectID {
		return collabv1.ErrScopeMismatch("issue target project must match the source project")
	}
	projectUUID, err := util.ParseUUID(targetProject)
	if err != nil {
		return collabv1.ErrInvalidField("project_id", "project id must be a UUID")
	}
	project, perr := g.h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID: projectUUID, WorkspaceID: wsUUID,
	})
	if errors.Is(perr, pgx.ErrNoRows) {
		return collabv1.ErrNotFound()
	}
	if perr != nil {
		return collabv1.ErrInternal()
	}
	actor := strings.TrimSpace(ident.EffectiveUserID)
	if actor == "" {
		actor = strings.TrimSpace(ident.UserID)
	}
	if actor == "" {
		return collabv1.ErrHumanRequired("a human user is required to target an issue project")
	}
	actorUUID, err := util.ParseUUID(actor)
	if err != nil {
		return collabv1.ErrNotFound()
	}
	hidden, herr := projectaccess.ForPrincipals(ctx, g.h.Queries, wsUUID, actorUUID)
	if herr != nil {
		return collabv1.ErrInternal()
	}
	if !hidden.CanSeeProject(project.ID) {
		return collabv1.ErrNotFound()
	}
	return nil
}
