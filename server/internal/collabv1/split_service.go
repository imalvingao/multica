package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SplitCreateRequest is the POST /split/batches body.
type SplitCreateRequest struct {
	Source          SplitSourceRef `json:"source"`
	SnapshotHash    string         `json:"snapshot_hash"`
	Steps           []SplitStep    `json:"steps"`
	IncludeChildren bool           `json:"include_children"`
}

// SplitTreeRequest is the PUT /split/batches/{b}/tree body.
type SplitTreeRequest struct {
	Nodes           []SplitNode `json:"nodes"`
	Steps           []SplitStep `json:"steps"`
	IncludeChildren bool        `json:"include_children"`
}

// SplitGenerateRequest is the POST /split/batches/{b}/generate body.
type SplitGenerateRequest struct {
	Step    string `json:"step"`
	RetryOf *int   `json:"retry_of,omitempty"`
}

// SplitCancelRequest is the POST /split/batches/{b}/cancel body.
type SplitCancelRequest struct{}

// SplitConfirmRequest is the POST /split/batches/{b}/confirm body.
type SplitConfirmRequest struct {
	TreeHash     string `json:"tree_hash"`
	SnapshotHash string `json:"snapshot_hash"`
}

// SplitRetryEventView is the POST /split/events/{id}/retry response.
type SplitRetryEventView struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"`
}

// SplitPolicyView is the GET/PUT /templates/{id}/split-policy response.
type SplitPolicyView struct {
	Rev    int64             `json:"rev"`
	Config SplitPolicyConfig `json:"config"`
}

// SplitTemplatePort resolves the owning scope of a template for policy auth.
type SplitTemplatePort interface {
	TemplateScope(ctx context.Context, templateID string) (Scope, bool, *Error)
}

// SplitService implements the split.v1 candidate generation, atomic confirm
// and trace endpoints described by ARC-MUL-372.
type SplitService struct {
	Store     SplitStore
	Sources   SplitSourcePort
	Commit    SplitCommitPort
	Agents    SplitAgentPort
	TracePort SplitTracePort
	Templates SplitTemplatePort
	authz     *Authorizer
	Audit     AuditSink
	Now       func() time.Time
	Tx        PGTxBeginner
}

// NewSplitService builds a split service with safe defaults.
func NewSplitService(deps SplitDeps) *SplitService {
	svc := &SplitService{
		Store:     deps.Store,
		Sources:   deps.Sources,
		Commit:    deps.Commit,
		Agents:    deps.Agents,
		TracePort: deps.TracePort,
		Templates: deps.Templates,
		Audit:     deps.Audit,
		Now:       deps.Now,
		Tx:        deps.Tx,
	}
	if svc.Store == nil {
		svc.Store = NewMemorySplitStore()
	}
	if svc.Audit == nil {
		svc.Audit = NopAuditSink{}
	}
	if svc.Now == nil {
		svc.Now = time.Now
	}
	return svc
}

// SplitDeps aggregates split service dependencies.
type SplitDeps struct {
	Store     SplitStore
	Sources   SplitSourcePort
	Commit    SplitCommitPort
	Agents    SplitAgentPort
	TracePort SplitTracePort
	Templates SplitTemplatePort
	Audit     AuditSink
	Now       func() time.Time
	Tx        PGTxBeginner
}

func (s *SplitService) now() time.Time { return s.Now().UTC() }

func (s *SplitService) audit(ctx context.Context, id Identity, action, targetType, targetID, result, reason string, extras map[string]any) {
	if s.Audit == nil {
		return
	}
	rec := AuditRecord{
		OccurredAt: s.now(), TenantID: id.TenantID, Category: AuditCategoryCollab,
		Action: action, ActorType: id.ActorType, ActorID: id.ActorID(),
		TargetType: targetType, TargetID: targetID, Result: result,
		ReasonCode: reason, Metadata: extras,
	}
	s.Audit.Record(ctx, rec)
}

func (s *SplitService) authzObject(ctx context.Context, id Identity, perm Permission, scope Scope, kind, resourceID string, rev int64) *Error {
	if s.authz == nil {
		return ErrInternal()
	}
	meta := &ResourceMeta{ID: resourceID, Kind: kind, Subtype: kind, Scope: scope, Rev: rev}
	if _, err := s.authz.AuthorizeObject(ctx, id, perm, scope, meta); err != nil {
		return err
	}
	return nil
}

func splitSourcePerm(kind string) Permission {
	switch kind {
	case SplitSourceRequirement:
		return PermRequirementRead
	case SplitSourceEpic:
		return PermEpicRead
	case SplitSourceStory:
		return PermStoryRead
	default:
		return PermStoryRead
	}
}

func splitCreatePerm(kind string) Permission {
	switch kind {
	case SplitKindEpic:
		return PermEpicCreate
	case SplitKindStory:
		return PermStoryCreate
	default:
		return PermStoryUpdate
	}
}

func splitBlockerError(blockers []SplitBlocker) *Error {
	for _, b := range blockers {
		switch b.Code {
		case "BASELINE_REQUIRED":
			return errSplitBaselineRequired(b.Field)
		case "BASELINE_CHANGED":
			return errSplitBaselineChanged(b.Field)
		case CodeRoleUnmapped:
			return errSplitRoleUnmapped(b.Field)
		case "HANDOVER_PENDING":
			return errSplitHandoverPending(b.Field)
		case "SOLUTION_REQUIRED":
			return newError(http.StatusUnprocessableEntity, "SOLUTION_REQUIRED", "a solution is required for this layer", b.Field)
		case "PORT_UNAVAILABLE":
			return errSplitPortUnavailable(b.Field)
		case "NOT_REVIEWED", "REVIEW_PENDING", "GATE_PENDING":
			return newError(http.StatusConflict, CodeGatePending, "review has not passed", b.Field)
		case "NOT_RD_ALLOWED", "ROLE_FORBIDDEN", "FORBIDDEN":
			return newError(http.StatusForbidden, CodeRoleForbidden, "research and development is not allowed", b.Field)
		case "ARCHIVED":
			return newError(http.StatusConflict, CodeInvalidEdge, "source is archived", b.Field)
		default:
			return newError(http.StatusConflict, b.Code, "source is not eligible for splitting", b.Field)
		}
	}
	return nil
}

func validateSplitKey(key string) *Error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key is required for write requests")
	}
	if !ValidUUID(key) {
		return ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key must be a UUID")
	}
	return nil
}

func splitHashPayload(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func splitViewJSON(view *SplitBatchView) json.RawMessage {
	raw, _ := json.Marshal(view)
	return raw
}

func (s *SplitService) replayReceipt(ctx context.Context, id Identity, op, key, requestHash string) (*SplitBatchView, int, bool, *Error) {
	rc, ok, err := s.Store.GetReceipt(ctx, id.TenantID, id.ActorID(), op, key)
	if err != nil {
		return nil, 0, false, err
	}
	if !ok {
		return nil, 0, false, nil
	}
	if rc.RequestHash != requestHash {
		return nil, 0, false, errSplitKeyReused()
	}
	var view SplitBatchView
	if uerr := json.Unmarshal(rc.Response, &view); uerr != nil {
		return nil, 0, false, ErrInternal()
	}
	return &view, rc.StatusCode, true, nil
}

func (s *SplitService) storeReceipt(ctx context.Context, id Identity, op, key, requestHash, batchID string, status int, view *SplitBatchView) *Error {
	return s.Store.PutReceipt(ctx, SplitReceipt{
		TenantID: id.TenantID, ActorID: id.ActorID(), Operation: op, Key: key,
		RequestHash: requestHash, BatchID: batchID, StatusCode: status,
		Response: splitViewJSON(view), CreatedAt: s.now(),
	})
}

func (s *SplitService) loadBatch(ctx context.Context, id Identity, batchID string) (SplitBatch, *Error) {
	if !ValidUUID(batchID) {
		return SplitBatch{}, ErrInvalidField("batch_id", "batch id must be a UUID")
	}
	b, err := s.Store.GetBatch(ctx, id.TenantID, batchID)
	if err != nil {
		return SplitBatch{}, err
	}
	if b.TenantID != id.TenantID {
		return SplitBatch{}, ErrNotFound()
	}
	return b, nil
}

func (s *SplitService) authorizeBatch(ctx context.Context, id Identity, b SplitBatch, perm Permission) *Error {
	return s.authzObject(ctx, id, perm, b.Scope, "split_batch", b.ID, b.Rev)
}

func (s *SplitService) authorizeBatchCreate(ctx context.Context, id Identity, b SplitBatch) *Error {
	perms := map[Permission]bool{splitSourcePerm(b.Source.Kind): true}
	for _, n := range b.Nodes {
		perms[splitCreatePerm(n.Kind)] = true
	}
	for _, step := range b.Steps {
		perms[splitCreatePerm(step.Kind)] = true
	}
	ordered := make([]Permission, 0, len(perms))
	for p := range perms {
		ordered = append(ordered, p)
	}
	for _, p := range ordered {
		if err := s.authorizeBatch(ctx, id, b, p); err != nil {
			return err
		}
	}
	return nil
}

func (s *SplitService) requireInitiatorHuman(id Identity, b SplitBatch) *Error {
	if !id.IsHuman() || id.IsAgent() {
		return ErrHumanRequired("agent credentials cannot modify split drafts")
	}
	if b.ActorKind != "user" || b.ActorID != id.UserID {
		return ErrDenied("only the human initiator may modify this draft")
	}
	return nil
}

func (s *SplitService) batchView(ctx context.Context, b SplitBatch) SplitBatchView {
	view := b.View()
	if b.Status != SplitStatusCommitted {
		view.Violations = ValidateSplitTree(b.Source.Kind, b.Nodes, b.IncludeChildren, b.ExistingPrimaryID)
		if view.Violations == nil {
			view.Violations = []SplitViolation{}
		}
	}
	if view.TreeHash == "" {
		view.TreeHash = SplitTreeHash(b.Nodes, b.Steps, b.IncludeChildren, b.ExistingPrimaryID)
	}
	if b.Result == nil {
		view.Result = []SplitResultItem{}
	}
	_ = ctx
	return view
}

// Options returns split eligibility, trusted prefill, selectable steps and
// existing downstream objects for a source.
func (s *SplitService) Options(ctx context.Context, id Identity, kind, sourceID string) (*SplitOptionsView, *Error) {
	kind = strings.TrimSpace(kind)
	if !validSourceKind(kind) {
		return nil, ErrInvalidField("kind", "kind must be requirement, epic or story")
	}
	if !ValidUUID(sourceID) {
		return nil, ErrInvalidField("id", "id must be a UUID")
	}
	if s.Sources == nil {
		return nil, errSplitPortUnavailable("source")
	}
	src, err := s.Sources.Load(ctx, id, kind, sourceID)
	if err != nil {
		return nil, err
	}
	if err := s.authzObject(ctx, id, splitSourcePerm(kind), src.Scope, kind, sourceID, src.Rev); err != nil {
		return nil, err
	}
	policy := src.Policy
	if policy.StoryToEpic == nil && policy.EpicToRequirement == nil && policy.Agents == nil && !policy.Enabled {
		policy = DefaultSplitPolicy()
	}
	view := &SplitOptionsView{
		Allowed: len(src.Blockers) == 0, Blockers: append([]SplitBlocker{}, src.Blockers...),
		SourceRev: src.Rev, BaselineID: src.BaselineID, SnapshotHash: src.SnapshotHash,
		Prefill: src.Prefill, Existing: append([]SplitExisting{}, src.Existing...),
		PolicyRev: src.PolicyRev, ExistingPrimaryID: src.ExistingPrimaryID,
		Steps: []SplitStepView{}, Notes: []string{},
	}
	if view.Blockers == nil {
		view.Blockers = []SplitBlocker{}
	}
	if view.Existing == nil {
		view.Existing = []SplitExisting{}
	}
	issueSupported := s.Commit != nil && s.Commit.IssueSupported()
	agentsAvailable := s.Agents != nil && s.Agents.Available()
	for _, stepKind := range splitStepChain(kind) {
		stepView := SplitStepView{Kind: stepKind, ManualAllowed: true}
		if stepKind == SplitKindIssue && !issueSupported {
			stepView.ManualAllowed = false
		}
		if agentsAvailable && stepKind != SplitKindIssue || agentsAvailable && issueSupported && stepKind == SplitKindIssue {
			if d := s.Agents.DefaultAgent(ctx, id, src.Scope, stepKind, policy); d != nil && *d != "" {
				copyID := *d
				stepView.DefaultAgentID = &copyID
			}
		}
		view.Steps = append(view.Steps, stepView)
	}
	if src.ExistingPrimaryID != "" {
		view.Steps = append(view.Steps, SplitStepView{Kind: SplitKindSubIssue, ManualAllowed: issueSupported})
	}
	if !issueSupported {
		view.Notes = append(view.Notes, "issue creation is unavailable on this server; issue and sub_issue layers are disabled")
	}
	if !agentsAvailable {
		view.Notes = append(view.Notes, "no restricted agent runner is available; manual prefill only")
	}
	return view, nil
}

// CreateBatch opens a split batch for a requirement, epic or story.
func (s *SplitService) CreateBatch(ctx context.Context, id Identity, key string, req SplitCreateRequest) (*SplitBatchView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	req.Source.Kind = strings.TrimSpace(req.Source.Kind)
	req.Source.ID = strings.TrimSpace(req.Source.ID)
	if !validSourceKind(req.Source.Kind) {
		return nil, 0, ErrInvalidField("source.kind", "source kind must be requirement, epic or story")
	}
	if !ValidUUID(req.Source.ID) {
		return nil, 0, ErrInvalidField("source.id", "source id must be a UUID")
	}
	if s.Sources == nil {
		return nil, 0, errSplitPortUnavailable("source")
	}
	src, err := s.Sources.Load(ctx, id, req.Source.Kind, req.Source.ID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authzObject(ctx, id, splitSourcePerm(src.Kind), src.Scope, src.Kind, src.ID, src.Rev); err != nil {
		return nil, 0, err
	}
	if id.IsAgent() || !id.IsHuman() {
		s.audit(ctx, id, "split.batch.create", "split_batch", "", "denied", CodeHumanRequired, map[string]any{"source_kind": src.Kind, "source_id": src.ID})
		return nil, 0, ErrHumanRequired("agent credentials cannot open split drafts")
	}
	op := "split.batch.create:" + src.Kind + ":" + src.ID
	reqHash := splitHashPayload(struct {
		Op   string
		Req  SplitCreateRequest
		Rev  int64
		User string
	}{
		Op: op, Req: req, Rev: req.Source.Rev, User: id.ActorID(),
	})
	if view, status, ok, rerr := s.replayReceipt(ctx, id, op, key, reqHash); rerr != nil {
		return nil, 0, rerr
	} else if ok {
		return view, status, nil
	}
	if berr := splitBlockerError(src.Blockers); berr != nil {
		s.audit(ctx, id, "split.batch.create", "split_batch", "", "denied", berr.Code, map[string]any{"source_kind": src.Kind, "source_id": src.ID})
		return nil, 0, berr
	}
	if req.Source.Rev != src.Rev {
		return nil, 0, ErrRevConflict("source rev changed; refresh options and try again")
	}
	if strings.TrimSpace(req.SnapshotHash) == "" || req.SnapshotHash != src.SnapshotHash {
		return nil, 0, errSplitBaselineChanged("snapshot_hash")
	}
	steps := req.Steps
	if src.Kind == SplitSourceStory && src.ExistingPrimaryID != "" {
		if !req.IncludeChildren {
			return nil, 0, errSplitAlreadyLinked(src.ExistingPrimaryID)
		}
		validated, verr := validateSplitSteps(src.Kind, steps, src.ExistingPrimaryID)
		if verr != nil {
			return nil, 0, errSplitAlreadyLinked(src.ExistingPrimaryID)
		}
		steps = validated
	} else {
		validated, verr := validateSplitSteps(src.Kind, steps, "")
		if verr != nil {
			return nil, 0, verr
		}
		steps = validated
	}
	for _, step := range steps {
		if step.Kind == SplitKindIssue || step.Kind == SplitKindSubIssue {
			if s.Commit == nil || !s.Commit.IssueSupported() {
				s.audit(ctx, id, "split.batch.create", "split_batch", "", "denied", "PORT_UNAVAILABLE", map[string]any{"step": step.Kind})
				return nil, 0, errSplitPortUnavailable(step.Kind)
			}
		}
		if step.AgentID != nil {
			if s.Agents == nil || !s.Agents.Available() {
				return nil, 0, errSplitPortUnavailable("agent")
			}
		}
	}
	for _, step := range steps {
		if err := s.authzObject(ctx, id, splitCreatePerm(step.Kind), src.Scope, "split_batch", "", 0); err != nil {
			return nil, 0, err
		}
	}
	hasAgent := false
	for _, step := range steps {
		if step.AgentID != nil {
			hasAgent = true
		}
	}
	nodes := []SplitNode{}
	if len(steps) > 0 && steps[0].AgentID == nil && !(src.Kind == SplitSourceStory && src.ExistingPrimaryID != "") {
		kind := steps[0].Kind
		fields := src.Prefill
		if normalized, nerr := normalizeSplitNodeFields(kind, fields); nerr == nil {
			fields = normalized
		} else {
			title := strings.TrimSpace(src.Prefill.Title)
			if title == "" {
				title = strings.TrimSpace(src.Title)
			}
			if title == "" {
				title = "New " + kind
			}
			fields = SplitNodeFields{Title: title, Criteria: []string{}, Followers: []string{}, SolutionRefs: []string{}, Custom: map[string]any{}}
		}
		node := SplitNode{
			LocalID: defaultSplitLocalID(kind, 0), Kind: kind, Fields: fields,
			Origin: SplitOriginManual, Edited: false,
		}
		nodes = append(nodes, node)
	}
	status := SplitStatusReview
	if hasAgent {
		status = SplitStatusDraft
	}
	treeHash := SplitTreeHash(nodes, steps, req.IncludeChildren, src.ExistingPrimaryID)
	now := s.now()
	b := SplitBatch{
		ID: uuid.NewString(), TenantID: id.TenantID, Scope: src.Scope,
		Source:     SplitSourceRef{Kind: src.Kind, ID: src.ID, Rev: src.Rev},
		BaselineID: src.BaselineID, TemplateRev: src.TemplateRev, SnapshotHash: src.SnapshotHash,
		Snapshot: SplitSnapshot{
			SourceKind: src.Kind, SourceID: src.ID, SourceRev: src.Rev,
			BaselineID: src.BaselineID, BaselineNo: src.BaselineNo,
			TemplateRev: src.TemplateRev, PolicyRev: src.PolicyRev,
			Title: src.Title, Code: src.Code,
			Ancestors: cloneStringMap(src.Ancestors), SolutionRefs: append([]string{}, src.SolutionRefs...),
		},
		Steps: steps, IncludeChildren: req.IncludeChildren, ExistingPrimaryID: src.ExistingPrimaryID,
		Status: status, Rev: 1, TreeHash: treeHash,
		ActorKind: actorKindFor(id), ActorID: id.ActorID(),
		Nodes: nodes, Attempts: []SplitAttempt{}, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.Store.CreateBatch(ctx, b); err != nil {
		return nil, 0, err
	}
	view := s.batchView(ctx, b)
	code := http.StatusCreated
	if hasAgent {
		code = http.StatusAccepted
	}
	if rerr := s.storeReceipt(ctx, id, op, key, reqHash, b.ID, code, &view); rerr != nil {
		return nil, 0, rerr
	}
	s.audit(ctx, id, "split.batch.create", "split_batch", b.ID, "success", "", map[string]any{
		"source_kind": src.Kind, "source_id": src.ID, "status": b.Status, "steps": len(steps),
	})
	return &view, code, nil
}

func actorKindFor(id Identity) string {
	if id.IsAgent() {
		return "agent"
	}
	return "user"
}

// GetBatch returns the current persisted batch view.
func (s *SplitService) GetBatch(ctx context.Context, id Identity, batchID string) (*SplitBatchView, *Error) {
	b, err := s.loadBatch(ctx, id, batchID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeBatch(ctx, id, b, splitSourcePerm(b.Source.Kind)); err != nil {
		return nil, err
	}
	view := s.batchView(ctx, b)
	return &view, nil
}

// PutTree replaces the editable candidate tree of a review or failed batch.
func (s *SplitService) PutTree(ctx context.Context, id Identity, batchID, key string, ifMatch int64, req SplitTreeRequest) (*SplitBatchView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	b, err := s.loadBatch(ctx, id, batchID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeBatch(ctx, id, b, splitSourcePerm(b.Source.Kind)); err != nil {
		return nil, 0, err
	}
	if err := s.requireInitiatorHuman(id, b); err != nil {
		return nil, 0, err
	}
	op := "split.batch.tree:" + b.ID
	reqHash := splitHashPayload(struct {
		Op      string
		Req     SplitTreeRequest
		IfMatch int64
	}{op, req, ifMatch})
	if view, status, ok, rerr := s.replayReceipt(ctx, id, op, key, reqHash); rerr != nil {
		return nil, 0, rerr
	} else if ok {
		return view, status, nil
	}
	if b.Status != SplitStatusReview && b.Status != SplitStatusFailed {
		return nil, 0, errSplitInvalidTree("batch cannot be edited in status " + b.Status)
	}
	if ifMatch != b.Rev {
		return nil, 0, ErrRevConflict("batch rev changed; reload the batch")
	}
	steps, verr := validateSplitSteps(b.Source.Kind, req.Steps, b.ExistingPrimaryID)
	if verr != nil {
		return nil, 0, verr
	}
	for _, step := range steps {
		if step.Kind == SplitKindIssue || step.Kind == SplitKindSubIssue {
			if s.Commit == nil || !s.Commit.IssueSupported() {
				return nil, 0, errSplitPortUnavailable(step.Kind)
			}
		}
		if step.AgentID != nil {
			if s.Agents == nil || !s.Agents.Available() {
				return nil, 0, errSplitPortUnavailable("agent")
			}
		}
	}
	prevByID := map[string]SplitNode{}
	for _, n := range b.Nodes {
		prevByID[n.LocalID] = n
	}
	nodes := make([]SplitNode, 0, len(req.Nodes))
	for i, raw := range req.Nodes {
		node, nerr := normalizeSplitNode(b.Source.Kind, raw, i)
		if nerr != nil {
			return nil, 0, nerr
		}
		if prev, ok := prevByID[node.LocalID]; ok {
			same := splitHashPayload(struct {
				K string
				P *string
				F SplitNodeFields
			}{node.Kind, node.ParentLocalID, node.Fields}) == splitHashPayload(struct {
				K string
				P *string
				F SplitNodeFields
			}{prev.Kind, prev.ParentLocalID, prev.Fields})
			if same {
				node.Origin = prev.Origin
				node.AttemptID = prev.AttemptID
				node.Edited = prev.Edited
				node.Reason = prev.Reason
			} else {
				node.Edited = true
				if node.Reason == "" {
					node.Reason = prev.Reason
				}
				if node.AttemptID == "" {
					node.AttemptID = prev.AttemptID
				}
			}
		} else {
			node.Origin = SplitOriginManual
			node.Edited = true
		}
		node.Edited = node.Edited || node.Origin == SplitOriginManual
		nodes = append(nodes, node)
	}
	for _, step := range steps {
		if step.AgentID != nil {
			if err := s.authzObject(ctx, id, splitCreatePerm(step.Kind), b.Scope, "split_batch", b.ID, b.Rev); err != nil {
				return nil, 0, err
			}
		}
	}
	for _, n := range nodes {
		if err := s.authzObject(ctx, id, splitCreatePerm(n.Kind), b.Scope, "split_batch", b.ID, b.Rev); err != nil {
			return nil, 0, err
		}
	}
	if len(nodes) > splitMaxNodes {
		return nil, 0, ErrInvalidField("nodes", "tree must have at most 100 nodes")
	}
	if raw, merr := json.Marshal(nodes); merr == nil && len(raw) > splitMaxTreeBytes {
		return nil, 0, ErrInvalidField("nodes", "tree must be at most 1 MiB")
	}
	expected := b.Rev
	b.Nodes = nodes
	b.Steps = steps
	b.IncludeChildren = req.IncludeChildren
	b.Status = SplitStatusReview
	b.TreeHash = SplitTreeHash(nodes, steps, req.IncludeChildren, b.ExistingPrimaryID)
	b.Rev = expected + 1
	b.UpdatedAt = s.now()
	if err := s.Store.SaveBatch(ctx, b, expected); err != nil {
		return nil, 0, err
	}
	view := s.batchView(ctx, b)
	status := http.StatusOK
	if rerr := s.storeReceipt(ctx, id, op, key, reqHash, b.ID, status, &view); rerr != nil {
		return nil, 0, rerr
	}
	s.audit(ctx, id, "split.batch.tree", "split_batch", b.ID, "success", "", map[string]any{"nodes": len(nodes), "tree_hash": b.TreeHash})
	return &view, status, nil
}

func splitNextLocalID(kind string, existing map[string]bool) string {
	prefix := map[string]string{SplitKindEpic: "e", SplitKindStory: "s", SplitKindIssue: "i", SplitKindSubIssue: "si"}[kind]
	if prefix == "" {
		prefix = "n"
	}
	for n := 1; n < 10000; n++ {
		id := prefix + itoa(n)
		if !existing[id] {
			return id
		}
	}
	return prefix + "-" + uuid.NewString()[:8]
}

// Generate runs one agent generation layer synchronously through the
// restricted runner port. When no runner is configured the operation fails
// with PORT_UNAVAILABLE.
func (s *SplitService) Generate(ctx context.Context, id Identity, batchID, key string, req SplitGenerateRequest) (*SplitBatchView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	req.Step = strings.TrimSpace(req.Step)
	b, err := s.loadBatch(ctx, id, batchID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeBatch(ctx, id, b, splitSourcePerm(b.Source.Kind)); err != nil {
		return nil, 0, err
	}
	if err := s.requireInitiatorHuman(id, b); err != nil {
		return nil, 0, err
	}
	op := "split.batch.generate:" + b.ID
	reqHash := splitHashPayload(struct {
		Op  string
		Req SplitGenerateRequest
	}{op, req})
	if view, status, ok, rerr := s.replayReceipt(ctx, id, op, key, reqHash); rerr != nil {
		return nil, 0, rerr
	} else if ok {
		return view, status, nil
	}
	if b.Status == SplitStatusCommitted {
		return nil, 0, ErrRevConflict("batch is already committed")
	}
	if b.Status == SplitStatusGenerating {
		return nil, 0, ErrRevConflict("batch generation is already running")
	}
	stepIdx := -1
	for i, st := range b.Steps {
		if st.Kind == req.Step {
			stepIdx = i
			break
		}
	}
	if stepIdx < 0 {
		return nil, 0, ErrInvalidField("step", "step is not part of this batch")
	}
	step := b.Steps[stepIdx]
	if step.AgentID == nil || strings.TrimSpace(*step.AgentID) == "" {
		return nil, 0, ErrInvalidField("step", "step is manual; edit the tree instead")
	}
	if s.Agents == nil || !s.Agents.Available() {
		return nil, 0, errSplitPortUnavailable("agent")
	}
	chain := splitStepChain(b.Source.Kind)
	targetKind := ""
	if stepIdx < len(chain) {
		targetKind = chain[stepIdx]
	}
	if targetKind == "" {
		if step.Kind == SplitKindSubIssue {
			return nil, 0, errSplitPortUnavailable("sub_issue")
		}
		return nil, 0, ErrInvalidField("step", "step cannot be generated")
	}
	// Determine parents and which of them still lack a generated child.
	childParents := map[string]bool{}
	for _, n := range b.Nodes {
		if n.Kind != targetKind {
			continue
		}
		if n.ParentLocalID == nil {
			childParents["$source"] = true
		} else {
			childParents[*n.ParentLocalID] = true
		}
	}
	allowed := map[string]bool{}
	requestedParents := []SplitNode{}
	if stepIdx == 0 {
		if !childParents["$source"] {
			allowed["$source"] = true
		}
	} else {
		parentKind := chain[stepIdx-1]
		for _, n := range b.Nodes {
			if n.Kind != parentKind {
				continue
			}
			if !childParents[n.LocalID] {
				allowed[n.LocalID] = true
				requestedParents = append(requestedParents, n)
			}
		}
	}
	if len(allowed) == 0 {
		expected := b.Rev
		b.Status = SplitStatusReview
		b.Rev = expected + 1
		b.UpdatedAt = s.now()
		if err := s.Store.SaveBatch(ctx, b, expected); err != nil {
			return nil, 0, err
		}
		view := s.batchView(ctx, b)
		status := http.StatusAccepted
		if rerr := s.storeReceipt(ctx, id, op, key, reqHash, b.ID, status, &view); rerr != nil {
			return nil, 0, rerr
		}
		return &view, status, nil
	}
	maxAttempt := 0
	for _, a := range b.Attempts {
		if a.Step == req.Step && a.Attempt > maxAttempt {
			maxAttempt = a.Attempt
		}
	}
	if req.RetryOf != nil {
		if *req.RetryOf < 1 || *req.RetryOf > maxAttempt {
			return nil, 0, ErrInvalidField("retry_of", "retry_of must reference an existing attempt")
		}
	}
	attemptNo := maxAttempt + 1
	remaining := splitMaxNodes - len(b.Nodes)
	now := s.now()
	attempt := SplitAttempt{
		BatchID: b.ID, TenantID: b.TenantID, Step: req.Step, Attempt: attemptNo,
		AgentID: *step.AgentID, InputHash: splitHashPayload(struct {
			BatchID string
			Step    string
			Parents []string
		}{b.ID, req.Step, mapKeys(allowed)}),
		Status: SplitAttemptRunning, CreatedAt: now, UpdatedAt: now,
	}
	deadline := now.Add(120 * time.Second)
	attempt.Deadline = &deadline
	if err := s.Store.AddAttempt(ctx, attempt); err != nil {
		return nil, 0, err
	}
	b.Attempts = append(b.Attempts, attempt)
	expected := b.Rev
	b.Status = SplitStatusGenerating
	b.Rev = expected + 1
	b.UpdatedAt = now
	if err := s.Store.SaveBatch(ctx, b, expected); err != nil {
		return nil, 0, err
	}

	genCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	out, gerr := s.Agents.Generate(genCtx, SplitAgentRequest{
		Identity: id, Batch: b, Scope: b.Scope, Step: req.Step, Attempt: attemptNo,
		AgentID: *step.AgentID, Parents: requestedParents, Existing: append([]SplitNode{}, b.Nodes...), Remaining: remaining,
	})
	failCode := ""
	if gerr != nil {
		switch {
		case gerr.Code == "AGENT_TIMEOUT", errors.Is(genCtx.Err(), context.DeadlineExceeded):
			failCode = "AGENT_TIMEOUT"
		case strings.HasPrefix(gerr.Code, "AGENT_"):
			failCode = gerr.Code
		default:
			failCode = "AGENT_FAILED"
		}
	} else if verr := ValidateSplitAgentOutput(req.Step, out, allowed, remaining); verr != nil {
		failCode = "AGENT_INVALID_OUTPUT"
	}
	var merged []SplitNode
	if failCode == "" {
		existingIDs := map[string]bool{}
		for _, n := range b.Nodes {
			existingIDs[n.LocalID] = true
		}
		for _, item := range out.Items {
			fields := item.Fields
			fields.Owner = nil
			fields.Followers = nil
			fields.SolutionRefs = nil
			fields.Comment = ""
			normalized, nerr := normalizeSplitNodeFields(targetKind, fields)
			if nerr != nil {
				failCode = "AGENT_INVALID_OUTPUT"
				break
			}
			localID := splitNextLocalID(targetKind, existingIDs)
			existingIDs[localID] = true
			var parent *string
			if item.Parent != "$source" && item.Parent != "" {
				p := item.Parent
				parent = &p
			}
			normalized.Criteria = append([]string{}, normalized.Criteria...)
			merged = append(merged, SplitNode{
				LocalID: localID, ParentLocalID: parent, Kind: targetKind, Fields: normalized,
				Reason: item.Reason, Origin: SplitOriginAgent,
				AttemptID: b.ID + ":" + req.Step + ":" + itoa(attemptNo), Edited: false,
			})
		}
	}
	attempt.UpdatedAt = s.now()
	expected = b.Rev
	if failCode != "" {
		attempt.Status = SplitAttemptFailed
		attempt.ErrorCode = failCode
		b.Status = SplitStatusFailed
	} else {
		attempt.Status = SplitAttemptSucceeded
		attempt.OutputHash = splitHashPayload(merged)
		b.Status = SplitStatusReview
		b.Nodes = append(b.Nodes, merged...)
	}
	attempt.Deadline = nil
	if err := s.Store.UpdateAttempt(ctx, attempt); err != nil {
		return nil, 0, err
	}
	for i := range b.Attempts {
		if b.Attempts[i].Step == attempt.Step && b.Attempts[i].Attempt == attempt.Attempt {
			b.Attempts[i] = attempt
		}
	}
	b.TreeHash = SplitTreeHash(b.Nodes, b.Steps, b.IncludeChildren, b.ExistingPrimaryID)
	b.Rev = expected + 1
	b.UpdatedAt = s.now()
	if err := s.Store.SaveBatch(ctx, b, expected); err != nil {
		return nil, 0, err
	}
	view := s.batchView(ctx, b)
	status := http.StatusAccepted
	if rerr := s.storeReceipt(ctx, id, op, key, reqHash, b.ID, status, &view); rerr != nil {
		return nil, 0, rerr
	}
	result := "success"
	reason := ""
	if failCode != "" {
		result = "failed"
		reason = failCode
	}
	s.audit(ctx, id, "split.batch.generate", "split_batch", b.ID, result, reason, map[string]any{
		"step": req.Step, "attempt": attemptNo, "agent_id": attempt.AgentID,
	})
	return &view, status, nil
}

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Cancel stops active generation attempts and returns the batch to review.
func (s *SplitService) Cancel(ctx context.Context, id Identity, batchID, key string, _ SplitCancelRequest) (*SplitBatchView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	b, err := s.loadBatch(ctx, id, batchID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeBatch(ctx, id, b, splitSourcePerm(b.Source.Kind)); err != nil {
		return nil, 0, err
	}
	if err := s.requireInitiatorHuman(id, b); err != nil {
		return nil, 0, err
	}
	op := "split.batch.cancel:" + b.ID
	reqHash := splitHashPayload(struct {
		Op string
	}{op})
	if view, status, ok, rerr := s.replayReceipt(ctx, id, op, key, reqHash); rerr != nil {
		return nil, 0, rerr
	} else if ok {
		return view, status, nil
	}
	if b.Status == SplitStatusCommitted {
		return nil, 0, ErrRevConflict("batch is already committed")
	}
	changed := false
	for i := range b.Attempts {
		a := &b.Attempts[i]
		if a.Status == SplitAttemptQueued || a.Status == SplitAttemptRunning {
			a.Status = SplitAttemptCancelled
			a.UpdatedAt = s.now()
			if err := s.Store.UpdateAttempt(ctx, *a); err != nil {
				return nil, 0, err
			}
			changed = true
		}
	}
	if b.Status == SplitStatusGenerating {
		b.Status = SplitStatusReview
		changed = true
	}
	if changed {
		expected := b.Rev
		b.TreeHash = SplitTreeHash(b.Nodes, b.Steps, b.IncludeChildren, b.ExistingPrimaryID)
		b.Rev = expected + 1
		b.UpdatedAt = s.now()
		if err := s.Store.SaveBatch(ctx, b, expected); err != nil {
			return nil, 0, err
		}
	}
	view := s.batchView(ctx, b)
	status := http.StatusOK
	if rerr := s.storeReceipt(ctx, id, op, key, reqHash, b.ID, status, &view); rerr != nil {
		return nil, 0, rerr
	}
	s.audit(ctx, id, "split.batch.cancel", "split_batch", b.ID, "success", "", nil)
	return &view, status, nil
}

// Confirm atomically creates the confirmed candidate tree after rechecking
// permissions, snapshot, baseline, tree hash and duplicate origins.
func (s *SplitService) Confirm(ctx context.Context, id Identity, batchID, key string, ifMatch int64, req SplitConfirmRequest) (*SplitBatchView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	b, err := s.loadBatch(ctx, id, batchID)
	if err != nil {
		return nil, 0, err
	}
	if err := s.authorizeBatchCreate(ctx, id, b); err != nil {
		return nil, 0, err
	}
	if id.IsAgent() || !id.IsHuman() || b.ActorKind != "user" || b.ActorID != id.UserID {
		s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", CodeHumanRequired, nil)
		return nil, 0, ErrHumanRequired("confirm requires the initiating human session")
	}
	op := "split.batch.confirm:" + b.ID
	reqHash := splitHashPayload(struct {
		Op      string
		Req     SplitConfirmRequest
		IfMatch int64
	}{op, req, ifMatch})
	if view, status, ok, rerr := s.replayReceipt(ctx, id, op, key, reqHash); rerr != nil {
		return nil, 0, rerr
	} else if ok {
		return view, status, nil
	}
	if b.Status == SplitStatusCommitted {
		if req.TreeHash != b.TreeHash || req.SnapshotHash != b.SnapshotHash {
			return nil, 0, ErrRevConflict("batch is already committed with a different tree")
		}
		view := s.batchView(ctx, b)
		status := http.StatusOK
		_ = s.storeReceipt(ctx, id, op, key, reqHash, b.ID, status, &view)
		return &view, status, nil
	}
	if b.Status != SplitStatusReview {
		return nil, 0, errSplitInvalidTree("batch cannot be confirmed in status " + b.Status)
	}
	if ifMatch != b.Rev {
		return nil, 0, ErrRevConflict("batch rev changed; reload the batch")
	}
	if req.TreeHash == "" || req.TreeHash != b.TreeHash {
		return nil, 0, ErrRevConflict("tree_hash does not match the current tree; refresh and review again")
	}
	if req.SnapshotHash == "" || req.SnapshotHash != b.SnapshotHash {
		return nil, 0, errSplitBaselineChanged("snapshot_hash")
	}
	violations := ValidateSplitTree(b.Source.Kind, b.Nodes, b.IncludeChildren, b.ExistingPrimaryID)
	if len(violations) > 0 {
		return nil, 0, errSplitInvalidTree("candidate tree has validation violations")
	}
	if len(b.Nodes) == 0 {
		return nil, 0, errSplitInvalidTree("candidate tree is empty")
	}
	// Revalidate the live source before committing: no silent baseline switch.
	if s.Sources == nil {
		return nil, 0, errSplitPortUnavailable("source")
	}
	live, lerr := s.Sources.Load(ctx, id, b.Source.Kind, b.Source.ID)
	if lerr != nil {
		return nil, 0, lerr
	}
	if berr := splitBlockerError(live.Blockers); berr != nil {
		s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", berr.Code, nil)
		return nil, 0, berr
	}
	if live.BaselineID != b.BaselineID || live.SnapshotHash != b.SnapshotHash {
		s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", "BASELINE_CHANGED", nil)
		return nil, 0, errSplitBaselineChanged("snapshot_hash")
	}
	if live.Rev != b.Source.Rev {
		return nil, 0, ErrRevConflict("source rev changed; refresh and review again")
	}
	for _, n := range b.Nodes {
		if n.Kind == SplitKindIssue || n.Kind == SplitKindSubIssue {
			if s.Commit == nil || !s.Commit.IssueSupported() {
				s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", "PORT_UNAVAILABLE", nil)
				return nil, 0, errSplitPortUnavailable(n.Kind)
			}
		}
	}
	if s.Commit == nil {
		return nil, 0, errSplitPortUnavailable("commit")
	}
	// Duplicate fingerprint detection against existing objects and origins.
	requirementID := ""
	if b.Source.Kind == SplitSourceRequirement {
		requirementID = b.Source.ID
	} else if v := live.Ancestors["requirement"]; v != "" {
		requirementID = v
	}
	for _, n := range b.Nodes {
		fp := SplitFingerprint(n.Kind, n.Fields)
		parentKind := ""
		parentID := ""
		if n.ParentLocalID == nil {
			parentKind = b.Source.Kind
			parentID = b.Source.ID
		} else {
			// Child parents inside the same batch are created together; only
			// source-level and existing-parent origins are checked here.
			continue
		}
		origin, ok, oerr := s.Store.FindOrigin(ctx, id.TenantID, parentKind, parentID, b.BaselineID, n.Kind, fp)
		if oerr != nil {
			return nil, 0, oerr
		}
		if ok {
			s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", "ALREADY_LINKED", map[string]any{"existing_id": origin.TargetID})
			return nil, 0, errSplitAlreadyLinked(origin.TargetID)
		}
		for _, ex := range live.Existing {
			if ex.Kind == n.Kind && strings.EqualFold(strings.TrimSpace(ex.Title), strings.TrimSpace(n.Fields.Title)) {
				s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "denied", "ALREADY_LINKED", map[string]any{"existing_id": ex.ID})
				return nil, 0, errSplitAlreadyLinked(ex.ID)
			}
		}
	}
	_ = requirementID
	now := s.now()
	commitReq := SplitCommitRequest{Identity: id, Batch: splitCloneBatch(b), Nodes: append([]SplitNode{}, b.Nodes...), Scope: b.Scope}
	var items []SplitResultItem
	run := func(txCtx context.Context) *Error {
		var cerr *Error
		items, cerr = s.Commit.Commit(txCtx, commitReq)
		if cerr != nil {
			return cerr
		}
		expected := b.Rev
		b.Status = SplitStatusCommitted
		b.Result = items
		b.ConfirmedBy = id.UserID
		b.ConfirmedAt = &now
		b.Rev = expected + 1
		b.UpdatedAt = now
		for _, item := range items {
			for _, n := range b.Nodes {
				if n.LocalID != item.LocalID {
					continue
				}
				parentKind := b.Source.Kind
				parentID := b.Source.ID
				if n.ParentLocalID != nil {
					for _, other := range items {
						if other.LocalID == *n.ParentLocalID {
							parentKind = other.Kind
							parentID = other.ID
						}
					}
				}
				o := SplitOrigin{
					ID: uuid.NewString(), TenantID: b.TenantID, Scope: b.Scope,
					ParentKind: parentKind, ParentID: parentID, BaselineID: b.BaselineID,
					Kind: n.Kind, Fingerprint: SplitFingerprint(n.Kind, n.Fields),
					TargetID: item.ID, BatchID: b.ID, LocalID: n.LocalID, CreatedAt: now,
				}
				if oerr := s.Store.AddOrigin(txCtx, o); oerr != nil {
					return oerr
				}
			}
		}
		if b.Source.Kind == SplitSourceRequirement {
			states := make([]string, 0, len(items))
			for _, item := range items {
				if item.Kind == SplitKindEpic {
					states = append(states, "draft")
				}
			}
			if value, ok := rollupSplitStates(states, "pending"); ok {
				if perr := s.Store.PutProgress(txCtx, SplitProgressRecord{
					TenantID: b.TenantID, Kind: SplitSourceRequirement, ID: b.Source.ID,
					BaselineID: b.BaselineID, Value: value, SourceEvent: b.ID,
					PolicyRev: live.PolicyRev, UpdatedAt: now,
				}); perr != nil {
					return perr
				}
			}
		}
		if serr := s.Store.SaveBatch(txCtx, b, expected); serr != nil {
			return serr
		}
		view := s.batchView(txCtx, b)
		if rerr := s.storeReceipt(txCtx, id, op, key, reqHash, b.ID, http.StatusOK, &view); rerr != nil {
			return rerr
		}
		return nil
	}
	var ferr *Error
	if s.Tx != nil && contextTxFrom(ctx) == nil {
		tx, terr := s.Tx.Begin(ctx)
		if terr != nil {
			return nil, 0, ErrInternal()
		}
		defer func() { _ = tx.Rollback(ctx) }()
		ferr = run(withContextTx(ctx, tx))
		if ferr != nil {
			return nil, 0, ferr
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return nil, 0, ErrInternal()
		}
	} else {
		ferr = run(ctx)
		if ferr != nil {
			return nil, 0, ferr
		}
	}
	view := s.batchView(ctx, b)
	s.audit(ctx, id, "split.batch.confirm", "split_batch", b.ID, "success", "", map[string]any{
		"source_kind": b.Source.Kind, "source_id": b.Source.ID, "items": len(items), "tree_hash": b.TreeHash,
	})
	return &view, http.StatusOK, nil
}

// Trace returns the bidirectional trace graph and read-only roll-up progress.
func (s *SplitService) Trace(ctx context.Context, id Identity, kind, resourceID, cursor string, limit int) (*SplitTraceView, *Error) {
	kind = strings.TrimSpace(kind)
	resourceID = strings.TrimSpace(resourceID)
	if !validSourceKind(kind) && kind != "issue" && kind != "run" {
		return nil, ErrInvalidField("kind", "kind must be requirement, epic, story, issue or run")
	}
	if !ValidUUID(resourceID) {
		return nil, ErrInvalidField("id", "id must be a UUID")
	}
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	if s.TracePort == nil {
		return nil, errSplitPortUnavailable("trace")
	}
	view, err := s.TracePort.Trace(ctx, id, kind, resourceID, cursor, limit)
	if err != nil {
		return nil, err
	}
	if view.Nodes == nil {
		view.Nodes = []SplitTraceNode{}
	}
	if view.Edges == nil {
		view.Edges = []SplitTraceEdge{}
	}
	if view.Progress == nil && (kind == SplitSourceRequirement || kind == SplitSourceEpic || kind == SplitSourceStory) {
		records, perr := s.Store.ListProgress(ctx, id.TenantID, kind, resourceID)
		if perr == nil && len(records) > 0 {
			latest := records[len(records)-1]
			view.Progress = &SplitTraceProgress{Value: latest.Value, UpdatedAt: latest.UpdatedAt.UTC().Format(time.RFC3339), SyncStatus: "synced"}
		}
	}
	return &view, nil
}

func (s *SplitService) templateScope(ctx context.Context, templateID string) (Scope, *Error) {
	if s.Templates != nil {
		scope, ok, err := s.Templates.TemplateScope(ctx, templateID)
		if err != nil {
			return Scope{}, err
		}
		if ok {
			return scope, nil
		}
		return Scope{}, ErrNotFound()
	}
	return Scope{}, ErrNotFound()
}

// GetPolicy reads the split policy of one template.
func (s *SplitService) GetPolicy(ctx context.Context, id Identity, templateID string) (*SplitPolicyView, *Error) {
	if !ValidUUID(templateID) {
		return nil, ErrInvalidField("template_id", "template id must be a UUID")
	}
	scope, err := s.templateScope(ctx, templateID)
	if err != nil {
		return nil, err
	}
	if aerr := s.authzObject(ctx, id, PermTemplateRead, scope, "template", templateID, 0); aerr != nil {
		return nil, aerr
	}
	rev, cfg, perr := s.Store.GetPolicy(ctx, templateID)
	if perr != nil {
		return nil, perr
	}
	return &SplitPolicyView{Rev: rev, Config: cfg}, nil
}

// PutPolicy replaces the split policy of one template with optimistic locking.
func (s *SplitService) PutPolicy(ctx context.Context, id Identity, templateID, key string, ifMatch int64, cfg SplitPolicyConfig) (*SplitPolicyView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	if !ValidUUID(templateID) {
		return nil, 0, ErrInvalidField("template_id", "template id must be a UUID")
	}
	scope, err := s.templateScope(ctx, templateID)
	if err != nil {
		return nil, 0, err
	}
	if aerr := s.authzObject(ctx, id, PermTemplateUpdate, scope, "template", templateID, 0); aerr != nil {
		return nil, 0, aerr
	}
	if !id.IsHuman() {
		return nil, 0, ErrHumanRequired("agent credentials cannot update split policies")
	}
	normalized, nerr := normalizeSplitPolicy(cfg)
	if nerr != nil {
		return nil, 0, nerr
	}
	curRev, _, perr := s.Store.GetPolicy(ctx, templateID)
	if perr != nil {
		return nil, 0, perr
	}
	op := "split.policy.put:" + templateID
	reqHash := splitHashPayload(struct {
		Op      string
		Config  SplitPolicyConfig
		IfMatch int64
	}{op, normalized, ifMatch})
	rc, ok, rerr := s.Store.GetReceipt(ctx, id.TenantID, id.ActorID(), op, key)
	if rerr != nil {
		return nil, 0, rerr
	}
	if ok {
		if rc.RequestHash != reqHash {
			return nil, 0, errSplitKeyReused()
		}
		var view SplitPolicyView
		if uerr := json.Unmarshal(rc.Response, &view); uerr != nil {
			return nil, 0, ErrInternal()
		}
		return &view, rc.StatusCode, nil
	}
	if ifMatch != curRev {
		return nil, 0, ErrRevConflict("split policy rev changed; reload the policy")
	}
	rev, saved, uerr := s.Store.PutPolicy(ctx, templateID, curRev, normalized, id.ActorID(), s.now())
	if uerr != nil {
		return nil, 0, uerr
	}
	view := SplitPolicyView{Rev: rev, Config: saved}
	raw, _ := json.Marshal(view)
	if rerr := s.Store.PutReceipt(ctx, SplitReceipt{
		TenantID: id.TenantID, ActorID: id.ActorID(), Operation: op, Key: key,
		RequestHash: reqHash, StatusCode: http.StatusOK, Response: raw, CreatedAt: s.now(),
	}); rerr != nil {
		return nil, 0, rerr
	}
	s.audit(ctx, id, "split.policy.put", "template", templateID, "success", "", map[string]any{"rev": rev, "enabled": saved.Enabled})
	return &view, http.StatusOK, nil
}

// RetryEvent requeues an authorized failed status-sync event.
func (s *SplitService) RetryEvent(ctx context.Context, id Identity, eventID, key string) (*SplitRetryEventView, int, *Error) {
	if err := validateSplitKey(key); err != nil {
		return nil, 0, err
	}
	key = strings.TrimSpace(key)
	if !ValidUUID(eventID) {
		return nil, 0, ErrInvalidField("event_id", "event id must be a UUID")
	}
	scope := Scope{Kind: ScopeKindTenant, TenantID: id.TenantID}
	if aerr := s.authzObject(ctx, id, PermSyncRetry, scope, "split_sync_event", eventID, 0); aerr != nil {
		return nil, 0, aerr
	}
	ev, ok, err := s.Store.GetSyncEvent(ctx, id.TenantID, eventID)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, ErrNotFound()
	}
	if ev.Status == "queued" || ev.Status == "synced" {
		return &SplitRetryEventView{EventID: ev.ID, Status: ev.Status}, http.StatusAccepted, nil
	}
	if ev.Status != "failed" {
		return nil, 0, ErrRevConflict("event is not retryable in status " + ev.Status)
	}
	ev.Status = "queued"
	ev.ErrorCode = ""
	if uerr := s.Store.UpdateSyncEvent(ctx, ev); uerr != nil {
		return nil, 0, uerr
	}
	s.audit(ctx, id, "split.event.retry", "split_sync_event", ev.ID, "success", "", nil)
	return &SplitRetryEventView{EventID: ev.ID, Status: "queued"}, http.StatusAccepted, nil
}
