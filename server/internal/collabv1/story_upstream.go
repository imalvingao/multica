package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// StoryIssue is the execution-side issue projection consumed by the story
// delivery service. The story slice never writes upstream issue tables except
// through an explicit, optional issue creation port.
type StoryIssue struct {
	ID            string
	TenantID      string
	WorkspaceID   string
	ProjectID     string
	Title         string
	Status        string
	Number        int
	Code          string
	Rev           int64
	AssigneeType  string
	AssigneeID    string
	ParentIssueID string
}

// Scope maps an issue's workspace/project ownership into a contract scope.
func (i StoryIssue) Scope() Scope {
	if i.ProjectID != "" {
		return Scope{Kind: ScopeKindProject, TenantID: i.TenantID, WorkspaceID: i.WorkspaceID, ProjectID: i.ProjectID}
	}
	return Scope{Kind: ScopeKindWorkspace, TenantID: i.TenantID, WorkspaceID: i.WorkspaceID}
}

// StoryRun is one agent task execution linked to an issue.
type StoryRun struct {
	ID        string
	TenantID  string
	IssueID   string
	AgentID   string
	Status    string
	Error     string
	Result    map[string]any
	CreatedAt time.Time
}

// StoryPullRequest is one pull request linked to an issue.
type StoryPullRequest struct {
	ID          string
	TenantID    string
	IssueID     string
	WorkspaceID string
	Provider    string
	Title       string
	State       string
	URL         string
	Number      int
	MergedAt    *time.Time
	UpdatedAt   time.Time
}

// StoryUpstreamEvidence bundles execution evidence resolved for linked issues.
type StoryUpstreamEvidence struct {
	Runs         []StoryRun
	PullRequests []StoryPullRequest
}

// StoryIssuePort is the read-only upstream adapter used to validate issue,
// run, and PR associations and to resolve evidence back-links. Lookups hide
// missing, cross-tenant, or unreadable records as NOT_FOUND.
type StoryIssuePort interface {
	LookupIssue(ctx context.Context, tenantID, issueID string) (StoryIssue, *Error)
	LookupRun(ctx context.Context, tenantID, runID string) (StoryRun, *Error)
	LookupPullRequest(ctx context.Context, tenantID, prID string) (StoryPullRequest, *Error)
	ListEvidenceForIssues(ctx context.Context, tenantID string, issueIDs []string) (StoryUpstreamEvidence, *Error)
}

// StoryIssueCreator is the optional safe issue-creation port. Dispatch only
// creates issues when the wired upstream implementation provides this port;
// otherwise association-only mode is used.
type StoryIssueCreator interface {
	CreateUnassignedIssue(ctx context.Context, tenantID, actorID string, scope Scope, title, description string) (StoryIssue, *Error)
}

// StoryIssueCreatorTx is the transaction-aware variant of StoryIssueCreator.
// When wired, legacy generate_issue creates the issue inside the same story
// dispatch transaction so a later link failure rolls the issue back instead of
// leaving an unlinked orphan.
type StoryIssueCreatorTx interface {
	CreateUnassignedIssueTx(ctx context.Context, tx pgx.Tx, tenantID, actorID string, scope Scope, title, description string) (StoryIssue, *Error)
}

var upstreamSchemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// PGStoryUpstreamPort reads upstream execution records by tenant. Queries are
// read-only and always join workspace.tenant_id so cross-tenant identifiers
// look missing. Schema defaults to public and is configurable for isolated
// integration tests.
type PGStoryUpstreamPort struct {
	db     PGExecutor
	schema string
}

func NewPGStoryUpstreamPort(db PGExecutor) *PGStoryUpstreamPort {
	return &PGStoryUpstreamPort{db: db, schema: "public"}
}

func NewPGStoryUpstreamPortWithSchema(db PGExecutor, schema string) *PGStoryUpstreamPort {
	schema = strings.TrimSpace(schema)
	if !upstreamSchemaRe.MatchString(schema) {
		schema = "public"
	}
	return &PGStoryUpstreamPort{db: db, schema: schema}
}

func (p *PGStoryUpstreamPort) table(name string) string {
	return fmt.Sprintf("%s.%s", p.schema, name)
}

func (p *PGStoryUpstreamPort) LookupIssue(ctx context.Context, tenantID, issueID string) (StoryIssue, *Error) {
	return p.lookupIssueWith(ctx, p.db, tenantID, issueID, false)
}

func (p *PGStoryUpstreamPort) lookupIssueWith(ctx context.Context, db PGExecutor, tenantID, issueID string, forShare bool) (StoryIssue, *Error) {
	if p == nil || db == nil {
		return StoryIssue{}, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(issueID) {
		return StoryIssue{}, withNotFoundField(ErrNotFound(), "issue")
	}
	lockClause := ""
	if forShare {
		lockClause = " FOR SHARE OF i"
	}
	query := fmt.Sprintf(`SELECT i.id::text, w.tenant_id::text, i.workspace_id::text, COALESCE(i.project_id::text, ''),
		i.title, i.status, i.number, COALESCE(NULLIF(w.issue_prefix, ''), 'ISSUE') || '-' || i.number::text,
		i.revision, COALESCE(i.assignee_type, ''), COALESCE(i.assignee_id::text, ''), COALESCE(i.parent_issue_id::text, '')
		FROM %s i JOIN %s w ON w.id = i.workspace_id
		WHERE i.id = $1::uuid AND w.tenant_id = $2::uuid%s`, p.table("issue"), p.table("workspace"), lockClause)
	var issue StoryIssue
	err := db.QueryRow(ctx, query, issueID, tenantID).Scan(
		&issue.ID, &issue.TenantID, &issue.WorkspaceID, &issue.ProjectID,
		&issue.Title, &issue.Status, &issue.Number, &issue.Code, &issue.Rev,
		&issue.AssigneeType, &issue.AssigneeID, &issue.ParentIssueID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryIssue{}, withNotFoundField(ErrNotFound(), "issue")
		}
		return StoryIssue{}, ErrInternal()
	}
	return issue, nil
}

func (p *PGStoryUpstreamPort) LookupRun(ctx context.Context, tenantID, runID string) (StoryRun, *Error) {
	return p.lookupRunWith(ctx, p.db, tenantID, runID)
}

func (p *PGStoryUpstreamPort) lookupRunWith(ctx context.Context, db PGExecutor, tenantID, runID string) (StoryRun, *Error) {
	if p == nil || db == nil {
		return StoryRun{}, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(runID) {
		return StoryRun{}, withNotFoundField(ErrNotFound(), "run")
	}
	query := fmt.Sprintf(`SELECT t.id::text, w.tenant_id::text, t.issue_id::text, COALESCE(t.agent_id::text, ''),
		t.status, COALESCE(t.error, ''), t.result, t.created_at
		FROM %s t JOIN %s i ON i.id = t.issue_id JOIN %s w ON w.id = i.workspace_id
		WHERE t.id = $1::uuid AND w.tenant_id = $2::uuid`, p.table("agent_task_queue"), p.table("issue"), p.table("workspace"))
	var run StoryRun
	var resultJSON []byte
	err := db.QueryRow(ctx, query, runID, tenantID).Scan(
		&run.ID, &run.TenantID, &run.IssueID, &run.AgentID, &run.Status, &run.Error, &resultJSON, &run.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryRun{}, withNotFoundField(ErrNotFound(), "run")
		}
		return StoryRun{}, ErrInternal()
	}
	if len(resultJSON) > 0 {
		_ = json.Unmarshal(resultJSON, &run.Result)
	}
	return run, nil
}

func (p *PGStoryUpstreamPort) LookupPullRequest(ctx context.Context, tenantID, prID string) (StoryPullRequest, *Error) {
	return p.lookupPullRequestWith(ctx, p.db, tenantID, prID)
}

func (p *PGStoryUpstreamPort) lookupPullRequestWith(ctx context.Context, db PGExecutor, tenantID, prID string) (StoryPullRequest, *Error) {
	if p == nil || db == nil {
		return StoryPullRequest{}, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(prID) {
		return StoryPullRequest{}, withNotFoundField(ErrNotFound(), "pr")
	}
	queries := []string{
		fmt.Sprintf(`SELECT p.id::text, w.tenant_id::text, l.issue_id::text, p.workspace_id::text, 'github',
			p.title, p.state, p.html_url, p.pr_number, p.merged_at, p.updated_at
			FROM %s p JOIN %s l ON l.pull_request_id = p.id JOIN %s w ON w.id = p.workspace_id
			WHERE p.id = $1::uuid AND w.tenant_id = $2::uuid LIMIT 1`,
			p.table("github_pull_request"), p.table("issue_pull_request"), p.table("workspace")),
		fmt.Sprintf(`SELECT p.id::text, w.tenant_id::text, l.issue_id::text, p.workspace_id::text, p.provider,
			p.title, p.state, p.html_url, p.pr_number, p.merged_at, p.updated_at
			FROM %s p JOIN %s l ON l.pull_request_id = p.id JOIN %s w ON w.id = p.workspace_id
			WHERE p.id = $1::uuid AND w.tenant_id = $2::uuid LIMIT 1`,
			p.table("vcs_pull_request"), p.table("issue_vcs_pull_request"), p.table("workspace")),
	}
	for _, query := range queries {
		var pr StoryPullRequest
		var mergedAt *time.Time
		err := db.QueryRow(ctx, query, prID, tenantID).Scan(
			&pr.ID, &pr.TenantID, &pr.IssueID, &pr.WorkspaceID, &pr.Provider,
			&pr.Title, &pr.State, &pr.URL, &pr.Number, &mergedAt, &pr.UpdatedAt,
		)
		if err == nil {
			pr.MergedAt = mergedAt
			return pr, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return StoryPullRequest{}, ErrInternal()
		}
	}
	return StoryPullRequest{}, withNotFoundField(ErrNotFound(), "pr")
}

func (p *PGStoryUpstreamPort) ListEvidenceForIssues(ctx context.Context, tenantID string, issueIDs []string) (StoryUpstreamEvidence, *Error) {
	out := StoryUpstreamEvidence{Runs: []StoryRun{}, PullRequests: []StoryPullRequest{}}
	if p == nil || p.db == nil || len(issueIDs) == 0 {
		return out, nil
	}
	runQuery := fmt.Sprintf(`SELECT t.id::text, w.tenant_id::text, t.issue_id::text, COALESCE(t.agent_id::text, ''),
		t.status, COALESCE(t.error, ''), t.result, t.created_at
		FROM %s t JOIN %s i ON i.id = t.issue_id JOIN %s w ON w.id = i.workspace_id
		WHERE w.tenant_id = $1::uuid AND t.issue_id = ANY($2::uuid[])
		ORDER BY t.created_at ASC, t.id::text ASC`, p.table("agent_task_queue"), p.table("issue"), p.table("workspace"))
	rows, err := p.db.Query(ctx, runQuery, tenantID, issueIDs)
	if err != nil {
		return StoryUpstreamEvidence{}, ErrInternal()
	}
	for rows.Next() {
		var run StoryRun
		var resultJSON []byte
		if scanErr := rows.Scan(&run.ID, &run.TenantID, &run.IssueID, &run.AgentID, &run.Status, &run.Error, &resultJSON, &run.CreatedAt); scanErr != nil {
			rows.Close()
			return StoryUpstreamEvidence{}, ErrInternal()
		}
		if len(resultJSON) > 0 {
			_ = json.Unmarshal(resultJSON, &run.Result)
		}
		out.Runs = append(out.Runs, run)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoryUpstreamEvidence{}, ErrInternal()
	}
	rows.Close()

	prQueries := []string{
		fmt.Sprintf(`SELECT p.id::text, w.tenant_id::text, l.issue_id::text, p.workspace_id::text, 'github',
			p.title, p.state, p.html_url, p.pr_number, p.merged_at, p.updated_at
			FROM %s p JOIN %s l ON l.pull_request_id = p.id JOIN %s w ON w.id = p.workspace_id
			WHERE w.tenant_id = $1::uuid AND l.issue_id = ANY($2::uuid[])
			ORDER BY p.updated_at ASC, p.id::text ASC`,
			p.table("github_pull_request"), p.table("issue_pull_request"), p.table("workspace")),
		fmt.Sprintf(`SELECT p.id::text, w.tenant_id::text, l.issue_id::text, p.workspace_id::text, p.provider,
			p.title, p.state, p.html_url, p.pr_number, p.merged_at, p.updated_at
			FROM %s p JOIN %s l ON l.pull_request_id = p.id JOIN %s w ON w.id = p.workspace_id
			WHERE w.tenant_id = $1::uuid AND l.issue_id = ANY($2::uuid[])
			ORDER BY p.updated_at ASC, p.id::text ASC`,
			p.table("vcs_pull_request"), p.table("issue_vcs_pull_request"), p.table("workspace")),
	}
	for _, query := range prQueries {
		prRows, queryErr := p.db.Query(ctx, query, tenantID, issueIDs)
		if queryErr != nil {
			return StoryUpstreamEvidence{}, ErrInternal()
		}
		for prRows.Next() {
			var pr StoryPullRequest
			var mergedAt *time.Time
			if scanErr := prRows.Scan(&pr.ID, &pr.TenantID, &pr.IssueID, &pr.WorkspaceID, &pr.Provider,
				&pr.Title, &pr.State, &pr.URL, &pr.Number, &mergedAt, &pr.UpdatedAt); scanErr != nil {
				prRows.Close()
				return StoryUpstreamEvidence{}, ErrInternal()
			}
			pr.MergedAt = mergedAt
			out.PullRequests = append(out.PullRequests, pr)
		}
		if err := prRows.Err(); err != nil {
			prRows.Close()
			return StoryUpstreamEvidence{}, ErrInternal()
		}
		prRows.Close()
	}
	return out, nil
}
