package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// SplitEpicWriter is the PostgreSQL-backed SplitTargetWriter for epic nodes.
// It inserts unstarted draft epics into collab.epic inside the active split
// confirmation transaction and never commits, dispatches runs or publishes
// events on its own. The framework owns commit and rollback.
type SplitEpicWriter struct {
	db PGExecutor
}

var _ SplitTargetWriter = (*SplitEpicWriter)(nil)

// NewSplitEpicWriter builds the epic writer over a database executor. The
// executor joins the context transaction supplied by RunSplitTx.
func NewSplitEpicWriter(db PGExecutor) *SplitEpicWriter {
	return &SplitEpicWriter{db: bindTxDB(db)}
}

func splitWriterFieldError(node SplitNode, field string, err *Error) *Error {
	if err == nil {
		return nil
	}
	prefix := "nodes[" + node.LocalID + "]."
	if field != "" {
		return newError(err.Status, err.Code, err.Message, prefix+"fields."+field)
	}
	if err.Field != "" && !strings.HasPrefix(err.Field, "nodes[") {
		return newError(err.Status, err.Code, err.Message, prefix+err.Field)
	}
	return err
}

// CreateSplitTarget validates the epic node fields and inserts one draft epic
// bound to the requirement and confirmed baseline of the split source.
func (w *SplitEpicWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	if w == nil || w.db == nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	node := req.Node
	if node.Kind != SplitKindEpic {
		return SplitTargetWriteResult{}, ErrInvalidField("nodes["+node.LocalID+"].kind", "epic writer only creates epic nodes")
	}
	if req.SourceKind != SplitSourceRequirement {
		return SplitTargetWriteResult{}, ErrInvalidField("source.kind", "epic nodes can only split a requirement source")
	}
	if req.Parent != nil || node.ParentLocalID != nil {
		return SplitTargetWriteResult{}, ErrInvalidField("nodes["+node.LocalID+"].parent_local_id", "epic nodes must be roots of a requirement split")
	}
	if req.Scope.Validate() != nil {
		return SplitTargetWriteResult{}, ErrInvalidField("scope", "valid scope is required")
	}
	if !ValidUUID(req.SourceID) {
		return SplitTargetWriteResult{}, ErrInvalidField("source.id", "source id must be a UUID")
	}
	if !ValidUUID(req.BaselineID) {
		return SplitTargetWriteResult{}, ErrInvalidField("baseline_id", "baseline id must be a UUID")
	}
	actor := strings.TrimSpace(req.Identity.UserID)
	if !ValidUUID(actor) {
		return SplitTargetWriteResult{}, ErrHumanRequired("a human user is required to create epics")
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
		if normalized == "" {
			return SplitTargetWriteResult{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.id", "epic owner must be a UUID")
		}
		ownerID = normalized
	}
	followers, ferr := normalizeUUIDList(node.Fields.Followers, "followers")
	if ferr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(node, "followers", ferr)
	}
	if followers == nil {
		followers = []string{}
	}
	followersJSON, jerr := json.Marshal(followers)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	if contextTxFrom(ctx) == nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	id := uuid.NewString()
	code := epicCodeForID(id)
	now := time.Now().UTC()
	row := w.db.QueryRow(ctx, `INSERT INTO collab.epic (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		code, title, state, baseline_id, requirement_id, owner_id, followers_json, progress
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10::text, $11::text, $12::uuid, $13::uuid, $14::uuid, $15::jsonb, 0
	) RETURNING `+epicColumns,
		id, req.Scope.TenantID, string(req.Scope.Kind), nullableScopeUUID(req.Scope.WorkspaceID), nullableScopeUUID(req.Scope.ProjectID), req.Scope.ScopeKey(),
		actor, now, code, title, EpicStateDraft, req.BaselineID, req.SourceID, nullableScopeUUID(ownerID), followersJSON)
	rec, err := scanEpic(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23505":
				return SplitTargetWriteResult{}, newError(409, "ALREADY_LINKED", "an epic with the same identity already exists", fmt.Sprintf("nodes[%s]", node.LocalID))
			case "23514", "23502", "22P02":
				return SplitTargetWriteResult{}, ErrInvalidField(fmt.Sprintf("nodes[%s]", node.LocalID), "epic fields violate storage constraints")
			}
		}
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(err, nil)
	}
	if syncErr := NewPGSplitSync(w.db).EpicChanged(ctx, rec, "", actor, now); syncErr != nil {
		return SplitTargetWriteResult{}, syncErr
	}
	return SplitTargetWriteResult{ID: rec.ID, Code: rec.Code}, nil
}
