package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func decodeCollabAs[T any](t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) T {
	t.Helper()
	data := decodeCollabData(t, rec, wantStatus)
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal response data: %v", err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode response data: %v body=%s", err, raw)
	}
	return out
}

func collabSplitRequestHeaders(key, ifMatch string) map[string]string {
	headers := map[string]string{}
	if key != "" {
		headers[collabv1.HeaderIdempotencyKey] = key
	}
	if ifMatch != "" {
		headers["If-Match"] = `"` + ifMatch + `"`
	}
	return headers
}

func (e *collabStoryIntegrationEnv) makeSplitEligible(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	cfg := collabv1.TemplateConfig{
		States: []collabv1.StateDef{
			{Code: "draft", Name: "Draft", Initial: true},
			{Code: collabv1.TemplateStateBaselined, Name: "Baselined", BaselineConfirmed: true},
			{Code: collabv1.TemplateStateInDevelopment, Name: "In development"},
			{Code: collabv1.TemplateStateDone, Name: "Done"},
			{Code: collabv1.TemplateStateClosed, Name: "Closed", Terminal: true},
		},
		Edges: []collabv1.EdgeDef{
			{From: "draft", To: collabv1.TemplateStateBaselined},
			{From: collabv1.TemplateStateBaselined, To: collabv1.TemplateStateInDevelopment},
			{From: collabv1.TemplateStateInDevelopment, To: collabv1.TemplateStateDone},
			{From: collabv1.TemplateStateDone, To: collabv1.TemplateStateClosed},
		},
	}
	cfg.Normalize()
	statesJSON, err := json.Marshal(cfg.States)
	if err != nil {
		t.Fatalf("marshal template states: %v", err)
	}
	edgesJSON, err := json.Marshal(cfg.Edges)
	if err != nil {
		t.Fatalf("marshal template edges: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE collab.template SET states_json = $1::jsonb, edges_json = $2::jsonb
		WHERE id = $3::uuid AND tenant_id = $4::uuid`, string(statesJSON), string(edgesJSON), e.templateID, e.tenantID); err != nil {
		t.Fatalf("update template states/edges: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE collab.requirement SET state = $1, rev = rev + 1
		WHERE id = $2::uuid AND tenant_id = $3::uuid`, collabv1.TemplateStateInDevelopment, e.requirementID, e.tenantID); err != nil {
		t.Fatalf("update requirement state: %v", err)
	}
	reviewID := uuid.NewString()
	if _, err := testPool.Exec(ctx, `INSERT INTO collab.review (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, result, opinion, reviewer_id, reviewer_type
	) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1,
		$5::uuid, $5::uuid, now(), now(),
		$6::uuid, 'passed', 'B3b integration review passed', $5::uuid, 'user')`,
		reviewID, e.tenantID, e.workspaceID, e.projectID, testUserID, e.requirementID); err != nil {
		t.Fatalf("insert review: %v", err)
	}
}

func (e *collabStoryIntegrationEnv) cleanupSplitRows(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		for _, query := range []string{
			`DELETE FROM collab.split_origin WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_node WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_attempt WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_receipt WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_batch WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_progress WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.outbox WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.event WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.request_key WHERE tenant_id = $1::uuid`,
			`DELETE FROM audit_event WHERE tenant_id = $1::uuid`,
			`DELETE FROM issue_subscriber WHERE issue_id IN (SELECT id FROM issue WHERE workspace_id = $1::uuid)`,
			`DELETE FROM agent_task_queue WHERE issue_id IN (SELECT id FROM issue WHERE workspace_id = $1::uuid)`,
			`DELETE FROM issue WHERE workspace_id = $1::uuid`,
		} {
			_, _ = testPool.Exec(ctx, query, e.workspaceID)
		}
	})
}

func splitB3BNode(localID, parentID, kind, title, actor string) collabv1.SplitNode {
	var parent *string
	if parentID != "" {
		p := parentID
		parent = &p
	}
	return collabv1.SplitNode{
		LocalID: localID, ParentLocalID: parent, Kind: kind, Reason: "B3b real route test",
		Fields: collabv1.SplitNodeFields{
			Title:       title,
			Description: "Description for " + title,
			Criteria:    []string{"Criterion for " + localID},
			Priority:    "high",
			Owner:       &collabv1.SplitOwner{Type: collabv1.SplitOwnerTypeUser, ID: actor},
			Followers:   []string{actor},
		},
	}
}

// TestCollabSplitB3BSubIssueRealRoute verifies the registered sub_issue
// writer through the production /split routes and PostgreSQL: explicit
// one-primary-two-sub-issue creation, append to the locked existing primary,
// legacy primary/sub-issue semantics in options and trace, and legacy
// generate_issue refusal when a primary already exists.
func TestCollabSplitB3BSubIssueRealRoute(t *testing.T) {
	env := newCollabStoryIntegrationEnv(t, nil)
	env.makeSplitEligible(t)
	env.cleanupSplitRows(t)
	ctx := context.Background()

	// Options for an unlinked story expose the default primary issue step.
	optionsRec := env.request(http.MethodGet, "/split/options?kind=story&id="+env.storyID, nil, nil)
	options := decodeCollabAs[collabv1.SplitOptionsResponse](t, optionsRec, http.StatusOK)
	if !options.Allowed || len(options.Blockers) != 0 {
		t.Fatalf("story options blockers = %+v, want eligible", options.Blockers)
	}
	if len(options.Steps) != 1 || options.Steps[0].Kind != collabv1.SplitKindIssue || !options.Steps[0].ManualAllowed {
		t.Fatalf("story options steps = %+v, want one manual issue step", options.Steps)
	}
	if len(options.Existing) != 0 {
		t.Fatalf("unlinked story existing = %+v", options.Existing)
	}

	// Explicit include_children creates one primary issue and two sub-issues.
	steps := []collabv1.SplitStep{{Kind: collabv1.SplitKindIssue}, {Kind: collabv1.SplitKindSubIssue}}
	createBody := map[string]any{
		"source":           map[string]any{"kind": collabv1.SplitSourceStory, "id": env.storyID, "rev": options.SourceRev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": true,
	}
	createRec := env.request(http.MethodPost, "/split/batches", createBody, collabSplitRequestHeaders(uuid.NewString(), ""))
	batch := decodeCollabAs[collabv1.SplitBatch](t, createRec, http.StatusCreated)
	if batch.Status != collabv1.SplitBatchStatusReview || batch.Source.ID != env.storyID {
		t.Fatalf("created split batch = %+v", batch)
	}
	nodes := []collabv1.SplitNode{
		splitB3BNode("i1", "", collabv1.SplitKindIssue, "B3B route primary", testUserID),
		splitB3BNode("u1", "i1", collabv1.SplitKindSubIssue, "B3B route child one", testUserID),
		splitB3BNode("u2", "i1", collabv1.SplitKindSubIssue, "B3B route child two", testUserID),
	}
	treeBody := map[string]any{"nodes": nodes, "steps": steps, "include_children": true}
	treeRec := env.request(http.MethodPut, "/split/batches/"+batch.ID+"/tree", treeBody, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(batch.Rev, 10)))
	review := decodeCollabAs[collabv1.SplitBatch](t, treeRec, http.StatusOK)
	if len(review.Violations) != 0 {
		t.Fatalf("one primary plus two sub-issues violations = %+v", review.Violations)
	}
	confirmRec := env.request(http.MethodPost, "/split/batches/"+batch.ID+"/confirm", map[string]any{
		"tree_hash": review.TreeHash, "snapshot_hash": review.SnapshotHash,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(review.Rev, 10)))
	committed := decodeCollabAs[collabv1.SplitBatch](t, confirmRec, http.StatusOK)
	if committed.Status != collabv1.SplitBatchStatusCommitted || len(committed.Result) != 3 {
		t.Fatalf("committed split batch = %+v, want three targets", committed)
	}
	resultsByKind := map[string][]collabv1.SplitResultItem{}
	for _, item := range committed.Result {
		resultsByKind[item.Kind] = append(resultsByKind[item.Kind], item)
	}
	if len(resultsByKind[collabv1.SplitKindIssue]) != 1 || len(resultsByKind[collabv1.SplitKindSubIssue]) != 2 {
		t.Fatalf("committed result kinds = %+v, want one issue and two sub_issues", resultsByKind)
	}
	primaryItem := resultsByKind[collabv1.SplitKindIssue][0]
	if primaryItem.ParentID != nil {
		t.Fatalf("primary result parent = %v, want nil", *primaryItem.ParentID)
	}
	childIDs := []string{}
	for _, item := range resultsByKind[collabv1.SplitKindSubIssue] {
		if item.ParentID == nil || *item.ParentID != primaryItem.ID {
			t.Fatalf("sub-issue result = %+v, want parent %s", item, primaryItem.ID)
		}
		childIDs = append(childIDs, item.ID)
	}

	// DB rows: three issues, parent_issue_id, controlled descriptions and counter.
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID); got != 3 {
		t.Fatalf("issue rows = %d, want 3", got)
	}
	var primaryNumber int32
	var primaryParent, primaryProject string
	if err := testPool.QueryRow(ctx, `SELECT number, COALESCE(parent_issue_id::text, ''), COALESCE(project_id::text, '')
		FROM issue WHERE id = $1::uuid AND workspace_id = $2::uuid`, primaryItem.ID, env.workspaceID).Scan(
		&primaryNumber, &primaryParent, &primaryProject); err != nil {
		t.Fatalf("load primary issue: %v", err)
	}
	primaryCode := "B3A-" + strconv.Itoa(int(primaryNumber))
	if primaryParent != "" || primaryProject != env.projectID || primaryCode != primaryItem.Code {
		t.Fatalf("primary issue row = number=%d parent=%q project=%q code=%q want %q", primaryNumber, primaryParent, primaryProject, primaryCode, primaryItem.Code)
	}
	for _, item := range resultsByKind[collabv1.SplitKindSubIssue] {
		var title, desc, parentID, projectID string
		var number int32
		if err := testPool.QueryRow(ctx, `SELECT title, COALESCE(description, ''), COALESCE(parent_issue_id::text, ''),
			COALESCE(project_id::text, ''), number FROM issue WHERE id = $1::uuid AND workspace_id = $2::uuid`,
			item.ID, env.workspaceID).Scan(&title, &desc, &parentID, &projectID, &number); err != nil {
			t.Fatalf("load sub-issue %s: %v", item.ID, err)
		}
		code := "B3A-" + strconv.Itoa(int(number))
		if parentID != primaryItem.ID || projectID != env.projectID || code != item.Code || !strings.HasPrefix(title, "B3B route child") {
			t.Fatalf("sub-issue row = title=%q parent=%q project=%q code=%q want %q", title, parentID, projectID, code, item.Code)
		}
		for _, want := range []string{
			"## 执行子单", "父主单：" + primaryItem.Code, env.storyID,
			collabStoryCode(env.storyID), collabRequirementCode(env.requirementID), env.baselineID,
			"/collab/stories/" + env.storyID, "/collab/requirements/" + env.requirementID, "Description for B3B route child",
		} {
			if !strings.Contains(desc, want) {
				t.Fatalf("sub-issue description missing %q:\n%s", want, desc)
			}
		}
	}
	if got := env.count(`SELECT issue_counter FROM workspace WHERE id = $1::uuid`, env.workspaceID); got != 3 {
		t.Fatalf("workspace issue counter = %d, want 3", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, env.tenantID, env.storyID); got != 3 {
		t.Fatalf("work_link rows = %d, want 3", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`, env.tenantID, env.storyID, primaryItem.ID); got != 1 {
		t.Fatalf("primary work_link rows = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary = false AND issue_id = ANY($3::uuid[])`, env.tenantID, env.storyID, childIDs); got != 2 {
		t.Fatalf("sub-issue work_link rows = %d, want 2", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'issue' AND parent_id = $3::uuid AND kind = 'sub_issue'`, env.tenantID, committed.ID, primaryItem.ID); got != 2 {
		t.Fatalf("sub-issue origin rows = %d, want 2", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'story' AND parent_id = $3::uuid AND kind = 'issue'`, env.tenantID, committed.ID, env.storyID); got != 1 {
		t.Fatalf("primary issue origin rows = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text AND type = 'split.confirmed'`, env.tenantID, "split:"+committed.ID); got != 1 {
		t.Fatalf("split.confirmed event rows = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id IN (SELECT id FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text)`, env.tenantID, "split:"+committed.ID); got != 1 {
		t.Fatalf("split outbox rows = %d, want 1", got)
	}

	// Trace from the story and from a sub-issue reaches the fixed baseline chain
	// and reports legacy primary/sub-issue work_link semantics.
	storyTraceRec := env.request(http.MethodGet, "/split/trace?kind=story&id="+env.storyID, nil, nil)
	storyTrace := decodeCollabAs[collabv1.SplitTraceResponse](t, storyTraceRec, http.StatusOK)
	traceNodes := map[string]collabv1.SplitTraceNode{}
	for _, node := range storyTrace.Nodes {
		traceNodes[node.Kind+"/"+node.ID] = node
	}
	for _, key := range []string{
		collabv1.SplitKindStory + "/" + env.storyID,
		collabv1.SplitKindIssue + "/" + primaryItem.ID,
		collabv1.SplitKindSubIssue + "/" + childIDs[0],
		collabv1.SplitKindSubIssue + "/" + childIDs[1],
		collabv1.SplitKindEpic + "/" + env.epicID,
		collabv1.SplitSourceRequirement + "/" + env.requirementID,
	} {
		if _, ok := traceNodes[key]; !ok {
			t.Fatalf("story trace missing node %s; nodes=%+v", key, storyTrace.Nodes)
		}
	}
	if got := traceNodes[collabv1.SplitKindIssue+"/"+primaryItem.ID]; got.Code != primaryItem.Code || got.URL != "/issues/"+primaryItem.Code || got.Status != "todo" {
		t.Fatalf("primary trace node = %+v", got)
	}
	assertEdge := func(trace collabv1.SplitTraceResponse, want collabv1.SplitTraceEdge) {
		t.Helper()
		for _, edge := range trace.Edges {
			if edge == want {
				return
			}
		}
		t.Fatalf("trace missing edge %+v in %+v", want, trace.Edges)
	}
	assertEdge(storyTrace, collabv1.SplitTraceEdge{
		From: collabv1.SplitKindIssue + "/" + primaryItem.ID, To: collabv1.SplitKindStory + "/" + env.storyID,
		Type: "work_link", Primary: true,
	})
	for _, childID := range childIDs {
		assertEdge(storyTrace, collabv1.SplitTraceEdge{
			From: collabv1.SplitKindSubIssue + "/" + childID, To: collabv1.SplitKindStory + "/" + env.storyID,
			Type: "work_link", Primary: false,
		})
	}
	assertEdge(storyTrace, collabv1.SplitTraceEdge{
		From: collabv1.SplitKindStory + "/" + env.storyID, To: collabv1.SplitKindEpic + "/" + env.epicID,
		Type: "epic_story", Primary: true,
	})
	assertEdge(storyTrace, collabv1.SplitTraceEdge{
		From: collabv1.SplitKindEpic + "/" + env.epicID, To: collabv1.SplitSourceRequirement + "/" + env.requirementID,
		Type: "requirement_epic", Primary: true,
	})
	reverseRec := env.request(http.MethodGet, "/split/trace?kind=issue&id="+childIDs[0], nil, nil)
	reverseTrace := decodeCollabAs[collabv1.SplitTraceResponse](t, reverseRec, http.StatusOK)
	reverseNodes := map[string]bool{}
	for _, node := range reverseTrace.Nodes {
		reverseNodes[node.Kind+"/"+node.ID] = true
	}
	for _, key := range []string{
		collabv1.SplitKindSubIssue + "/" + childIDs[0],
		collabv1.SplitKindIssue + "/" + primaryItem.ID,
		collabv1.SplitKindStory + "/" + env.storyID,
		collabv1.SplitKindEpic + "/" + env.epicID,
		collabv1.SplitSourceRequirement + "/" + env.requirementID,
	} {
		if !reverseNodes[key] {
			t.Fatalf("reverse trace missing node %s; nodes=%+v", key, reverseTrace.Nodes)
		}
	}

	// Capture the primary work_link before appending.
	var primaryLinkID, primaryLinkBefore string
	var primaryLinkRev int64
	var primaryLinkIssue string
	if err := testPool.QueryRow(ctx, `SELECT id::text, issue_id::text, rev FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary`, env.tenantID, env.storyID).Scan(
		&primaryLinkID, &primaryLinkIssue, &primaryLinkRev); err != nil {
		t.Fatalf("load primary work_link: %v", err)
	}
	if primaryLinkIssue != primaryItem.ID {
		t.Fatalf("primary work_link issue = %s, want %s", primaryLinkIssue, primaryItem.ID)
	}
	primaryLinkBefore = primaryLinkID

	// Append sub-issues to the locked existing primary through the same routes.
	appendOptionsRec := env.request(http.MethodGet, "/split/options?kind=story&id="+env.storyID, nil, nil)
	appendOptions := decodeCollabAs[collabv1.SplitOptionsResponse](t, appendOptionsRec, http.StatusOK)
	if !appendOptions.Allowed || len(appendOptions.Steps) != 1 || appendOptions.Steps[0].Kind != collabv1.SplitKindSubIssue || !appendOptions.Steps[0].ManualAllowed {
		t.Fatalf("append options = %+v, want one manual sub_issue step", appendOptions)
	}
	existingKinds := map[string]string{}
	for _, existing := range appendOptions.Existing {
		existingKinds[existing.ID] = existing.Kind
	}
	if len(existingKinds) != 3 || existingKinds[primaryItem.ID] != collabv1.SplitKindIssue ||
		existingKinds[childIDs[0]] != collabv1.SplitKindSubIssue || existingKinds[childIDs[1]] != collabv1.SplitKindSubIssue {
		t.Fatalf("append existing kinds = %+v", existingKinds)
	}
	appendSteps := []collabv1.SplitStep{{Kind: collabv1.SplitKindSubIssue}}
	appendCreateBody := map[string]any{
		"source":              map[string]any{"kind": collabv1.SplitSourceStory, "id": env.storyID, "rev": appendOptions.SourceRev},
		"snapshot_hash":       appendOptions.SnapshotHash,
		"steps":               appendSteps,
		"include_children":    false,
		"existing_primary_id": primaryItem.ID,
	}
	appendCreateRec := env.request(http.MethodPost, "/split/batches", appendCreateBody, collabSplitRequestHeaders(uuid.NewString(), ""))
	appendBatch := decodeCollabAs[collabv1.SplitBatch](t, appendCreateRec, http.StatusCreated)
	appendNodes := []collabv1.SplitNode{
		splitB3BNode("u1", "", collabv1.SplitKindSubIssue, "B3B route append child", testUserID),
	}
	appendTreeRec := env.request(http.MethodPut, "/split/batches/"+appendBatch.ID+"/tree", map[string]any{
		"nodes": appendNodes, "steps": appendSteps, "include_children": false,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(appendBatch.Rev, 10)))
	appendReview := decodeCollabAs[collabv1.SplitBatch](t, appendTreeRec, http.StatusOK)
	appendConfirmRec := env.request(http.MethodPost, "/split/batches/"+appendBatch.ID+"/confirm", map[string]any{
		"tree_hash": appendReview.TreeHash, "snapshot_hash": appendReview.SnapshotHash,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(appendReview.Rev, 10)))
	appendCommitted := decodeCollabAs[collabv1.SplitBatch](t, appendConfirmRec, http.StatusOK)
	if appendCommitted.Status != collabv1.SplitBatchStatusCommitted || len(appendCommitted.Result) != 1 {
		t.Fatalf("append committed = %+v", appendCommitted)
	}
	appendItem := appendCommitted.Result[0]
	if appendItem.Kind != collabv1.SplitKindSubIssue || appendItem.ParentID == nil || *appendItem.ParentID != primaryItem.ID {
		t.Fatalf("append result = %+v, want sub_issue under %s", appendItem, primaryItem.ID)
	}
	var appendTitle, appendParent, appendProject string
	if err := testPool.QueryRow(ctx, `SELECT title, COALESCE(parent_issue_id::text, ''), COALESCE(project_id::text, '')
		FROM issue WHERE id = $1::uuid AND workspace_id = $2::uuid`, appendItem.ID, env.workspaceID).Scan(
		&appendTitle, &appendParent, &appendProject); err != nil {
		t.Fatalf("load appended issue: %v", err)
	}
	if appendTitle != "B3B route append child" || appendParent != primaryItem.ID || appendProject != env.projectID {
		t.Fatalf("appended issue row = title=%q parent=%q project=%q", appendTitle, appendParent, appendProject)
	}
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID); got != 4 {
		t.Fatalf("issue rows after append = %d, want 4", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, env.tenantID, env.storyID); got != 4 {
		t.Fatalf("work_link rows after append = %d, want 4", got)
	}
	var gotPrimaryID, gotPrimaryIssue string
	var gotPrimaryRev int64
	if err := testPool.QueryRow(ctx, `SELECT id::text, issue_id::text, rev FROM collab.work_link
		WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary`, env.tenantID, env.storyID).Scan(
		&gotPrimaryID, &gotPrimaryIssue, &gotPrimaryRev); err != nil {
		t.Fatalf("reload primary work_link: %v", err)
	}
	if gotPrimaryID != primaryLinkBefore || gotPrimaryIssue != primaryItem.ID || gotPrimaryRev != primaryLinkRev {
		t.Fatalf("primary work_link changed: id=%q->%q issue=%q->%q rev=%d->%d", primaryLinkBefore, gotPrimaryID, primaryLinkIssue, gotPrimaryIssue, primaryLinkRev, gotPrimaryRev)
	}
	if got := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'issue' AND parent_id = $3::uuid AND kind = 'sub_issue'`, env.tenantID, appendBatch.ID, primaryItem.ID); got != 1 {
		t.Fatalf("append origin rows = %d, want 1", got)
	}

	// Duplicate title against an existing child conflicts before write.
	dupOptionsRec := env.request(http.MethodGet, "/split/options?kind=story&id="+env.storyID, nil, nil)
	dupOptions := decodeCollabAs[collabv1.SplitOptionsResponse](t, dupOptionsRec, http.StatusOK)
	dupCreateBody := map[string]any{
		"source":              map[string]any{"kind": collabv1.SplitSourceStory, "id": env.storyID, "rev": dupOptions.SourceRev},
		"snapshot_hash":       dupOptions.SnapshotHash,
		"steps":               appendSteps,
		"include_children":    false,
		"existing_primary_id": primaryItem.ID,
	}
	dupBatchRec := env.request(http.MethodPost, "/split/batches", dupCreateBody, collabSplitRequestHeaders(uuid.NewString(), ""))
	dupBatch := decodeCollabAs[collabv1.SplitBatch](t, dupBatchRec, http.StatusCreated)
	dupTreeRec := env.request(http.MethodPut, "/split/batches/"+dupBatch.ID+"/tree", map[string]any{
		"nodes": []collabv1.SplitNode{splitB3BNode("u1", "", collabv1.SplitKindSubIssue, "B3B route append child", testUserID)},
		"steps": appendSteps, "include_children": false,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(dupBatch.Rev, 10)))
	dupReview := decodeCollabAs[collabv1.SplitBatch](t, dupTreeRec, http.StatusOK)
	dupConfirmRec := env.request(http.MethodPost, "/split/batches/"+dupBatch.ID+"/confirm", map[string]any{
		"tree_hash": dupReview.TreeHash, "snapshot_hash": dupReview.SnapshotHash,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(dupReview.Rev, 10)))
	decodeCollabError(t, dupConfirmRec, http.StatusConflict, "ALREADY_LINKED")
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID); got != 4 {
		t.Fatalf("duplicate append issue rows = %d, want 4", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, dupBatch.ID); got != 0 {
		t.Fatalf("duplicate append origins = %d", got)
	}

	// Legacy generate_issue must refuse when the story already has a primary
	// issue, leaving the primary edge and issue rows untouched.
	var storyRev int64
	if err := testPool.QueryRow(ctx, `SELECT rev FROM collab.story WHERE id = $1::uuid AND tenant_id = $2::uuid`, env.storyID, env.tenantID).Scan(&storyRev); err != nil {
		t.Fatalf("load story rev: %v", err)
	}
	dispatchRec := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", map[string]any{
		"generate_issue": true,
		"title":          "B3B route blocked generate " + uuid.NewString(),
		"description":    "Must not create a second primary",
	}, collabStoryHeaders("b3b-blocked-generate-"+uuid.NewString(), strconv.FormatInt(storyRev, 10)))
	dispatchErr := decodeCollabError(t, dispatchRec, http.StatusConflict, "ALREADY_LINKED")
	if dispatchErr.Field != "issue" || !strings.Contains(dispatchErr.Message, primaryItem.ID) {
		t.Fatalf("blocked generate error = %+v, want existing primary %s", dispatchErr, primaryItem.ID)
	}
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID); got != 4 {
		t.Fatalf("blocked generate issue rows = %d, want 4", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary`, env.tenantID, env.storyID); got != 1 {
		t.Fatalf("blocked generate primary links = %d, want 1", got)
	}
	if got := env.count(`SELECT rev FROM collab.story WHERE id = $1::uuid AND tenant_id = $2::uuid`, env.storyID, env.tenantID); got != int(storyRev) {
		t.Fatalf("blocked generate story rev = %d, want %d", got, storyRev)
	}
}
