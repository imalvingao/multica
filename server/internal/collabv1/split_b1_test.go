package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// splitMemoryEpicWriter creates epics in the in-memory epic store so HTTP
// lifecycle tests can exercise the real split routes without PostgreSQL. The
// production PostgreSQL writer is covered by TestPGSplitB1EpicWriterIntegration.
type splitMemoryEpicWriter struct {
	store *MemoryEpicStore
	mu    sync.Mutex
	calls []SplitTargetWriteRequest
}

func (w *splitMemoryEpicWriter) Calls() []SplitTargetWriteRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]SplitTargetWriteRequest{}, w.calls...)
}

func (w *splitMemoryEpicWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	w.mu.Unlock()
	node := req.Node
	if node.Kind != SplitKindEpic {
		return SplitTargetWriteResult{}, ErrInvalidField("kind", "epic writer only creates epic nodes")
	}
	if req.SourceKind != SplitSourceRequirement || req.Parent != nil || node.ParentLocalID != nil {
		return SplitTargetWriteResult{}, ErrInvalidField("parent_local_id", "epic nodes must be requirement roots")
	}
	title, terr := normalizeEpicTitle(node.Fields.Title)
	if terr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(node, "title", terr)
	}
	ownerID := ""
	if owner := node.Fields.Owner; owner != nil {
		if owner.Type != SplitOwnerTypeUser {
			return SplitTargetWriteResult{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.type", "epic owner must be a user")
		}
		normalized, oerr := normalizeOwnerID(owner.ID)
		if oerr != nil {
			return SplitTargetWriteResult{}, splitWriterFieldError(node, "owner.id", oerr)
		}
		ownerID = normalized
	}
	followers, ferr := normalizeUUIDList(node.Fields.Followers, "followers")
	if ferr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(node, "followers", ferr)
	}
	created, err := w.store.Create(ctx, EpicRecord{
		Scope:         req.Scope,
		Title:         title,
		State:         EpicStateDraft,
		BaselineID:    req.BaselineID,
		RequirementID: req.SourceID,
		OwnerID:       ownerID,
		Followers:     followers,
	}, req.Identity.UserID, time.Now().UTC())
	if err != nil {
		return SplitTargetWriteResult{}, err
	}
	return SplitTargetWriteResult{ID: created.ID, Code: created.Code}, nil
}

func newSplitB1Env(t *testing.T) (*splitBatchTestEnv, *splitMemoryEpicWriter) {
	t.Helper()
	writer := &splitMemoryEpicWriter{}
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Writers[SplitKindEpic] = writer
	})
	writer.store = env.epics
	return env, writer
}

func splitTracePath(kind, id, cursor string, limit int) string {
	q := url.Values{}
	if kind != "" {
		q.Set("kind", kind)
	}
	if id != "" {
		q.Set("id", id)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", itoa(limit))
	}
	path := APIPrefix + "/split/trace"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path
}

func (e *splitBatchTestEnv) getTrace(t *testing.T, p *middleware.Principal, kind, id string) SplitTraceResponse {
	t.Helper()
	return e.getTracePage(t, p, kind, id, "", 0)
}

func (e *splitBatchTestEnv) getTracePage(t *testing.T, p *middleware.Principal, kind, id, cursor string, limit int) SplitTraceResponse {
	t.Helper()
	rec := e.do(http.MethodGet, splitTracePath(kind, id, cursor, limit), p, "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	raw, err := json.Marshal(body["data"])
	if err != nil {
		t.Fatalf("marshal trace data: %v", err)
	}
	var out SplitTraceResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode trace: %v body=%s", err, raw)
	}
	if out.Nodes == nil || out.Edges == nil {
		t.Fatalf("trace arrays must not be null: %s", rec.Body.String())
	}
	return out
}

// splitCollectTrace walks the trace endpoint through cursor pages and returns
// the deduplicated union of nodes and edges plus the number of pages visited.
func splitCollectTrace(t *testing.T, env *splitBatchTestEnv, p *middleware.Principal, kind, id string, limit int) (map[string]SplitTraceNode, map[SplitTraceEdge]bool, int) {
	t.Helper()
	nodes := map[string]SplitTraceNode{}
	edges := map[SplitTraceEdge]bool{}
	cursor := ""
	pages := 0
	for {
		page := env.getTracePage(t, p, kind, id, cursor, limit)
		pages++
		if pages > 200 {
			t.Fatalf("trace pagination did not terminate: cursor=%q", cursor)
		}
		if limit > 0 && len(page.Nodes) > limit {
			t.Fatalf("trace page exceeds limit %d: nodes=%d", limit, len(page.Nodes))
		}
		for _, node := range page.Nodes {
			nodes[splitTraceNodeKey(node.Kind, node.ID)] = node
		}
		for _, edge := range page.Edges {
			edges[edge] = true
		}
		if page.NextCursor == "" {
			break
		}
		if page.NextCursor == cursor {
			t.Fatalf("trace cursor did not advance: %q", cursor)
		}
		cursor = page.NextCursor
	}
	return nodes, edges, pages
}

func (e *splitBatchTestEnv) tryCreateEpicBatch(t *testing.T, req RequirementRecord, options SplitOptionsResponse, snapshot string) (int, string) {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": options.SourceRev},
		"snapshot_hash":    snapshot,
		"steps":            []SplitStep{splitManualStep(SplitKindEpic)},
		"include_children": false,
	}
	rec := e.do(http.MethodPost, APIPrefix+"/split/batches", humanP(e.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	var apiErr Error
	_ = json.Unmarshal(rec.Body.Bytes(), &apiErr)
	return rec.Code, apiErr.Code
}

func (e *splitBatchTestEnv) createTwoEpicBatchAndCommit(t *testing.T, req RequirementRecord, options SplitOptionsResponse) (SplitBatch, []SplitNode) {
	t.Helper()
	steps := []SplitStep{splitManualStep(SplitKindEpic)}
	createBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": options.SourceRev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	createRec := e.do(http.MethodPost, APIPrefix+"/split/batches", humanP(e.memberA), jsonBody(createBody), writeHeaders(uuid.NewString(), ""))
	batch := splitDecodeBatch(t, createRec, http.StatusCreated)
	n1 := splitTestNode("e1", "", SplitKindEpic, "Epic Alpha")
	n1.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: e.memberA}
	n1.Fields.Followers = []string{e.leadA}
	n1.Fields.Priority = "high"
	n2 := splitTestNode("e2", "", SplitKindEpic, "Epic Beta")
	n2.Fields.Priority = "medium"
	tree := []SplitNode{n1, n2}
	updated := splitDecodeBatch(t, e.putTree(t, batch, uuid.NewString(), tree, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, e.confirmBatch(t, humanP(e.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("committed batch = %+v", committed)
	}
	return committed, tree
}

func splitAssertNoCreation(t *testing.T, env *splitBatchTestEnv, writer *splitMemoryEpicWriter) {
	t.Helper()
	if got := len(env.gen.Calls()); got != 0 {
		t.Fatalf("agent generation calls = %d, want 0", got)
	}
	if got := len(writer.Calls()); got != 0 {
		t.Fatalf("epic writer calls = %d, want 0", got)
	}
	if got := len(env.store.Origins()); got != 0 {
		t.Fatalf("origins = %d, want 0", got)
	}
	if got := len(env.store.Events()); got != 0 {
		t.Fatalf("confirmation events = %d, want 0", got)
	}
	if got := len(env.store.Targets()); got != 0 {
		t.Fatalf("targets = %d, want 0", got)
	}
	epics, err := env.epics.List(env.ctx, env.tenantA, env.projAScope(), EpicFilter{})
	if err != nil {
		t.Fatalf("list epics: %+v", err)
	}
	if len(epics) != 0 {
		t.Fatalf("epics created = %d, want 0", len(epics))
	}
}

func splitMemoryBatchCount(env *splitBatchTestEnv) int {
	env.store.mu.Lock()
	defer env.store.mu.Unlock()
	return len(env.store.state.batches)
}

func TestSplitB1PrefillSnapshotFixedBaseline(t *testing.T) {
	env, _ := newSplitB1Env(t)
	req := env.seedRequirement("Snapshot requirement", env.template, TemplateStateInDevelopment, []RequirementRole{
		{Role: "reviewer", Users: []string{env.memberA}},
	})
	req = env.updateRequirement(req.ID, func(rec *RequirementRecord) {
		rec.Values["description"] = "Existing requirement description"
		rec.Values["goal"] = "Deliver fixed baseline prefill"
		rec.Values["scope"] = "Requirement and epic layers"
		rec.Values["constraints"] = []any{"No schema rewrite", "Keep legacy data readable"}
		rec.Values["acceptance_criteria"] = []any{"Prefill carries fixed baseline", "Two epics can be traced back"}
		rec.Values["custom_delivery_note"] = "Only in controlled snapshot"
		rec.Values["followers"] = []any{env.leadA}
	})
	env.passReview(req)
	baseline := env.confirmBaseline(req)
	fresh, err := env.reqs.GetByID(env.ctx, req.ID)
	if err != nil {
		t.Fatalf("reload requirement: %+v", err)
	}
	att1, aerr := env.attachments.Create(env.ctx, AttachmentRecord{
		Scope: req.Scope, RequirementID: req.ID, Filename: "spec.pdf", ContentType: "application/pdf",
		SizeBytes: 2048, SHA256: strings.Repeat("a", 64), Content: []byte("private-attachment-bytes"),
	}, env.memberA, env.nextNow())
	if aerr != nil {
		t.Fatalf("seed attachment: %+v", aerr)
	}
	att2, aerr := env.attachments.Create(env.ctx, AttachmentRecord{
		Scope: req.Scope, RequirementID: req.ID, Filename: "diagram.png", ContentType: "image/png",
		SizeBytes: 512, SHA256: strings.Repeat("b", 64), Content: []byte("private-image-bytes"),
	}, env.memberA, env.nextNow())
	if aerr != nil {
		t.Fatalf("seed second attachment: %+v", aerr)
	}

	rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
	options := splitDecodeOptionsData(t, rec)
	if !options.Allowed || len(options.Blockers) != 0 {
		t.Fatalf("options allowed=%v blockers=%+v", options.Allowed, options.Blockers)
	}
	if options.BaselineID != baseline.ID || options.Prefill["baseline_id"] != baseline.ID || options.Prefill["baseline_no"] != float64(1) {
		t.Fatalf("fixed baseline not pinned: baseline=%s prefill=%+v", baseline.ID, options.Prefill)
	}
	if options.Prefill["requirement_id"] != req.ID || options.Prefill["requirement_title"] != "Snapshot requirement" {
		t.Fatalf("requirement identity prefill = %+v", options.Prefill)
	}
	if code, _ := options.Prefill["requirement_code"].(string); !strings.HasPrefix(code, "REQ-") {
		t.Fatalf("requirement_code = %v", options.Prefill["requirement_code"])
	}
	if options.Prefill["requirement_rev"] != float64(fresh.Rev) {
		t.Fatalf("requirement_rev = %v, want %d", options.Prefill["requirement_rev"], fresh.Rev)
	}
	if options.Prefill["goal"] != "Deliver fixed baseline prefill" || options.Prefill["scope"] != "Requirement and epic layers" {
		t.Fatalf("goal/scope prefill = %+v", options.Prefill)
	}
	if options.Prefill["goal_scope"] != "Deliver fixed baseline prefill / Requirement and epic layers" {
		t.Fatalf("goal_scope = %v", options.Prefill["goal_scope"])
	}
	desc, _ := options.Prefill["description"].(string)
	for _, want := range []string{"Existing requirement description", "目标范围：Deliver fixed baseline prefill / Requirement and epic layers", "约束：No schema rewrite；Keep legacy data readable"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q: %q", want, desc)
		}
	}
	constraints, _ := options.Prefill["constraints"].([]any)
	if len(constraints) != 2 || constraints[0] != "No schema rewrite" {
		t.Fatalf("constraints = %#v", options.Prefill["constraints"])
	}
	criteria, _ := options.Prefill["criteria"].([]any)
	if len(criteria) != 2 || criteria[0] != "Prefill carries fixed baseline" {
		t.Fatalf("criteria = %#v", options.Prefill["criteria"])
	}
	roles, _ := options.Prefill["roles"].([]any)
	if len(roles) != 1 {
		t.Fatalf("roles = %#v", options.Prefill["roles"])
	}
	role, _ := roles[0].(map[string]any)
	if role["role"] != "reviewer" {
		t.Fatalf("roles[0] = %#v", roles[0])
	}
	if options.Prefill["priority"] != "high" {
		t.Fatalf("priority = %v", options.Prefill["priority"])
	}
	owner, _ := options.Prefill["owner"].(map[string]any)
	if owner["type"] != SplitOwnerTypeUser || owner["id"] != env.memberA {
		t.Fatalf("owner = %#v", options.Prefill["owner"])
	}
	atts, _ := options.Prefill["attachments"].([]any)
	if len(atts) != 2 {
		t.Fatalf("attachments = %#v", options.Prefill["attachments"])
	}
	seen := map[string]map[string]any{}
	for _, entry := range atts {
		att, _ := entry.(map[string]any)
		id, _ := att["id"].(string)
		seen[id] = att
	}
	for _, want := range []SplitAttachmentRef{
		{ID: att1.ID, Filename: "spec.pdf", ContentType: "application/pdf", SizeBytes: 2048, SHA256: strings.Repeat("a", 64), Rev: 1},
		{ID: att2.ID, Filename: "diagram.png", ContentType: "image/png", SizeBytes: 512, SHA256: strings.Repeat("b", 64), Rev: 1},
	} {
		att := seen[want.ID]
		if att == nil || att["filename"] != want.Filename || att["content_type"] != want.ContentType || att["size_bytes"] != float64(want.SizeBytes) || att["sha256"] != want.SHA256 || att["rev"] != float64(want.Rev) {
			t.Fatalf("attachment ref %s = %#v", want.ID, att)
		}
		if _, hasContent := att["content"]; hasContent {
			t.Fatalf("attachment ref must not carry content: %#v", att)
		}
	}
	custom, _ := options.Prefill["custom"].(map[string]any)
	if len(custom) != 0 {
		t.Fatalf("unmapped custom fields must not be prefilled as mapped: %#v", options.Prefill["custom"])
	}
	unmapped, _ := options.Prefill["unmapped_fields"].([]any)
	if len(unmapped) != 1 || unmapped[0] != "custom_delivery_note" {
		t.Fatalf("unmapped_fields = %#v, want [custom_delivery_note]", options.Prefill["unmapped_fields"])
	}
	src := env.resolve(SplitSourceRequirement, req.ID)
	if src.Snapshot.CustomFields["custom_delivery_note"] != "Only in controlled snapshot" {
		t.Fatalf("controlled source snapshot lost custom field: %#v", src.Snapshot.CustomFields)
	}
	if len(src.UnmappedFields) != 1 || src.UnmappedFields[0] != "custom_delivery_note" {
		t.Fatalf("resolved unmapped fields = %#v", src.UnmappedFields)
	}
	bodyText := rec.Body.String()
	if strings.Contains(bodyText, "private-attachment-bytes") || strings.Contains(bodyText, "private-image-bytes") {
		t.Fatalf("options response leaked attachment content: %s", bodyText)
	}

	// A new authorized attachment changes the canonical snapshot hash so a
	// stale preview cannot be confirmed.
	beforeHash := options.SnapshotHash
	if _, aerr := env.attachments.Create(env.ctx, AttachmentRecord{
		Scope: req.Scope, RequirementID: req.ID, Filename: "third.txt", ContentType: "text/plain",
		SizeBytes: 12, SHA256: strings.Repeat("c", 64), Content: []byte("third"),
	}, env.memberA, env.nextNow()); aerr != nil {
		t.Fatalf("seed third attachment: %+v", aerr)
	}
	after := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if after.SnapshotHash == beforeHash || after.Prefill["baseline_id"] != baseline.ID {
		t.Fatalf("snapshot hash did not change after attachment change: before=%s after=%s", beforeHash, after.SnapshotHash)
	}
	if atts, _ := after.Prefill["attachments"].([]any); len(atts) != 3 {
		t.Fatalf("attachments after third = %#v", after.Prefill["attachments"])
	}
}

func TestSplitB1CreateTwoEpicsAndTraceBoth(t *testing.T) {
	env, writer := newSplitB1Env(t)
	req, baseline := env.eligibleRequirement("Two epics requirement", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if !options.Allowed || options.BaselineID != baseline.ID || options.Prefill["title"] != "Two epics requirement" {
		t.Fatalf("options before split = %+v", options)
	}
	committed, _ := env.createTwoEpicBatchAndCommit(t, req, options)
	if got := len(writer.Calls()); got != 2 {
		t.Fatalf("writer calls = %d, want 2", got)
	}
	ids := map[string]SplitResultItem{}
	for _, item := range committed.Result {
		if item.Kind != SplitKindEpic || !ValidUUID(item.ID) || item.Code == "" || item.ParentID != nil {
			t.Fatalf("result item = %+v", item)
		}
		ids[item.LocalID] = item
	}
	epic1, err := env.epics.GetByID(env.ctx, ids["e1"].ID)
	if err != nil {
		t.Fatalf("get epic e1: %+v", err)
	}
	epic2, err := env.epics.GetByID(env.ctx, ids["e2"].ID)
	if err != nil {
		t.Fatalf("get epic e2: %+v", err)
	}
	if epic1.Title != "Epic Alpha" || epic1.State != EpicStateDraft || epic1.BaselineID != baseline.ID || epic1.RequirementID != req.ID || epic1.OwnerID != env.memberA || len(epic1.Followers) != 1 || epic1.Followers[0] != env.leadA {
		t.Fatalf("epic e1 = %+v", epic1)
	}
	if epic2.Title != "Epic Beta" || epic2.State != EpicStateDraft || epic2.BaselineID != baseline.ID || epic2.RequirementID != req.ID {
		t.Fatalf("epic e2 = %+v", epic2)
	}
	if epic1.Code != ids["e1"].Code || epic2.Code != ids["e2"].Code || epic1.Rev != 1 || epic2.Rev != 1 {
		t.Fatalf("epic codes/revs e1=%+v e2=%+v", epic1, epic2)
	}

	// Options lists both created epics as existing children.
	afterOptions := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if len(afterOptions.Existing) != 2 {
		t.Fatalf("existing after split = %+v", afterOptions.Existing)
	}
	existingIDs := map[string]bool{}
	for _, ex := range afterOptions.Existing {
		existingIDs[ex.ID] = true
	}
	if !existingIDs[epic1.ID] || !existingIDs[epic2.ID] {
		t.Fatalf("existing ids = %+v", afterOptions.Existing)
	}

	// Requirement trace returns the requirement and both epics with edges.
	trace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(trace.Nodes) != 3 || len(trace.Edges) != 2 {
		t.Fatalf("requirement trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
	}
	nodeByKey := map[string]SplitTraceNode{}
	for _, node := range trace.Nodes {
		nodeByKey[splitTraceNodeKey(node.Kind, node.ID)] = node
	}
	reqNode := nodeByKey[splitTraceNodeKey(SplitSourceRequirement, req.ID)]
	if reqNode.Title != req.Title || reqNode.Rev != req.Rev || reqNode.Status != req.State || reqNode.URL != "/collab/requirements/"+req.ID || !strings.HasPrefix(reqNode.Code, "REQ-") {
		t.Fatalf("requirement node = %+v", reqNode)
	}
	for _, epic := range []EpicRecord{epic1, epic2} {
		node := nodeByKey[splitTraceNodeKey(SplitKindEpic, epic.ID)]
		if node.Title != epic.Title || node.Code != epic.Code || node.Rev != 1 || node.Status != EpicStateDraft || node.URL != "/collab/epics/"+epic.ID {
			t.Fatalf("epic trace node = %+v, store = %+v", node, epic)
		}
		wantEdge := SplitTraceEdge{From: splitTraceNodeKey(SplitKindEpic, epic.ID), To: splitTraceNodeKey(SplitSourceRequirement, req.ID), Type: "requirement_epic", Primary: true}
		found := false
		for _, edge := range trace.Edges {
			if edge == wantEdge {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing trace edge %+v in %+v", wantEdge, trace.Edges)
		}
		// Each created epic is traceable on its own and reaches its requirement.
		epicTrace := env.getTrace(t, humanP(env.memberA), SplitKindEpic, epic.ID)
		epicKeys := map[string]bool{}
		for _, n := range epicTrace.Nodes {
			epicKeys[splitTraceNodeKey(n.Kind, n.ID)] = true
		}
		if !epicKeys[splitTraceNodeKey(SplitKindEpic, epic.ID)] || !epicKeys[splitTraceNodeKey(SplitSourceRequirement, req.ID)] || len(epicTrace.Edges) != 2 {
			t.Fatalf("epic trace nodes=%+v edges=%+v", epicTrace.Nodes, epicTrace.Edges)
		}
		if epicTrace.Progress.SyncStatus != SyncStatusPending || epicTrace.Progress.UpdatedAt == "" {
			t.Fatalf("epic trace progress = %+v", epicTrace.Progress)
		}
	}
	if trace.Progress.SyncStatus != SyncStatusPending || trace.Progress.UpdatedAt == "" || trace.NextCursor != "" {
		t.Fatalf("requirement trace progress/cursor = %+v / %q", trace.Progress, trace.NextCursor)
	}

	// Reverse lookup through split origins finds both epics by parent and each
	// epic by target id.
	reader, ok := any(env.store).(SplitOriginReader)
	if !ok {
		t.Fatal("memory split store must implement SplitOriginReader")
	}
	origins, oerr := reader.ListOrigins(env.ctx, SplitOriginQuery{
		Scope: req.Scope, ParentKind: SplitSourceRequirement, ParentID: req.ID, Kind: SplitKindEpic,
	})
	if oerr != nil {
		t.Fatalf("list origins: %+v", oerr)
	}
	if len(origins) != 2 {
		t.Fatalf("origins by parent = %+v", origins)
	}
	for _, origin := range origins {
		if origin.BaselineID != baseline.ID || origin.BatchID != committed.ID || origin.TargetID == "" {
			t.Fatalf("origin = %+v", origin)
		}
		byTarget, terr := reader.ListOrigins(env.ctx, SplitOriginQuery{Scope: req.Scope, TargetID: origin.TargetID, Kind: SplitKindEpic})
		if terr != nil || len(byTarget) != 1 || byTarget[0].ParentID != req.ID || byTarget[0].BatchID != committed.ID {
			t.Fatalf("origin by target %s = %+v err=%+v", origin.TargetID, byTarget, terr)
		}
	}
	wrongTenant := req.Scope
	wrongTenant.TenantID = env.tenantB
	if cross, cerr := reader.ListOrigins(env.ctx, SplitOriginQuery{Scope: wrongTenant, ParentID: req.ID}); cerr != nil || len(cross) != 0 {
		t.Fatalf("cross-tenant origins = %+v err=%+v", cross, cerr)
	}

	// Replaying the confirmation does not duplicate epics, origins or nodes.
	replay := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), committed, uuid.NewString(), committed.TreeHash, committed.SnapshotHash, committed.Rev), http.StatusOK)
	if len(replay.Result) != 2 || len(env.store.Origins()) != 2 || len(writer.Calls()) != 2 {
		t.Fatalf("replay duplicated results: result=%+v origins=%d writer=%d", replay.Result, len(env.store.Origins()), len(writer.Calls()))
	}
	epics, _ := env.epics.List(env.ctx, env.tenantA, env.projAScope(), EpicFilter{})
	if len(epics) != 2 {
		t.Fatalf("epics after replay = %d, want 2", len(epics))
	}
}

func TestSplitB1TracePaginationKeepsCrossPageEdges(t *testing.T) {
	env, _ := newSplitB1Env(t)
	req, _ := env.eligibleRequirement("Paged trace requirement", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	committed, _ := env.createTwoEpicBatchAndCommit(t, req, options)
	resultByLocal := map[string]SplitResultItem{}
	for _, item := range committed.Result {
		resultByLocal[item.LocalID] = item
	}
	epic1, epic2 := resultByLocal["e1"], resultByLocal["e2"]
	reqKey := splitTraceNodeKey(SplitSourceRequirement, req.ID)
	wantNodeKeys := map[string]bool{
		reqKey: true,
		splitTraceNodeKey(SplitKindEpic, epic1.ID): true,
		splitTraceNodeKey(SplitKindEpic, epic2.ID): true,
	}
	wantEdges := []SplitTraceEdge{
		{From: splitTraceNodeKey(SplitKindEpic, epic1.ID), To: reqKey, Type: "requirement_epic", Primary: true},
		{From: splitTraceNodeKey(SplitKindEpic, epic2.ID), To: reqKey, Type: "requirement_epic", Primary: true},
	}
	roots := []struct {
		name string
		kind string
		id   string
	}{
		{"requirement", SplitSourceRequirement, req.ID},
		{"epic-e1", SplitKindEpic, epic1.ID},
		{"epic-e2", SplitKindEpic, epic2.ID},
	}
	for _, root := range roots {
		for _, limit := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/limit-%d", root.name, limit), func(t *testing.T) {
				nodes, edges, pages := splitCollectTrace(t, env, humanP(env.memberA), root.kind, root.id, limit)
				if pages < 2 {
					t.Fatalf("expected multiple pages, got %d", pages)
				}
				if len(nodes) != 3 || len(edges) != 2 {
					t.Fatalf("paged trace union nodes=%+v edges=%+v", nodes, edges)
				}
				for key := range wantNodeKeys {
					if _, ok := nodes[key]; !ok {
						t.Fatalf("missing node %s in paged trace %+v", key, nodes)
					}
				}
				for _, want := range wantEdges {
					if !edges[want] {
						t.Fatalf("missing edge %+v in paged trace %+v", want, edges)
					}
				}
				for edge := range edges {
					if _, ok := nodes[edge.From]; !ok {
						t.Fatalf("edge %+v has unauthorized or missing endpoint %s", edge, edge.From)
					}
					if _, ok := nodes[edge.To]; !ok {
						t.Fatalf("edge %+v has unauthorized or missing endpoint %s", edge, edge.To)
					}
				}
			})
		}
	}

	// Denying epic reads must keep unauthorized neighbors and their edges out
	// of every page, including when the requirement anchor is alone on a page.
	env.policies.Add(Policy{
		ID: testUUID(t, 9812), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermEpicRead, SubjectKind: SubjectUser, SubjectID: env.memberA, Effect: EffectDeny,
	})
	for _, limit := range []int{1, 2} {
		nodes, edges, _ := splitCollectTrace(t, env, humanP(env.memberA), SplitSourceRequirement, req.ID, limit)
		if len(nodes) != 1 || len(edges) != 0 {
			t.Fatalf("denied paged trace limit=%d nodes=%+v edges=%+v", limit, nodes, edges)
		}
		if _, ok := nodes[reqKey]; !ok {
			t.Fatalf("denied paged trace lost requirement anchor: %+v", nodes)
		}
	}
}

func TestSplitB1TraceDefaultPageLimitKeepsLastEpicEdge(t *testing.T) {
	env, _ := newSplitB1Env(t)
	req, baseline := env.eligibleRequirement("Default page trace requirement", nil)
	const epicCount = 50
	var lastEpic EpicRecord
	wantEdges := map[SplitTraceEdge]bool{}
	for i := 0; i < epicCount; i++ {
		epic := env.seedEpic(req, baseline.ID, fmt.Sprintf("Default page epic %02d", i), EpicStateDraft)
		lastEpic = epic
		wantEdges[SplitTraceEdge{
			From:    splitTraceNodeKey(SplitKindEpic, epic.ID),
			To:      splitTraceNodeKey(SplitSourceRequirement, req.ID),
			Type:    "requirement_epic",
			Primary: true,
		}] = true
	}
	roots := []struct {
		name string
		kind string
		id   string
	}{
		{"requirement", SplitSourceRequirement, req.ID},
		{"epic", SplitKindEpic, lastEpic.ID},
	}
	for _, root := range roots {
		t.Run(root.name, func(t *testing.T) {
			nodes, edges, pages := splitCollectTrace(t, env, humanP(env.memberA), root.kind, root.id, 0)
			if pages != 2 {
				t.Fatalf("default limit pages = %d, want 2", pages)
			}
			if len(nodes) != epicCount+1 || len(edges) != epicCount {
				t.Fatalf("default paged trace nodes=%d edges=%d, want %d/%d", len(nodes), len(edges), epicCount+1, epicCount)
			}
			for want := range wantEdges {
				if !edges[want] {
					t.Fatalf("default paged trace missing edge %+v", want)
				}
			}
		})
	}
}

// splitAssertOriginQueryValidation exercises the shared ListOrigins contract
// against either store: an exact valid scope is required, malformed filters
// are rejected, and a valid cross-tenant scope returns no rows.
func splitAssertOriginQueryValidation(t *testing.T, reader SplitOriginReader, base SplitOriginQuery, crossScope Scope, wantRows int) {
	t.Helper()
	rows, err := reader.ListOrigins(context.Background(), base)
	if err != nil || len(rows) != wantRows {
		t.Fatalf("ListOrigins valid query = %+v err=%+v, want %d rows", rows, err, wantRows)
	}
	valid := base.Scope
	badScopes := []struct {
		name  string
		scope Scope
	}{
		{"empty scope", Scope{}},
		{"missing tenant", Scope{Kind: valid.Kind, WorkspaceID: valid.WorkspaceID, ProjectID: valid.ProjectID}},
		{"missing kind", Scope{TenantID: valid.TenantID, WorkspaceID: valid.WorkspaceID, ProjectID: valid.ProjectID}},
		{"missing workspace", Scope{Kind: ScopeKindProject, TenantID: valid.TenantID, ProjectID: valid.ProjectID}},
		{"missing project", Scope{Kind: ScopeKindProject, TenantID: valid.TenantID, WorkspaceID: valid.WorkspaceID}},
		{"tenant with finer id", Scope{Kind: ScopeKindTenant, TenantID: valid.TenantID, ProjectID: valid.ProjectID}},
		{"workspace with project", Scope{Kind: ScopeKindWorkspace, TenantID: valid.TenantID, WorkspaceID: valid.WorkspaceID, ProjectID: valid.ProjectID}},
		{"invalid tenant id", Scope{Kind: ScopeKindTenant, TenantID: "not-a-uuid"}},
	}
	for _, tc := range badScopes {
		q := base
		q.Scope = tc.scope
		if _, qerr := reader.ListOrigins(context.Background(), q); qerr == nil || qerr.Status != http.StatusBadRequest || qerr.Code != CodeInvalidField {
			t.Fatalf("%s: error = %+v, want 400 %s", tc.name, qerr, CodeInvalidField)
		}
	}
	badFilters := []struct {
		name   string
		mutate func(*SplitOriginQuery)
	}{
		{"invalid parent_id", func(q *SplitOriginQuery) { q.ParentID = "not-a-uuid" }},
		{"invalid baseline_id", func(q *SplitOriginQuery) { q.BaselineID = "bad" }},
		{"invalid target_id", func(q *SplitOriginQuery) { q.TargetID = "bad" }},
		{"invalid batch_id", func(q *SplitOriginQuery) { q.BatchID = "bad" }},
		{"long parent_kind", func(q *SplitOriginQuery) { q.ParentKind = strings.Repeat("x", 65) }},
		{"long kind", func(q *SplitOriginQuery) { q.Kind = strings.Repeat("x", 65) }},
	}
	for _, tc := range badFilters {
		q := base
		tc.mutate(&q)
		if _, qerr := reader.ListOrigins(context.Background(), q); qerr == nil || qerr.Status != http.StatusBadRequest || qerr.Code != CodeInvalidField {
			t.Fatalf("%s: error = %+v, want 400 %s", tc.name, qerr, CodeInvalidField)
		}
	}
	cross := base
	cross.Scope = crossScope
	crossRows, cerr := reader.ListOrigins(context.Background(), cross)
	if cerr != nil || len(crossRows) != 0 {
		t.Fatalf("cross-tenant ListOrigins = %+v err=%+v, want 0 rows", crossRows, cerr)
	}
}

func TestSplitB1ListOriginsValidationConformance(t *testing.T) {
	env, _ := newSplitB1Env(t)
	req, _ := env.eligibleRequirement("Origins validation requirement", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	env.createTwoEpicBatchAndCommit(t, req, options)
	reader, ok := any(env.store).(SplitOriginReader)
	if !ok {
		t.Fatal("memory split store must implement SplitOriginReader")
	}
	crossScope := req.Scope
	crossScope.TenantID = env.tenantB
	splitAssertOriginQueryValidation(t, reader, SplitOriginQuery{
		Scope:      req.Scope,
		ParentKind: SplitSourceRequirement,
		ParentID:   req.ID,
		Kind:       SplitKindEpic,
	}, crossScope, 2)
}

func TestSplitB1TraceIncludesLegacyManualEpicWithoutOrigin(t *testing.T) {
	env, _ := newSplitB1Env(t)
	req, baseline := env.eligibleRequirement("Legacy trace requirement", nil)
	legacy := env.seedEpic(req, baseline.ID, "Manual legacy epic", EpicStateDraft)
	if got := len(env.store.Origins()); got != 0 {
		t.Fatalf("legacy seed must not write origins: %d", got)
	}
	trace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(trace.Nodes) != 2 || len(trace.Edges) != 1 {
		t.Fatalf("legacy trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
	}
	found := false
	for _, node := range trace.Nodes {
		if node.Kind == SplitKindEpic && node.ID == legacy.ID && node.Title == legacy.Title && node.Code == legacy.Code {
			found = true
		}
	}
	if !found {
		t.Fatalf("legacy epic missing from trace: %+v", trace.Nodes)
	}
	epicTrace := env.getTrace(t, humanP(env.memberA), SplitKindEpic, legacy.ID)
	if len(epicTrace.Nodes) != 2 || len(epicTrace.Edges) != 1 {
		t.Fatalf("legacy epic trace nodes=%+v edges=%+v", epicTrace.Nodes, epicTrace.Edges)
	}
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if len(options.Existing) != 1 || options.Existing[0].ID != legacy.ID {
		t.Fatalf("legacy existing = %+v", options.Existing)
	}

	// Hiding epic reads removes epics and edges from the requirement trace.
	env.policies.Add(Policy{
		ID: testUUID(t, 9811), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermEpicRead, SubjectKind: SubjectUser, SubjectID: env.memberA, Effect: EffectDeny,
	})
	hidden := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(hidden.Nodes) != 1 || hidden.Nodes[0].Kind != SplitSourceRequirement || len(hidden.Edges) != 0 {
		t.Fatalf("hidden trace leaked epic: nodes=%+v edges=%+v", hidden.Nodes, hidden.Edges)
	}
}

func TestSplitB1RejectionsCreateNothingAndRunNothing(t *testing.T) {
	t.Run("unreviewed requirement is rejected with GATE_PENDING", func(t *testing.T) {
		env, writer := newSplitB1Env(t)
		req := env.seedRequirement("Unreviewed requirement", env.template, TemplateStateInDevelopment, nil)
		env.confirmBaseline(req)
		fresh, err := env.reqs.GetByID(env.ctx, req.ID)
		if err != nil {
			t.Fatalf("reload requirement: %+v", err)
		}
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if options.Allowed || !splitHasBlocker(options.Blockers, SplitBlockerGatePending, "review") {
			t.Fatalf("options allowed=%v blockers=%+v", options.Allowed, options.Blockers)
		}
		status, code := env.tryCreateEpicBatch(t, fresh, options, options.SnapshotHash)
		if status != http.StatusConflict || code != CodeGatePending {
			t.Fatalf("create unreviewed status=%d code=%s, want 409 GATE_PENDING", status, code)
		}
		if got := splitMemoryBatchCount(env); got != 0 {
			t.Fatalf("batches created = %d, want 0", got)
		}
		splitAssertNoCreation(t, env, writer)
	})

	t.Run("unconfirmed baseline is rejected with BASELINE_REQUIRED", func(t *testing.T) {
		env, writer := newSplitB1Env(t)
		req := env.seedRequirement("Unconfirmed requirement", env.template, TemplateStateInDevelopment, nil)
		env.passReview(req)
		fresh, err := env.reqs.GetByID(env.ctx, req.ID)
		if err != nil {
			t.Fatalf("reload requirement: %+v", err)
		}
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if options.Allowed || !splitHasBlocker(options.Blockers, SplitBlockerBaselineRequired, "baseline") {
			t.Fatalf("options allowed=%v blockers=%+v", options.Allowed, options.Blockers)
		}
		status, code := env.tryCreateEpicBatch(t, fresh, options, options.SnapshotHash)
		if status != http.StatusUnprocessableEntity || code != CodeBaselineRequired {
			t.Fatalf("create unconfirmed status=%d code=%s, want 422 BASELINE_REQUIRED", status, code)
		}
		if got := splitMemoryBatchCount(env); got != 0 {
			t.Fatalf("batches created = %d, want 0", got)
		}
		splitAssertNoCreation(t, env, writer)
	})

	t.Run("unaccepted handover is rejected with HANDOVER_PENDING", func(t *testing.T) {
		env, writer := newSplitB1Env(t)
		tpl := env.seedTemplate("required handover b1", splitTestHandoverTemplateConfig())
		req := env.seedRequirement("Handover pending requirement", tpl, TemplateStateInDevelopment, nil)
		env.passReview(req)
		env.confirmBaseline(req)
		fresh, err := env.reqs.GetByID(env.ctx, req.ID)
		if err != nil {
			t.Fatalf("reload requirement: %+v", err)
		}
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if options.Allowed || !splitHasBlocker(options.Blockers, SplitBlockerHandoverPending, "handover") {
			t.Fatalf("options allowed=%v blockers=%+v", options.Allowed, options.Blockers)
		}
		status, code := env.tryCreateEpicBatch(t, fresh, options, options.SnapshotHash)
		if status != http.StatusConflict || code != "HANDOVER_PENDING" {
			t.Fatalf("create handover-pending status=%d code=%s, want 409 HANDOVER_PENDING", status, code)
		}
		if got := splitMemoryBatchCount(env); got != 0 {
			t.Fatalf("batches created = %d, want 0", got)
		}
		splitAssertNoCreation(t, env, writer)
	})

	t.Run("old baseline and stale version are rejected with BASELINE_CHANGED", func(t *testing.T) {
		env, writer := newSplitB1Env(t)
		req, firstBaseline := env.eligibleRequirement("Old baseline requirement", nil)
		oldOptions := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if !oldOptions.Allowed || oldOptions.BaselineID != firstBaseline.ID {
			t.Fatalf("old options = %+v", oldOptions)
		}
		steps := []SplitStep{splitManualStep(SplitKindEpic)}
		createBody := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": oldOptions.SourceRev},
			"snapshot_hash":    oldOptions.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		batch := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		tree := []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Old baseline epic one"),
			splitTestNode("e2", "", SplitKindEpic, "Old baseline epic two"),
		}
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), tree, steps, false), http.StatusOK)

		// A newer confirmed baseline makes the old batch and old snapshot stale.
		env.confirmBaseline(req)
		fresh, err := env.reqs.GetByID(env.ctx, req.ID)
		if err != nil {
			t.Fatalf("reload requirement: %+v", err)
		}
		newOptions := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if !newOptions.Allowed || newOptions.BaselineID == firstBaseline.ID || newOptions.SnapshotHash == oldOptions.SnapshotHash {
			t.Fatalf("new options = %+v", newOptions)
		}
		confirmRec := env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev)
		assertError(t, confirmRec, http.StatusConflict, "BASELINE_CHANGED")
		if got := len(writer.Calls()); got != 0 {
			t.Fatalf("writer called on stale confirm: %d", got)
		}
		splitAssertNoCreation(t, env, writer)

		status, code := env.tryCreateEpicBatch(t, fresh, newOptions, oldOptions.SnapshotHash)
		if status != http.StatusConflict || code != "BASELINE_CHANGED" {
			t.Fatalf("stale snapshot create status=%d code=%s, want 409 BASELINE_CHANGED", status, code)
		}
		if got := splitMemoryBatchCount(env); got != 1 {
			t.Fatalf("stale create added batch: batches=%d, want 1", got)
		}
		splitAssertNoCreation(t, env, writer)
	})
}

func TestSplitEpicWriterValidation(t *testing.T) {
	writer := NewSplitEpicWriter(&noTxPGExecutor{})
	ident := Identity{TenantID: testUUID(t, 2), UserID: testUUID(t, 1), EffectiveUserID: testUUID(t, 1)}
	scope := Scope{Kind: ScopeKindProject, TenantID: testUUID(t, 2), WorkspaceID: testUUID(t, 3), ProjectID: testUUID(t, 4)}
	base := SplitTargetWriteRequest{
		Identity: ident, Scope: scope, SourceKind: SplitSourceRequirement,
		SourceID: testUUID(t, 5), BaselineID: testUUID(t, 6),
		Node: SplitNode{LocalID: "e1", Kind: SplitKindEpic, Fields: SplitNodeFields{Title: "Valid epic", Criteria: []string{"c"}}},
	}
	mutate := func(fn func(*SplitTargetWriteRequest)) SplitTargetWriteRequest {
		out := base
		out.Node = base.Node
		out.Node.Fields = base.Node.Fields
		out.Node.Fields.Criteria = append([]string{}, base.Node.Fields.Criteria...)
		fn(&out)
		return out
	}
	cases := []struct {
		name   string
		req    SplitTargetWriteRequest
		status int
		code   string
	}{
		{"wrong kind", mutate(func(r *SplitTargetWriteRequest) { r.Node.Kind = SplitKindStory }), http.StatusBadRequest, CodeInvalidField},
		{"wrong source kind", mutate(func(r *SplitTargetWriteRequest) { r.SourceKind = SplitSourceEpic }), http.StatusBadRequest, CodeInvalidField},
		{"non-root parent", mutate(func(r *SplitTargetWriteRequest) { r.Parent = &SplitCreatedTarget{ID: testUUID(t, 7)} }), http.StatusBadRequest, CodeInvalidField},
		{"invalid scope", mutate(func(r *SplitTargetWriteRequest) { r.Scope = Scope{} }), http.StatusBadRequest, CodeInvalidField},
		{"invalid source id", mutate(func(r *SplitTargetWriteRequest) { r.SourceID = "not-a-uuid" }), http.StatusBadRequest, CodeInvalidField},
		{"invalid baseline", mutate(func(r *SplitTargetWriteRequest) { r.BaselineID = "not-a-uuid" }), http.StatusBadRequest, CodeInvalidField},
		{"agent actor", mutate(func(r *SplitTargetWriteRequest) { r.Identity.UserID = "" }), http.StatusForbidden, CodeHumanRequired},
		{"blank title", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Title = "  " }), http.StatusBadRequest, CodeInvalidField},
		{"agent owner", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeAgent, ID: testUUID(t, 8)}
		}), http.StatusBadRequest, CodeInvalidField},
		{"bad owner", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: "bad"}
		}), http.StatusBadRequest, CodeInvalidField},
		{"bad follower", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Followers = []string{"bad"} }), http.StatusBadRequest, CodeInvalidField},
		{"missing transaction", mutate(func(r *SplitTargetWriteRequest) {}), http.StatusInternalServerError, CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := writer.CreateSplitTarget(context.Background(), nil, tc.req)
			if err == nil {
				t.Fatalf("expected error %d %s, got nil", tc.status, tc.code)
			}
			if err.Status != tc.status || err.Code != tc.code {
				t.Fatalf("error = %d %s (%s), want %d %s", err.Status, err.Code, err.Message, tc.status, tc.code)
			}
		})
	}
	nilWriter := NewSplitEpicWriter(nil)
	if _, err := nilWriter.CreateSplitTarget(context.Background(), nil, base); err == nil || err.Code != CodeInternal {
		t.Fatalf("nil writer error = %+v", err)
	}
}

type splitPGSeeder struct {
	pool *pgxpool.Pool
	env  *splitBatchTestEnv
	t    *testing.T
}

func (s *splitPGSeeder) countEpicsForRequirement(reqID string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM collab.epic WHERE requirement_id = $1::uuid`, reqID).Scan(&n); err != nil {
		s.t.Fatalf("count epics: %v", err)
	}
	return n
}

func (s *splitPGSeeder) countOriginsForBatch(batchID string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM collab.split_origin WHERE batch_id = $1::uuid`, batchID).Scan(&n); err != nil {
		s.t.Fatalf("count origins: %v", err)
	}
	return n
}

func (s *splitPGSeeder) countStreamEvents(batchID string) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2`, s.env.tenantA, "split:"+batchID).Scan(&n); err != nil {
		s.t.Fatalf("count events: %v", err)
	}
	return n
}

func TestPGSplitB1EpicWriterIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	newEnv := func() *splitBatchTestEnv {
		epicStore := NewPGEpicStoreWithTx(pool, pool)
		return newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.Epics = epicStore
			deps.Batches = NewPGSplitBatchStoreWithTx(pool, pool)
			deps.Writers[SplitKindEpic] = NewSplitEpicWriter(pool)
		})
	}

	t.Run("two epic roots commit atomically with origins and reverse lookup", func(t *testing.T) {
		env := newEnv()
		req, baseline := env.eligibleRequirement("PG B1 two epics", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if !options.Allowed || options.BaselineID != baseline.ID {
			t.Fatalf("options = %+v", options)
		}
		committed, _ := env.createTwoEpicBatchAndCommit(t, req, options)
		seeder := &splitPGSeeder{pool: pool, env: env, t: t}
		if got := seeder.countEpicsForRequirement(req.ID); got != 2 {
			t.Fatalf("PG epic rows = %d, want 2", got)
		}
		rows, err := pool.Query(ctx, `SELECT id::text, code, title, state, baseline_id::text, requirement_id::text,
			COALESCE(owner_id::text, ''), followers_json, progress, rev, created_by::text, updated_by::text
			FROM collab.epic WHERE requirement_id = $1::uuid ORDER BY title ASC`, req.ID)
		if err != nil {
			t.Fatalf("query PG epics: %v", err)
		}
		defer rows.Close()
		resultByID := map[string]SplitResultItem{}
		resultByLocal := map[string]SplitResultItem{}
		for _, item := range committed.Result {
			resultByID[item.ID] = item
			resultByLocal[item.LocalID] = item
		}
		type pgEpicRow struct {
			id, code, title, state, baselineID, requirementID, ownerID string
			followers                                                  []string
			progress                                                   int
			rev                                                        int64
			createdBy, updatedBy                                       string
		}
		var gotRows []pgEpicRow
		for rows.Next() {
			var row pgEpicRow
			var followersJSON []byte
			if serr := rows.Scan(&row.id, &row.code, &row.title, &row.state, &row.baselineID, &row.requirementID,
				&row.ownerID, &followersJSON, &row.progress, &row.rev, &row.createdBy, &row.updatedBy); serr != nil {
				t.Fatalf("scan PG epic: %v", serr)
			}
			if jerr := json.Unmarshal(followersJSON, &row.followers); jerr != nil {
				t.Fatalf("decode followers: %v", jerr)
			}
			gotRows = append(gotRows, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate PG epics: %v", err)
		}
		if len(gotRows) != 2 || gotRows[0].title != "Epic Alpha" || gotRows[1].title != "Epic Beta" {
			t.Fatalf("PG epic rows = %+v", gotRows)
		}
		for _, row := range gotRows {
			item, ok := resultByID[row.id]
			if !ok || item.Code != row.code || !strings.HasPrefix(row.code, "EP-") {
				t.Fatalf("result/code mismatch row=%+v item=%+v", row, item)
			}
			if row.state != EpicStateDraft || row.baselineID != baseline.ID || row.requirementID != req.ID || row.rev != 1 || row.progress != 0 {
				t.Fatalf("PG epic fields = %+v", row)
			}
			if row.createdBy != env.memberA || row.updatedBy != env.memberA {
				t.Fatalf("PG epic audit = %+v", row)
			}
		}
		if gotRows[0].ownerID != env.memberA || len(gotRows[0].followers) != 1 || gotRows[0].followers[0] != env.leadA {
			t.Fatalf("PG epic owner/followers = %+v", gotRows[0])
		}
		if got := seeder.countOriginsForBatch(committed.ID); got != 2 {
			t.Fatalf("PG origin rows = %d, want 2", got)
		}
		if got := seeder.countStreamEvents(committed.ID); got != 1 {
			t.Fatalf("PG split events = %d, want 1", got)
		}
		// The PG-written epics are immediately traceable through the trace
		// endpoint and listed as existing children in options.
		afterOptions := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if len(afterOptions.Existing) != 2 {
			t.Fatalf("PG options existing after commit = %+v", afterOptions.Existing)
		}
		trace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
		if len(trace.Nodes) != 3 || len(trace.Edges) != 2 {
			t.Fatalf("PG requirement trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
		}
		wantTitle := map[string]string{"e1": "Epic Alpha", "e2": "Epic Beta"}
		for _, item := range committed.Result {
			epicTrace := env.getTrace(t, humanP(env.memberA), SplitKindEpic, item.ID)
			if len(epicTrace.Nodes) != 3 || len(epicTrace.Edges) != 2 {
				t.Fatalf("PG epic trace for %s nodes=%+v edges=%+v", item.ID, epicTrace.Nodes, epicTrace.Edges)
			}
			found := false
			for _, node := range epicTrace.Nodes {
				if node.Kind == SplitKindEpic && node.ID == item.ID && node.Code == item.Code && node.Title == wantTitle[item.LocalID] {
					found = true
				}
			}
			if !found {
				t.Fatalf("PG epic trace missing node for %+v: %+v", item, epicTrace.Nodes)
			}
		}
		pgStore := NewPGSplitBatchStore(pool)
		origins, lerr := pgStore.ListOrigins(ctx, SplitOriginQuery{
			Scope: req.Scope, ParentKind: SplitSourceRequirement, ParentID: req.ID, Kind: SplitKindEpic,
		})
		if lerr != nil || len(origins) != 2 {
			t.Fatalf("PG ListOrigins by parent = %+v err=%+v", origins, lerr)
		}
		targetIDs := map[string]bool{}
		for _, origin := range origins {
			if origin.BaselineID != baseline.ID || origin.BatchID != committed.ID || origin.ParentKind != SplitSourceRequirement || origin.ParentID != req.ID {
				t.Fatalf("PG origin = %+v", origin)
			}
			targetIDs[origin.TargetID] = true
			byTarget, terr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: req.Scope, TargetID: origin.TargetID, Kind: SplitKindEpic})
			if terr != nil || len(byTarget) != 1 || byTarget[0].TargetID != origin.TargetID {
				t.Fatalf("PG ListOrigins by target = %+v err=%+v", byTarget, terr)
			}
		}
		if !targetIDs[resultByLocal["e1"].ID] || !targetIDs[resultByLocal["e2"].ID] {
			t.Fatalf("PG origins targets = %+v", targetIDs)
		}
		if none, nerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: req.Scope, ParentID: req.ID, Kind: SplitKindStory}); nerr != nil || len(none) != 0 {
			t.Fatalf("PG ListOrigins kind filter = %+v err=%+v", none, nerr)
		}
		wrongTenant := req.Scope
		wrongTenant.TenantID = env.tenantB
		if cross, cerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: wrongTenant, ParentID: req.ID}); cerr != nil || len(cross) != 0 {
			t.Fatalf("PG ListOrigins cross-tenant = %+v err=%+v", cross, cerr)
		}
		splitAssertOriginQueryValidation(t, pgStore, SplitOriginQuery{
			Scope:      req.Scope,
			ParentKind: SplitSourceRequirement,
			ParentID:   req.ID,
			Kind:       SplitKindEpic,
		}, wrongTenant, 2)
		// Cross-page trace traversal over PG origins also keeps both edges.
		for _, limit := range []int{1, 2} {
			nodes, edges, pages := splitCollectTrace(t, env, humanP(env.memberA), SplitSourceRequirement, req.ID, limit)
			if pages < 2 || len(nodes) != 3 || len(edges) != 2 {
				t.Fatalf("PG paged trace limit=%d pages=%d nodes=%+v edges=%+v", limit, pages, nodes, edges)
			}
		}
	})

	t.Run("later node failure rolls back epics origins receipts and events", func(t *testing.T) {
		env := newEnv()
		req, baseline := env.eligibleRequirement("PG B1 rollback", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic)}
		createBody := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": options.SourceRev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		batch := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		tree := []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Rollback epic one"),
			splitTestNode("e2", "", SplitKindEpic, "Rollback epic two"),
		}
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), tree, steps, false), http.StatusOK)
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, BatchID: batch.ID, LocalID: "e1", Kind: SplitKindEpic, Index: 0}, nil)
		confirmRec := env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev)
		assertError(t, confirmRec, http.StatusServiceUnavailable, "FAULT_INJECTED")
		seeder := &splitPGSeeder{pool: pool, env: env, t: t}
		if got := seeder.countEpicsForRequirement(req.ID); got != 0 {
			t.Fatalf("PG epic rows after rollback = %d, want 0", got)
		}
		if got := seeder.countOriginsForBatch(batch.ID); got != 0 {
			t.Fatalf("PG origin rows after rollback = %d, want 0", got)
		}
		if got := seeder.countStreamEvents(batch.ID); got != 0 {
			t.Fatalf("PG split events after rollback = %d, want 0", got)
		}
		var confirmReceipts int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_receipt WHERE batch_id = $1::uuid AND operation LIKE '%confirm%'`, batch.ID).Scan(&confirmReceipts); err != nil {
			t.Fatalf("count confirm receipts: %v", err)
		}
		if confirmReceipts != 0 {
			t.Fatalf("confirm receipts after rollback = %d, want 0", confirmReceipts)
		}
		var status string
		var rev int64
		if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.split_batch WHERE id = $1::uuid`, batch.ID).Scan(&status, &rev); err != nil {
			t.Fatalf("load batch after rollback: %v", err)
		}
		if status != SplitBatchStatusReview || rev != updated.Rev {
			t.Fatalf("batch after rollback status=%s rev=%d want review/%d", status, rev, updated.Rev)
		}
		pgStore := NewPGSplitBatchStore(pool)
		if origins, oerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: req.Scope, ParentID: req.ID, Kind: SplitKindEpic}); oerr != nil || len(origins) != 0 {
			t.Fatalf("PG ListOrigins after rollback = %+v err=%+v", origins, oerr)
		}

		// Clearing the fault and retrying creates exactly one complete set.
		env.faults.Clear()
		retry := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
		if retry.Status != SplitBatchStatusCommitted || len(retry.Result) != 2 || retry.Result[0].Code == "" || retry.Result[1].Code == "" {
			t.Fatalf("retry outcome = %+v", retry)
		}
		if got := seeder.countEpicsForRequirement(req.ID); got != 2 {
			t.Fatalf("PG epic rows after retry = %d, want 2", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.epic WHERE requirement_id = $1::uuid AND baseline_id = $2::uuid`, req.ID, baseline.ID); got != 2 {
			t.Fatalf("PG epic rows bound to baseline after retry = %d, want 2", got)
		}
		if got := seeder.countOriginsForBatch(batch.ID); got != 2 {
			t.Fatalf("PG origin rows after retry = %d, want 2", got)
		}
		if got := seeder.countStreamEvents(batch.ID); got != 1 {
			t.Fatalf("PG split events after retry = %d, want 1", got)
		}
	})
}
