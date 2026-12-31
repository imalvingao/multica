package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// SplitCandidateContextType marks an issue-less task that runs one restricted
// split.v1 candidate-generation layer (ARC-MUL-372 §3.4). The task links the
// collab.split_attempt row through batch/step/attempt and never creates a
// placeholder issue.
const SplitCandidateContextType = "split_candidate"

// SplitCandidateMaxInputBytes is the contract cap for the restricted input
// payload carried into a candidate task (100 nodes / 4 layers / 1 MiB).
const SplitCandidateMaxInputBytes = 1 << 20

// ErrSplitAttemptLink reports that the target split attempt cannot be linked
// to the task (missing row, scope mismatch, already linked or terminal).
var ErrSplitAttemptLink = errors.New("split attempt is not linkable")

// SplitCandidateRestrictions declares the execution constraints a runtime must
// uphold to claim a split candidate task. The server writes these values,
// revalidates them at claim time and refuses to run when any guarantee is
// missing: isolated read-only input, no workspace write token, tools and
// network writes disabled, and no user-proxy answering.
type SplitCandidateRestrictions struct {
	IsolatedReadOnlyInput bool `json:"isolated_read_only_input"`
	WorkspaceWriteToken   bool `json:"workspace_write_token"`
	DisableToolsWrite     bool `json:"disable_tools_write"`
	DisableNetworkWrite   bool `json:"disable_network_write"`
	DisableUserProxy      bool `json:"disable_user_proxy"`
}

// SplitCandidateRequiredRestrictions returns the only restriction set a split
// candidate task may carry.
func SplitCandidateRequiredRestrictions() SplitCandidateRestrictions {
	return SplitCandidateRestrictions{
		IsolatedReadOnlyInput: true,
		WorkspaceWriteToken:   false,
		DisableToolsWrite:     true,
		DisableNetworkWrite:   true,
		DisableUserProxy:      true,
	}
}

// Valid reports whether the restrictions encode every required guarantee.
func (r SplitCandidateRestrictions) Valid() bool {
	return r == SplitCandidateRequiredRestrictions()
}

// SplitCandidateContext is the agent_task_queue.context JSON of one candidate
// generation attempt. BatchID/Step/Attempt/AttemptID identify the
// collab.split_attempt row; TenantID/WorkspaceID bind the run to its workspace
// without an issue row.
type SplitCandidateContext struct {
	Type         string                     `json:"type"`
	TenantID     string                     `json:"tenant_id"`
	WorkspaceID  string                     `json:"workspace_id"`
	ScopeKind    string                     `json:"scope_kind"`
	ProjectID    string                     `json:"project_id,omitempty"`
	ScopeKey     string                     `json:"scope_key"`
	BatchID      string                     `json:"batch_id"`
	Step         string                     `json:"step"`
	Attempt      int                        `json:"attempt"`
	AttemptID    string                     `json:"attempt_id"`
	Input        json.RawMessage            `json:"input,omitempty"`
	Restrictions SplitCandidateRestrictions `json:"restrictions"`
}

// Validate checks identifiers, scope shape, attempt numbering, input shape and
// the required restriction guarantees.
func (c SplitCandidateContext) Validate() error {
	if c.Type != SplitCandidateContextType {
		return errors.New("split candidate context type is invalid")
	}
	for _, pair := range [][2]string{
		{"tenant_id", c.TenantID},
		{"workspace_id", c.WorkspaceID},
		{"scope_key", c.ScopeKey},
		{"batch_id", c.BatchID},
		{"attempt_id", c.AttemptID},
	} {
		if !validServiceUUID(pair[1]) {
			return fmt.Errorf("split candidate context %s is invalid", pair[0])
		}
	}
	switch c.Step {
	case "epic", "story", "issue", "sub_issue":
	default:
		return errors.New("split candidate context step is invalid")
	}
	if c.Attempt < 1 {
		return errors.New("split candidate context attempt must be at least 1")
	}
	switch c.ScopeKind {
	case "tenant":
		if c.ProjectID != "" || c.ScopeKey != c.TenantID {
			return errors.New("split candidate tenant scope is invalid")
		}
	case "workspace":
		if c.ProjectID != "" || c.ScopeKey != c.WorkspaceID {
			return errors.New("split candidate workspace scope is invalid")
		}
	case "project":
		if !validServiceUUID(c.ProjectID) || c.ScopeKey != c.ProjectID {
			return errors.New("split candidate project scope is invalid")
		}
	default:
		return errors.New("split candidate context scope_kind is invalid")
	}
	if len(c.Input) > SplitCandidateMaxInputBytes {
		return errors.New("split candidate input exceeds 1 MiB")
	}
	if len(strings.TrimSpace(string(c.Input))) > 0 && !json.Valid(c.Input) {
		return errors.New("split candidate input is not valid JSON")
	}
	if !c.Restrictions.Valid() {
		return errors.New("split candidate restrictions are incomplete")
	}
	return nil
}

func validServiceUUID(s string) bool {
	_, err := util.ParseUUID(s)
	return err == nil
}

// ParseSplitCandidateContext returns the validated split candidate context of
// task. Issue-linked tasks, other context types and tampered restriction sets
// are rejected.
func ParseSplitCandidateContext(task db.AgentTaskQueue) (SplitCandidateContext, bool) {
	if task.IssueID.Valid || task.ChatSessionID.Valid || task.AutopilotRunID.Valid || task.DocID.Valid {
		return SplitCandidateContext{}, false
	}
	if len(task.Context) == 0 {
		return SplitCandidateContext{}, false
	}
	var sc SplitCandidateContext
	if err := json.Unmarshal(task.Context, &sc); err != nil {
		return SplitCandidateContext{}, false
	}
	if err := sc.Validate(); err != nil {
		return SplitCandidateContext{}, false
	}
	return sc, true
}

// TaskHasSplitCandidateContext reports whether task carries the split_candidate
// context type, even when the payload fails validation. Claim handlers use it
// to fail closed on malformed split tasks instead of dispatching them as a
// generic issue-less run.
func TaskHasSplitCandidateContext(task db.AgentTaskQueue) bool {
	if len(task.Context) == 0 {
		return false
	}
	var probe struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(task.Context, &probe) == nil && probe.Type == SplitCandidateContextType
}

// SplitCandidateEnqueueParams describes one candidate generation attempt to
// enqueue. The caller (the layer scheduler) has already authorized the initiator
// and chosen an eligible Agent.
type SplitCandidateEnqueueParams struct {
	TenantID        string
	WorkspaceID     string
	ScopeKind       string
	ProjectID       string
	ScopeKey        string
	BatchID         string
	Step            string
	Attempt         int
	AttemptID       string
	AgentID         string
	InitiatorUserID string
	Input           json.RawMessage
}

func (p SplitCandidateEnqueueParams) validate() (SplitCandidateContext, pgtype.UUID, pgtype.UUID, error) {
	agentID, err := util.ParseUUID(p.AgentID)
	if err != nil {
		return SplitCandidateContext{}, pgtype.UUID{}, pgtype.UUID{}, errors.New("agent_id is invalid")
	}
	initiatorID, err := util.ParseUUID(p.InitiatorUserID)
	if err != nil {
		return SplitCandidateContext{}, pgtype.UUID{}, pgtype.UUID{}, errors.New("initiator_user_id is invalid")
	}
	ctx := SplitCandidateContext{
		Type:         SplitCandidateContextType,
		TenantID:     p.TenantID,
		WorkspaceID:  p.WorkspaceID,
		ScopeKind:    p.ScopeKind,
		ProjectID:    p.ProjectID,
		ScopeKey:     p.ScopeKey,
		BatchID:      p.BatchID,
		Step:         p.Step,
		Attempt:      p.Attempt,
		AttemptID:    p.AttemptID,
		Input:        append(json.RawMessage{}, p.Input...),
		Restrictions: SplitCandidateRequiredRestrictions(),
	}
	if err := ctx.Validate(); err != nil {
		return SplitCandidateContext{}, pgtype.UUID{}, pgtype.UUID{}, err
	}
	return ctx, agentID, initiatorID, nil
}

// EnqueueSplitCandidateTask creates an issue-less queued task for one split
// candidate layer and links the target collab.split_attempt row's task_id and
// run_id to it atomically. No placeholder issue is created. The task context
// carries the batch/step/attempt identity plus the restricted input.
func (s *TaskService) EnqueueSplitCandidateTask(ctx context.Context, p SplitCandidateEnqueueParams) (db.AgentTaskQueue, error) {
	if s == nil || s.Queries == nil || s.TxStarter == nil {
		return db.AgentTaskQueue{}, errors.New("split candidate enqueue requires queries and a transaction starter")
	}
	sc, agentID, initiatorID, err := p.validate()
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	agent, err := s.Queries.GetAgent(ctx, agentID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("load agent: %w", err)
	}
	if agent.ArchivedAt.Valid || (agent.LifecycleStatus != "" && agent.LifecycleStatus != "active") {
		return db.AgentTaskQueue{}, errors.New("agent is not active")
	}
	if !agent.RuntimeID.Valid {
		return db.AgentTaskQueue{}, errors.New("agent has no runtime")
	}
	if !agent.WorkspaceID.Valid || util.UUIDToString(agent.WorkspaceID) != p.WorkspaceID {
		return db.AgentTaskQueue{}, errors.New("agent does not belong to the target workspace")
	}
	contextJSON, err := json.Marshal(sc)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("marshal split candidate context: %w", err)
	}
	attr := attribution.DirectHumanRun(initiatorID, "", pgtype.UUID{})
	attr, err = s.applyAttributionFallback(ctx, attr, agent)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	attrSource, _, attrEvidenceKind, attrEvidenceRef := attributionCreateParams(attr)
	taskID := dbid.NewV7()

	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("begin split candidate tx: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)
	// Agent row first, as on every enqueue path.
	if _, err := qtx.GetAgentForClaimUpdate(ctx, agent.ID); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("lock agent: %w", err)
	}
	task, err := qtx.CreateQuickCreateTask(ctx, db.CreateQuickCreateTaskParams{
		ID:                   taskID,
		AgentID:              agent.ID,
		RuntimeID:            agent.RuntimeID,
		Priority:             priorityToInt("high"),
		Context:              contextJSON,
		OriginatorUserID:     initiatorID,
		AccountableUserID:    attr.AccountableUserID,
		OriginatorSource:     attrSource,
		TriggerEvidenceKind:  attrEvidenceKind,
		TriggerEvidenceRefID: attrEvidenceRef,
	})
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("create split candidate task: %w", err)
	}
	// Bind the exact attempt row to the task and run (the platform task row is
	// the run entity), enforcing tenant, scope, batch, step and attempt.
	expectedWorkspace := p.WorkspaceID
	var projectArg any
	if p.ProjectID != "" {
		projectArg = p.ProjectID
	}
	var workspaceArg any = expectedWorkspace
	if p.ScopeKind == "tenant" {
		workspaceArg = nil
	}
	tag, err := tx.Exec(ctx, `
		UPDATE collab.split_attempt
		SET task_id = $1::uuid,
		    run_id = $1::uuid,
		    rev = rev + 1,
		    updated_at = now()
		WHERE id = $2::uuid
		  AND tenant_id = $3::uuid
		  AND scope_kind = $4
		  AND workspace_id IS NOT DISTINCT FROM $5::uuid
		  AND project_id IS NOT DISTINCT FROM $6::uuid
		  AND scope_key = $7::uuid
		  AND batch_id = $8::uuid
		  AND step = $9
		  AND attempt = $10
		  AND task_id IS NULL
		  AND status IN ('pending', 'running')
	`, task.ID, p.AttemptID, p.TenantID, p.ScopeKind, workspaceArg, projectArg, p.ScopeKey, p.BatchID, p.Step, p.Attempt)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("link split attempt: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return db.AgentTaskQueue{}, ErrSplitAttemptLink
	}
	if err := tx.Commit(ctx); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("commit split candidate tx: %w", err)
	}

	slog.Info("split candidate task enqueued",
		"task_id", util.UUIDToString(task.ID),
		"agent_id", util.UUIDToString(agent.ID),
		"batch_id", p.BatchID,
		"step", p.Step,
		"attempt", p.Attempt,
		"attempt_id", p.AttemptID,
		"workspace_id", p.WorkspaceID,
	)
	s.RecordHumanDelegation(ctx, attr)
	s.releaseOwnRun(ctx, attr, task)
	s.NotifyTaskEnqueued(ctx, task)
	return task, nil
}
