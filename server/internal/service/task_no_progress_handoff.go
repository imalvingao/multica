package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const noProgressHandoffPrefix = "no progress guard:"

// noProgressHandoffOutcome carries the committed comment row and the issue
// metadata needed to publish its event after the transaction ends.
type noProgressHandoffOutcome struct {
	issue               db.Issue
	comment             db.Comment
	agentID             pgtype.UUID
	rootComment         *db.Comment
	created             bool
	updated             bool
	issueRevision       int64
	issueUpdatedAt      pgtype.Timestamptz
	issueLastActivityAt pgtype.Timestamptz
}

// normalizeNoProgressHandoff keeps the persisted handoff inside the public
// contract: one bounded, redacted UTF-8 comment that keeps the guard prefix
// and the resume hint.
func normalizeNoProgressHandoff(raw string) string {
	handoff := strings.TrimSpace(util.SanitizeTextForPostgres(raw))
	if handoff == "" {
		return ""
	}
	handoff = strings.TrimSpace(redact.Text(handoff))
	if handoff == "" {
		return ""
	}
	if !strings.HasPrefix(handoff, noProgressHandoffPrefix) {
		handoff = noProgressHandoffPrefix + " " + handoff
	}
	handoff = strings.TrimRight(handoff, " \t\r\n")
	if !strings.HasSuffix(handoff, progressguard.ResumeHint) {
		handoff += "\n\n" + progressguard.ResumeHint
	}
	return progressguard.BoundHandoff(handoff)
}

// applyNoProgressHandoffTx writes the single no-progress handoff comment for a
// terminal task. The caller must hold the task row lock for the rest of the
// transaction, which serializes first-writer-wins creation and the in-place
// upgrade from the server backstop placeholder to the daemon's richer summary.
func (s *TaskService) applyNoProgressHandoffTx(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue, rawHandoff string, fromDaemon bool) (*noProgressHandoffOutcome, error) {
	if s == nil || qtx == nil || !task.IssueID.Valid || !task.AgentID.Valid {
		return nil, nil
	}
	if task.FailureReason.String != taskfailure.ReasonNoProgressTimeout.String() {
		return nil, nil
	}
	if task.Status != "cancelled" && task.Status != "failed" {
		return nil, nil
	}
	content := normalizeNoProgressHandoff(rawHandoff)
	if content == "" {
		return nil, nil
	}
	issue, err := qtx.GetIssue(ctx, task.IssueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("load issue for no-progress handoff: %w", err)
	}

	existing, err := qtx.GetNoProgressHandoffComment(ctx, db.GetNoProgressHandoffCommentParams{
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		SourceTaskID: task.ID,
	})
	switch {
	case err == nil:
		// A daemon handoff is authoritative over the server placeholder, and
		// only while the placeholder still carries its pending marker. Once a
		// daemon handoff exists, later reports are idempotent no-ops.
		if !fromDaemon || !strings.Contains(existing.Content, progressguard.ServerBackstopPendingMarker) {
			return nil, nil
		}
		if existing.Content == content {
			return nil, nil
		}
		updated, err := qtx.UpdateComment(ctx, db.UpdateCommentParams{
			ID:               existing.ID,
			Content:          content,
			SourceTaskID:     existing.SourceTaskID,
			ExpectedRevision: pgtype.Int8{Int64: existing.Revision, Valid: true},
			ContentBase:      pgtype.Text{String: existing.Content, Valid: true},
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// The comment changed or was removed concurrently; leave that
			// version in place rather than overwriting a user's edit.
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("upgrade no-progress handoff: %w", err)
		}
		return &noProgressHandoffOutcome{
			issue:               issue,
			comment:             updated.Comment(),
			agentID:             task.AgentID,
			updated:             true,
			issueRevision:       updated.IssueRevision,
			issueUpdatedAt:      updated.IssueUpdatedAt,
			issueLastActivityAt: updated.IssueLastActivityAt,
		}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("find no-progress handoff comment: %w", err)
	}

	created, err := qtx.CreateComment(ctx, db.CreateCommentParams{
		ID:           dbid.NewV7(),
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		AuthorType:   "agent",
		AuthorID:     task.AgentID,
		Content:      content,
		Type:         "system",
		ParentID:     task.TriggerCommentID,
		SourceTaskID: task.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("create no-progress handoff comment: %w", err)
	}
	outcome := &noProgressHandoffOutcome{
		issue:               issue,
		comment:             created.Comment(),
		agentID:             task.AgentID,
		created:             true,
		issueRevision:       created.IssueRevision,
		issueUpdatedAt:      created.IssueUpdatedAt,
		issueLastActivityAt: created.IssueLastActivityAt,
	}
	if task.TriggerCommentID.Valid {
		if root, err := qtx.GetThreadRoot(ctx, db.GetThreadRootParams{
			CommentID:   task.TriggerCommentID,
			WorkspaceID: issue.WorkspaceID,
		}); err == nil {
			outcome.rootComment = &root
		}
	}
	return outcome, nil
}

// EnsureNoProgressHandoffComment idempotently persists the bounded no-progress
// handoff for a terminal task. It is a no-op for any other status or failure
// reason, and for repeated reports once the handoff exists.
func (s *TaskService) EnsureNoProgressHandoffComment(ctx context.Context, taskID pgtype.UUID, rawHandoff string, fromDaemon bool) (db.Comment, error) {
	if s == nil || s.Queries == nil || normalizeNoProgressHandoff(rawHandoff) == "" {
		return db.Comment{}, nil
	}
	var outcome *noProgressHandoffOutcome
	if err := s.runInTx(ctx, func(qtx *db.Queries) error {
		task, err := qtx.GetAgentTaskForDelegatedFailureUpdate(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock task for no-progress handoff: %w", err)
		}
		outcome, err = s.applyNoProgressHandoffTx(ctx, qtx, task, rawHandoff, fromDaemon)
		return err
	}); err != nil {
		return db.Comment{}, err
	}
	if outcome == nil {
		return db.Comment{}, nil
	}
	s.publishNoProgressHandoff(ctx, outcome)
	return outcome.comment, nil
}

// publishNoProgressHandoff broadcasts the committed handoff comment and keeps
// the thread/issue touch semantics of a normal agent comment.
func (s *TaskService) publishNoProgressHandoff(ctx context.Context, outcome *noProgressHandoffOutcome) {
	if s == nil || outcome == nil || !outcome.comment.ID.Valid {
		return
	}
	workspaceID := util.UUIDToString(outcome.issue.WorkspaceID)
	agentID := util.UUIDToString(outcome.agentID)
	commentFields := noProgressHandoffEventFields(outcome.comment)
	payload := map[string]any{
		"comment":             commentFields,
		"issue_title":         outcome.issue.Title,
		"issue_status":        outcome.issue.Status,
		"issue_revision":      outcome.issueRevision,
		"issue_assignee_type": util.TextToPtr(outcome.issue.AssigneeType),
		"issue_assignee_id":   util.UUIDToPtr(outcome.issue.AssigneeID),
	}
	AddCommentIssueTouch(payload, outcome.issueUpdatedAt, outcome.issueLastActivityAt)
	if s.Bus != nil {
		eventType := protocol.EventCommentCreated
		if outcome.updated {
			eventType = protocol.EventCommentUpdated
		}
		s.Bus.Publish(events.Event{
			Type:        eventType,
			WorkspaceID: workspaceID,
			ActorType:   "agent",
			ActorID:     agentID,
			Payload:     payload,
		})
	}
	if outcome.created {
		s.AutoUnresolveThreadOnReply(ctx, outcome.rootComment, workspaceID, "agent", agentID, outcome.comment.SourceTaskID)
	}
}

// noProgressHandoffEventFields renders the comment snapshot carried by the
// handoff events. It mirrors the fields clients read from CommentResponse so
// upgrading a placeholder in place does not clear pinned/resolved metadata.
func noProgressHandoffEventFields(c db.Comment) map[string]any {
	return map[string]any{
		"id":                 util.UUIDToString(c.ID),
		"issue_id":           util.UUIDToString(c.IssueID),
		"author_type":        c.AuthorType,
		"author_id":          util.UUIDToString(c.AuthorID),
		"content":            c.Content,
		"type":               c.Type,
		"parent_id":          util.UUIDToPtr(c.ParentID),
		"created_at":         util.TimestampToString(c.CreatedAt),
		"updated_at":         util.TimestampToString(c.UpdatedAt),
		"revision":           c.Revision,
		"resolved_at":        util.TimestampToPtr(c.ResolvedAt),
		"resolved_by_type":   util.TextToPtr(c.ResolvedByType),
		"resolved_by_id":     util.UUIDToPtr(c.ResolvedByID),
		"pinned_at":          util.TimestampToPtr(c.PinnedAt),
		"pinned_by_type":     util.TextToPtr(c.PinnedByType),
		"pinned_by_id":       util.UUIDToPtr(c.PinnedByID),
		"source_task_id":     util.UUIDToPtr(c.SourceTaskID),
		"deleted_at":         util.TimestampToPtr(c.DeletedAt),
		"quick_action_id":    util.UUIDToPtr(c.QuickActionID),
		"actor_source":       util.TextToPtr(c.ActorSource),
		"actor_source_label": util.TextToPtr(c.ActorSourceLabel),
		"reactions":          []any{},
		"attachments":        []any{},
	}
}
