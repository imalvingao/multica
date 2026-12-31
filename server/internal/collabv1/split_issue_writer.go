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
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	splitIssueStatusTodo     = "todo"
	splitIssuePriorityNone   = "none"
	splitIssueMaxDescription = 65536
)

// SplitIssueCreateRequest is the narrow input passed to the execution-side
// issue creation port. The caller owns the transaction and all source context;
// the port only applies the existing issue-creation validation, numbering,
// property and permission semantics inside that transaction.
type SplitIssueCreateRequest struct {
	WorkspaceID   string
	ProjectID     string
	ParentIssueID string
	Title         string
	Description   string
	Status        string
	Priority      string
	AssigneeType  string
	AssigneeID    string
	CreatorID     string
	Followers     []string
	SuppressRun   bool
}

// SplitIssueCreateResult is the committed-in-transaction issue projection
// returned by the execution-side port.
type SplitIssueCreateResult struct {
	ID            string
	Code          string
	Number        int
	WorkspaceID   string
	ProjectID     string
	Title         string
	Status        string
	Priority      string
	AssigneeType  string
	AssigneeID    string
	ParentIssueID string
	Rev           int64
}

// SplitIssueTxPort is the explicit transactional issue-creation port used by
// split confirmation and the legacy generate_issue path. Implementations must
// perform the insert in the supplied transaction and must not commit,
// publish events or enqueue runs themselves.
type SplitIssueTxPort interface {
	CreateIssueTx(ctx context.Context, tx pgx.Tx, req SplitIssueCreateRequest) (SplitIssueCreateResult, *Error)
}

// ErrSplitAlreadyLinked returns the split contract's 409 ALREADY_LINKED error.
func ErrSplitAlreadyLinked(message, field string) *Error {
	return newError(http.StatusConflict, "ALREADY_LINKED", message, field)
}

// ErrSplitPortUnavailable returns the split contract's 503 PORT_UNAVAILABLE.
func ErrSplitPortUnavailable(kind string) *Error {
	return splitErrPortUnavailable(kind)
}

// SplitIssueWriter is the PostgreSQL-backed SplitTargetWriter for primary
// issue nodes. It locks and revalidates the story edge, builds the controlled
// issue description from the story and its fixed ancestor versions, delegates
// issue insertion to the execution-side CreateIssueTx port inside the active
// split transaction, and writes the primary work_link. It never creates
// sub-issues, commits, publishes events or enqueues runs.
type SplitIssueWriter struct {
	db   PGExecutor
	port SplitIssueTxPort
}

var _ SplitTargetWriter = (*SplitIssueWriter)(nil)

// NewSplitIssueWriter builds the primary issue writer over a database executor
// and an explicit transactional issue creation port.
func NewSplitIssueWriter(db PGExecutor, port SplitIssueTxPort) *SplitIssueWriter {
	return &SplitIssueWriter{db: bindTxDB(db), port: port}
}

type splitIssueNodeValues struct {
	Title        string
	Description  string
	Criteria     []string
	Priority     string
	OwnerType    string
	OwnerID      string
	Followers    []string
	SolutionRefs []string
}

type splitIssueWritePlan struct {
	Actor  string
	Values splitIssueNodeValues
}

func splitNormalizeIssueNodeValues(node SplitNode, templateFields []FieldDef) (splitIssueNodeValues, *Error) {
	title, terr := normalizeEpicTitle(node.Fields.Title)
	if terr != nil {
		return splitIssueNodeValues{}, splitWriterFieldError(node, "title", terr)
	}
	description, derr := normalizeStoryDescription(node.Fields.Description, true)
	if derr != nil {
		return splitIssueNodeValues{}, splitWriterFieldError(node, "description", derr)
	}
	criteria, cerr := normalizeStoryCriteria(node.Fields.Criteria)
	if cerr != nil {
		return splitIssueNodeValues{}, splitWriterFieldError(node, "criteria", cerr)
	}
	if criteria == nil {
		criteria = []string{}
	}
	priority := strings.TrimSpace(node.Fields.Priority)
	if priority == "" {
		priority = splitIssuePriorityNone
	}
	switch priority {
	case "urgent", "high", "medium", "low", "none":
	default:
		return splitIssueNodeValues{}, ErrInvalidField("nodes["+node.LocalID+"].fields.priority", "priority must be urgent, high, medium, low or none")
	}
	ownerType, ownerID := "", ""
	if owner := node.Fields.Owner; owner != nil {
		if owner.Type != SplitOwnerTypeUser && owner.Type != SplitOwnerTypeAgent {
			return splitIssueNodeValues{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.type", "issue owner must be a user or agent")
		}
		normalized, oerr := normalizeOwnerID(owner.ID)
		if oerr != nil {
			return splitIssueNodeValues{}, splitWriterFieldError(node, "owner.id", oerr)
		}
		if normalized == "" {
			return splitIssueNodeValues{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.id", "issue owner must be a UUID")
		}
		ownerType, ownerID = owner.Type, normalized
	}
	followers, ferr := normalizeUUIDList(node.Fields.Followers, "followers")
	if ferr != nil {
		return splitIssueNodeValues{}, splitWriterFieldError(node, "followers", ferr)
	}
	if followers == nil {
		followers = []string{}
	}
	solutionRefs, serr := normalizeUUIDList(node.Fields.SolutionRefs, "solution_refs")
	if serr != nil {
		return splitIssueNodeValues{}, splitWriterFieldError(node, "solution_refs", serr)
	}
	if solutionRefs == nil {
		solutionRefs = []string{}
	}
	if _, cuerr := splitValidateStoryCustom(node, node.Fields.Custom, templateFields); cuerr != nil {
		return splitIssueNodeValues{}, cuerr
	}
	return splitIssueNodeValues{
		Title:        title,
		Description:  description,
		Criteria:     criteria,
		Priority:     priority,
		OwnerType:    ownerType,
		OwnerID:      ownerID,
		Followers:    followers,
		SolutionRefs: solutionRefs,
	}, nil
}

// splitPlanIssueWrite performs request-level validation shared by the PG
// writer and memory test ports.
func splitPlanIssueWrite(req SplitTargetWriteRequest) (splitIssueWritePlan, *Error) {
	node := req.Node
	if node.Kind != SplitKindIssue {
		return splitIssueWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].kind", "issue writer only creates primary issue nodes")
	}
	if req.SourceKind != SplitSourceStory {
		return splitIssueWritePlan{}, ErrInvalidField("source.kind", "issue nodes can only split a story source")
	}
	if req.Parent != nil || node.ParentLocalID != nil {
		return splitIssueWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].parent_local_id", "primary issue nodes must be roots of a story split")
	}
	if strings.TrimSpace(req.ExistingPrimaryID) != "" {
		return splitIssueWritePlan{}, ErrSplitAlreadyLinked("story already has a primary issue; open it or append sub-issues instead", "nodes["+node.LocalID+"]")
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

type splitIssueStoryChain struct {
	Story      StoryRecord
	EpicID     string
	EpicCode   string
	EpicTitle  string
	EpicRev    int64
	EpicBaseID string
	ReqID      string
	ReqTitle   string
	ReqRev     int64
	ReqBaseID  string
	BaseNo     int64
	BaseTitle  string
	BaseRev    int64
	BaseState  string
}

func splitBuildIssueDescription(values splitIssueNodeValues, chain splitIssueStoryChain) (string, *Error) {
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

	lines := []string{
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

// CreateSplitTarget creates exactly one primary issue for a story inside the
// active split confirmation transaction and links it with a primary
// work_link. The framework owns commit and rollback; any error here leaves no
// issue, work_link, origin or event committed.
func (w *SplitIssueWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	if w == nil || w.db == nil || w.port == nil {
		if req.Node.Kind == SplitKindIssue {
			return SplitTargetWriteResult{}, ErrSplitPortUnavailable(req.Node.Kind)
		}
		return SplitTargetWriteResult{}, ErrInternal()
	}
	plan, perr := splitPlanIssueWrite(req)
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

	// Revalidate the story primary edge under the story row lock. The source
	// locker already locked the main edge rows in fixed order; this read makes
	// the writer safe when invoked directly as well.
	rows, lerr := w.db.Query(ctx, `SELECT `+workLinkColumns+` FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid ORDER BY id ASC FOR UPDATE`, req.Scope.TenantID, story.ID)
	if lerr != nil {
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(lerr, nil)
	}
	for rows.Next() {
		link, scanErr := scanWorkLink(rows)
		if scanErr != nil {
			rows.Close()
			return SplitTargetWriteResult{}, ErrInternal()
		}
		if link.IssueID != "" && link.Primary {
			rows.Close()
			return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story already has a primary issue: "+link.IssueID, "nodes["+node.LocalID+"]")
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(rerr, nil)
	}
	rows.Close()

	chain, cerr := w.loadIssueStoryChain(ctx, req.Scope.TenantID, story)
	if cerr != nil {
		return SplitTargetWriteResult{}, cerr
	}
	description, derr := splitBuildIssueDescription(plan.Values, chain)
	if derr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(node, "description", derr)
	}

	created, perr := w.port.CreateIssueTx(ctx, tx, SplitIssueCreateRequest{
		WorkspaceID:  req.Scope.WorkspaceID,
		ProjectID:    req.Scope.ProjectID,
		Title:        plan.Values.Title,
		Description:  description,
		Status:       splitIssueStatusTodo,
		Priority:     plan.Values.Priority,
		AssigneeType: plan.Values.OwnerType,
		AssigneeID:   plan.Values.OwnerID,
		CreatorID:    plan.Actor,
		Followers:    append([]string{}, plan.Values.Followers...),
		SuppressRun:  true,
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
	if created.ProjectID != req.Scope.ProjectID {
		return SplitTargetWriteResult{}, ErrScopeMismatch("created issue is outside the story project scope")
	}
	if created.ParentIssueID != "" {
		return SplitTargetWriteResult{}, ErrInvalidEdge("a primary split issue must not have a parent issue")
	}

	now := time.Now().UTC()
	if linkErr := insertWorkLinkTx(ctx, tx, story, created.ID, "", "", true, plan.Actor, now); linkErr != nil {
		if linkErr.Status >= 500 {
			return SplitTargetWriteResult{}, linkErr
		}
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("issue is already linked to the story", "nodes["+node.LocalID+"]")
	}
	return SplitTargetWriteResult{ID: created.ID, Code: created.Code}, nil
}

func (w *SplitIssueWriter) loadIssueStoryChain(ctx context.Context, tenantID string, story StoryRecord) (splitIssueStoryChain, *Error) {
	return splitLoadIssueStoryChain(ctx, w.db, tenantID, story)
}

// splitLoadIssueStoryChain reads and verifies the locked story's epic,
// requirement and confirmed baseline chain. Writers call it inside the active
// transaction after locking the story row.
func splitLoadIssueStoryChain(ctx context.Context, db PGExecutor, tenantID string, story StoryRecord) (splitIssueStoryChain, *Error) {
	chain := splitIssueStoryChain{Story: story, EpicID: story.EpicID}
	var epicArchived bool
	err := db.QueryRow(ctx, `SELECT code, title, requirement_id::text, baseline_id::text, rev, archived_at IS NOT NULL
		FROM collab.epic WHERE id = $1::uuid AND tenant_id = $2::uuid`, story.EpicID, tenantID).Scan(
		&chain.EpicCode, &chain.EpicTitle, &chain.ReqID, &chain.EpicBaseID, &chain.EpicRev, &epicArchived)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return splitIssueStoryChain{}, withEpicNotFoundField(ErrNotFound())
		}
		return splitIssueStoryChain{}, mapEpicSolutionPGError(err, nil)
	}
	if epicArchived {
		return splitIssueStoryChain{}, epicArchivedError()
	}
	if strings.TrimSpace(chain.EpicBaseID) != strings.TrimSpace(story.BaselineID) {
		return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "epic baseline no longer matches the split baseline", "baseline_id")
	}

	var reqArchived bool
	err = db.QueryRow(ctx, `SELECT title, rev, COALESCE(current_baseline::text, ''), archived_at IS NOT NULL
		FROM collab.requirement WHERE id = $1::uuid AND tenant_id = $2::uuid`, chain.ReqID, tenantID).Scan(
		&chain.ReqTitle, &chain.ReqRev, &chain.ReqBaseID, &reqArchived)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return splitIssueStoryChain{}, withNotFoundField(ErrNotFound(), "requirement")
		}
		return splitIssueStoryChain{}, mapEpicSolutionPGError(err, nil)
	}
	if reqArchived {
		return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "requirement is archived", "source")
	}
	if strings.TrimSpace(chain.ReqBaseID) != strings.TrimSpace(story.BaselineID) {
		return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "requirement baseline no longer matches the split baseline", "baseline_id")
	}

	var baselineReqID string
	var baselineNo pgtype.Int8
	err = db.QueryRow(ctx, `SELECT requirement_id::text, no, state, title, rev
		FROM collab.baseline WHERE id = $1::uuid AND tenant_id = $2::uuid`, story.BaselineID, tenantID).Scan(
		&baselineReqID, &baselineNo, &chain.BaseState, &chain.BaseTitle, &chain.BaseRev)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "baseline is no longer available", "baseline_id")
		}
		return splitIssueStoryChain{}, mapEpicSolutionPGError(err, nil)
	}
	if baselineReqID != chain.ReqID || !baselineNo.Valid || baselineNo.Int64 <= 0 {
		return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "baseline does not match the story requirement", "baseline_id")
	}
	if chain.BaseState != "confirmed" && chain.BaseState != "superseded" {
		return splitIssueStoryChain{}, newError(http.StatusConflict, "BASELINE_CHANGED", "baseline is not confirmed", "baseline_id")
	}
	chain.BaseNo = baselineNo.Int64
	return chain, nil
}

func splitScopesEqual(a, b Scope) bool {
	return a.Kind == b.Kind && a.TenantID == b.TenantID && a.WorkspaceID == b.WorkspaceID && a.ProjectID == b.ProjectID
}
