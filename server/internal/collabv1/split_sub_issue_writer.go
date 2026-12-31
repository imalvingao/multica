package collabv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// SplitSubIssueWriter is the PostgreSQL-backed SplitTargetWriter for
// sub_issue nodes. It supports both ways a story gets execution sub-issues:
//
//   - appending root sub_issue nodes under the story's existing primary issue
//     (existing_primary_id append mode), and
//   - creating child sub_issue nodes under a primary issue produced earlier in
//     the same confirmation batch (explicit include_children / issue step).
//
// In both modes the writer locks and revalidates the story's primary
// work_link edge, creates the child issue through the explicit CreateIssueTx
// port with parent_issue_id set to the primary issue, records a non-primary
// work_link, and never overwrites or demotes the story's primary edge.
type SplitSubIssueWriter struct {
	db     PGExecutor
	port   SplitIssueTxPort
	schema string
}

var _ SplitTargetWriter = (*SplitSubIssueWriter)(nil)

// NewSplitSubIssueWriter builds the sub-issue writer over a database executor
// and an explicit transactional issue creation port.
func NewSplitSubIssueWriter(db PGExecutor, port SplitIssueTxPort) *SplitSubIssueWriter {
	return &SplitSubIssueWriter{db: bindTxDB(db), port: port, schema: "public"}
}

// NewSplitSubIssueWriterWithSchema builds the writer with a configurable
// upstream issue schema for isolated integration tests.
func NewSplitSubIssueWriterWithSchema(db PGExecutor, port SplitIssueTxPort, schema string) *SplitSubIssueWriter {
	schema = strings.TrimSpace(schema)
	if !upstreamSchemaRe.MatchString(schema) {
		schema = "public"
	}
	return &SplitSubIssueWriter{db: bindTxDB(db), port: port, schema: schema}
}

func splitPlanSubIssueWrite(req SplitTargetWriteRequest) (splitIssueWritePlan, *Error) {
	node := req.Node
	if node.Kind != SplitKindSubIssue {
		return splitIssueWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].kind", "sub-issue writer only creates sub_issue nodes")
	}
	if req.SourceKind != SplitSourceStory {
		return splitIssueWritePlan{}, ErrInvalidField("source.kind", "sub_issue nodes can only split a story source")
	}
	if req.Parent == nil || req.Parent.Kind != SplitKindIssue || !ValidUUID(req.Parent.ID) {
		return splitIssueWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].parent_local_id", "sub_issue nodes require a parent issue")
	}
	if node.ParentLocalID == nil {
		// Append mode: root sub_issue nodes attach to the story's locked
		// existing primary issue.
		if strings.TrimSpace(req.ExistingPrimaryID) == "" || req.ExistingPrimaryID != req.Parent.ID {
			return splitIssueWritePlan{}, ErrSplitAlreadyLinked("sub_issue append must target the story's existing primary issue", "nodes["+node.LocalID+"]")
		}
	} else {
		if strings.TrimSpace(req.ExistingPrimaryID) != "" {
			return splitIssueWritePlan{}, ErrInvalidField("existing_primary_id", "existing_primary_id append requires root sub_issue nodes")
		}
		if req.Parent.LocalID == "" || *node.ParentLocalID != req.Parent.LocalID {
			return splitIssueWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].parent_local_id", "sub_issue parent must match the candidate primary issue")
		}
	}
	if err := req.Scope.Validate(); err != nil || !ValidUUID(req.Scope.WorkspaceID) {
		return splitIssueWritePlan{}, ErrInvalidField("scope", "valid workspace scope is required")
	}
	if !ValidUUID(req.SourceID) {
		return splitIssueWritePlan{}, ErrInvalidField("source.id", "source id must be a UUID")
	}
	if !ValidUUID(req.BaselineID) {
		return splitIssueWritePlan{}, ErrInvalidField("baseline_id", "baseline id must be a UUID")
	}
	if req.Identity.IsAgent() {
		return splitIssueWritePlan{}, ErrHumanRequired("a human user is required to create issues")
	}
	actor := strings.TrimSpace(req.Identity.UserID)
	if !ValidUUID(actor) {
		return splitIssueWritePlan{}, ErrHumanRequired("a human user is required to create issues")
	}
	values, verr := splitNormalizeIssueNodeValues(node, req.TemplateFields)
	if verr != nil {
		return splitIssueWritePlan{}, verr
	}
	return splitIssueWritePlan{Actor: actor, Values: values}, nil
}

func splitBuildSubIssueDescription(values splitIssueNodeValues, chain splitIssueStoryChain, parentID, parentCode string) (string, *Error) {
	storyCode := storyCodeForID(chain.Story.ID)
	epicCode := strings.TrimSpace(chain.EpicCode)
	if epicCode == "" {
		epicCode = epicCodeForID(chain.EpicID)
	}
	reqCode := splitRequirementCodeForID(chain.ReqID)
	body := strings.TrimSpace(values.Description)
	if body == "" {
		body = strings.TrimSpace(chain.Story.Description)
	}
	criteria := values.Criteria
	if len(criteria) == 0 {
		criteria = chain.Story.Criteria
	}
	parentLabel := strings.TrimSpace(parentCode)
	if parentLabel == "" {
		parentLabel = parentID
	}

	lines := []string{
		"## 执行子单",
		"- 父主单：" + parentLabel,
		"",
		"## 故事",
		"- 编号：" + storyCode,
		"- 标题：" + strings.TrimSpace(chain.Story.Title),
		"- 版本：rev " + fmt.Sprintf("%d", chain.Story.Rev),
	}
	if body != "" {
		lines = append(lines, "", body)
	}
	if len(criteria) > 0 {
		lines = append(lines, "", "## 验收清单")
		for _, criterion := range criteria {
			lines = append(lines, "- [ ] "+strings.TrimSpace(criterion))
		}
	}
	lines = append(lines,
		"",
		"## 追溯",
		fmt.Sprintf("- 需求：%s（rev %d）", reqCode, chain.ReqRev),
		fmt.Sprintf("- 史诗：%s（rev %d）", epicCode, chain.EpicRev),
		fmt.Sprintf("- 故事：%s（rev %d）", storyCode, chain.Story.Rev),
		fmt.Sprintf("- 固定基线：#%d %s（%s，rev %d）", chain.BaseNo, strings.TrimSpace(chain.BaseTitle), chain.Story.BaselineID, chain.BaseRev),
		fmt.Sprintf("- 父主单：%s（%s）", parentLabel, parentID),
		"",
		"## 受控链接",
		"- [故事 "+storyCode+"](/collab/stories/"+chain.Story.ID+")",
		"- [史诗 "+epicCode+"](/collab/epics/"+chain.EpicID+")",
		"- [需求 "+reqCode+"](/collab/requirements/"+chain.ReqID+")",
	)
	description := strings.Join(lines, "\n")
	if utf8.RuneCountInString(description) > splitIssueMaxDescription {
		return "", ErrInvalidField("nodes.description", "generated issue description exceeds 65536 characters")
	}
	return description, nil
}

type splitSubIssueParent struct {
	ID            string
	TenantID      string
	WorkspaceID   string
	ProjectID     string
	ParentIssueID string
	Code          string
}

func (w *SplitSubIssueWriter) loadSubIssueParent(ctx context.Context, tenantID, issueID string) (splitSubIssueParent, *Error) {
	var parent splitSubIssueParent
	query := fmt.Sprintf(`SELECT i.id::text, w.tenant_id::text, i.workspace_id::text,
		COALESCE(i.project_id::text, ''), COALESCE(i.parent_issue_id::text, ''),
		COALESCE(NULLIF(w.issue_prefix, ''), 'ISSUE') || '-' || i.number::text
		FROM %s i JOIN public.workspace w ON w.id = i.workspace_id
		WHERE i.id = $1::uuid AND w.tenant_id = $2::uuid FOR SHARE OF i`, w.table("issue"))
	err := w.db.QueryRow(ctx, query, issueID, tenantID).Scan(
		&parent.ID, &parent.TenantID, &parent.WorkspaceID, &parent.ProjectID, &parent.ParentIssueID, &parent.Code)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return splitSubIssueParent{}, ErrSplitAlreadyLinked("story primary issue no longer exists", "existing_primary_id")
		}
		return splitSubIssueParent{}, ErrInternal()
	}
	return parent, nil
}

func (w *SplitSubIssueWriter) table(name string) string {
	return fmt.Sprintf("%s.%s", w.schema, name)
}

// CreateSplitTarget creates one execution sub-issue under the story's locked
// primary issue inside the active confirmation transaction and records a
// non-primary work_link. The framework owns commit and rollback.
func (w *SplitSubIssueWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	if w == nil || w.db == nil || w.port == nil {
		if req.Node.Kind == SplitKindSubIssue {
			return SplitTargetWriteResult{}, ErrSplitPortUnavailable(req.Node.Kind)
		}
		return SplitTargetWriteResult{}, ErrInternal()
	}
	plan, perr := splitPlanSubIssueWrite(req)
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	tx := contextTxFrom(ctx)
	if tx == nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	node := req.Node

	story, serr := scanStory(w.db.QueryRow(ctx, `SELECT `+storyColumns+` FROM collab.story
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, req.SourceID, req.Scope.TenantID))
	if serr != nil {
		if errors.Is(serr, pgx.ErrNoRows) {
			return SplitTargetWriteResult{}, withNotFoundField(ErrNotFound(), "source")
		}
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(serr, nil)
	}
	if story.Scope.TenantID != req.Scope.TenantID || !splitScopesEqual(story.Scope, req.Scope) {
		return SplitTargetWriteResult{}, ErrScopeMismatch("story scope does not match the split scope")
	}
	if story.Archived() {
		return SplitTargetWriteResult{}, storyArchivedError()
	}
	if strings.TrimSpace(story.BaselineID) != strings.TrimSpace(req.BaselineID) {
		return SplitTargetWriteResult{}, newError(http.StatusConflict, "BASELINE_CHANGED", "story baseline no longer matches the split baseline", "baseline_id")
	}

	// Lock and revalidate the story's primary work_link edge. The issue writer
	// and the split source locker already locked these rows in fixed order; the
	// explicit read here keeps the writer safe when invoked directly and makes
	// the parent edge authoritative for the child's parent_issue_id.
	rows, lerr := w.db.Query(ctx, `SELECT `+workLinkColumns+` FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid ORDER BY id ASC FOR UPDATE`, req.Scope.TenantID, story.ID)
	if lerr != nil {
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(lerr, nil)
	}
	primaryID := ""
	primaryCount := 0
	for rows.Next() {
		link, scanErr := scanWorkLink(rows)
		if scanErr != nil {
			rows.Close()
			return SplitTargetWriteResult{}, ErrInternal()
		}
		if link.IssueID != "" && link.Primary {
			primaryCount++
			if primaryID == "" || link.IssueID < primaryID {
				primaryID = link.IssueID
			}
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(rerr, nil)
	}
	rows.Close()
	if primaryCount > 1 {
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story has more than one primary issue", "nodes["+node.LocalID+"]")
	}
	if primaryCount == 0 || primaryID != req.Parent.ID {
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story primary issue does not match the sub-issue parent", "nodes["+node.LocalID+"]")
	}

	parent, perr := w.loadSubIssueParent(ctx, req.Scope.TenantID, req.Parent.ID)
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	if parent.WorkspaceID != req.Scope.WorkspaceID {
		return SplitTargetWriteResult{}, ErrScopeMismatch("parent issue is outside the story workspace scope")
	}
	if parent.ParentIssueID != "" {
		return SplitTargetWriteResult{}, ErrInvalidEdge("primary issue must not itself be a sub-issue")
	}
	if !ScopeCovers(story.Scope, parent.scope()) {
		return SplitTargetWriteResult{}, ErrScopeMismatch("parent issue is outside the story scope")
	}

	chain, cerr := splitLoadIssueStoryChain(ctx, w.db, req.Scope.TenantID, story)
	if cerr != nil {
		return SplitTargetWriteResult{}, cerr
	}
	description, derr := splitBuildSubIssueDescription(plan.Values, chain, parent.ID, parent.Code)
	if derr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(node, "description", derr)
	}

	created, perr := w.port.CreateIssueTx(ctx, tx, SplitIssueCreateRequest{
		WorkspaceID:   req.Scope.WorkspaceID,
		ProjectID:     parent.ProjectID,
		ParentIssueID: parent.ID,
		Title:         plan.Values.Title,
		Description:   description,
		Status:        splitIssueStatusTodo,
		Priority:      plan.Values.Priority,
		AssigneeType:  plan.Values.OwnerType,
		AssigneeID:    plan.Values.OwnerID,
		CreatorID:     plan.Actor,
		Followers:     append([]string{}, plan.Values.Followers...),
		SuppressRun:   true,
	})
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	if !ValidUUID(created.ID) || strings.TrimSpace(created.Code) == "" {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	if created.WorkspaceID != "" && created.WorkspaceID != req.Scope.WorkspaceID {
		return SplitTargetWriteResult{}, ErrScopeMismatch("created issue is outside the story workspace scope")
	}
	createdScope := Scope{Kind: ScopeKindWorkspace, TenantID: req.Scope.TenantID, WorkspaceID: created.WorkspaceID}
	if created.ProjectID != "" {
		createdScope.Kind = ScopeKindProject
		createdScope.ProjectID = created.ProjectID
	}
	if created.WorkspaceID == "" {
		createdScope.WorkspaceID = req.Scope.WorkspaceID
	}
	if !ScopeCovers(story.Scope, createdScope) {
		return SplitTargetWriteResult{}, ErrScopeMismatch("created issue is outside the story scope")
	}
	if created.ParentIssueID != parent.ID {
		return SplitTargetWriteResult{}, ErrInvalidEdge("sub-issue must be parented to the story primary issue")
	}

	now := time.Now().UTC()
	if linkErr := insertWorkLinkTx(ctx, tx, story, created.ID, "", "", false, plan.Actor, now); linkErr != nil {
		if linkErr.Status >= 500 {
			return SplitTargetWriteResult{}, linkErr
		}
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("issue is already linked to the story", "nodes["+node.LocalID+"]")
	}
	return SplitTargetWriteResult{ID: created.ID, Code: created.Code}, nil
}

func (p splitSubIssueParent) scope() Scope {
	if p.ProjectID != "" {
		return Scope{Kind: ScopeKindProject, TenantID: p.TenantID, WorkspaceID: p.WorkspaceID, ProjectID: p.ProjectID}
	}
	return Scope{Kind: ScopeKindWorkspace, TenantID: p.TenantID, WorkspaceID: p.WorkspaceID}
}
