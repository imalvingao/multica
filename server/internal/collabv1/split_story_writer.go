package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// SplitStoryWriter is the PostgreSQL-backed SplitTargetWriter for story nodes.
// It inserts unstarted draft user/enabler stories into collab.story inside the
// active split confirmation transaction, pins the parent epic's current active
// product and technical solution versions, and never commits, dispatches runs
// or publishes events on its own. The framework owns commit and rollback.
type SplitStoryWriter struct {
	db PGExecutor
}

var _ SplitTargetWriter = (*SplitStoryWriter)(nil)

// NewSplitStoryWriter builds the story writer over a database executor. The
// executor joins the context transaction supplied by RunSplitTx.
func NewSplitStoryWriter(db PGExecutor) *SplitStoryWriter {
	return &SplitStoryWriter{db: bindTxDB(db)}
}

type splitStoryNodeValues struct {
	Title       string
	Description string
	Type        string
	OwnerType   string
	OwnerID     string
	Followers   []string
	Criteria    []string
	Custom      map[string]any
}

type splitStoryWritePlan struct {
	Actor                 string
	EpicID                string
	ExpectedRequirementID string
	Values                splitStoryNodeValues
}

// splitPlanStoryWrite performs every request-level validation shared by the
// PG writer and the memory test port.
func splitPlanStoryWrite(req SplitTargetWriteRequest) (splitStoryWritePlan, *Error) {
	node := req.Node
	if node.Kind != SplitKindStory {
		return splitStoryWritePlan{}, ErrInvalidField("nodes["+node.LocalID+"].kind", "story writer only creates story nodes")
	}
	if req.Scope.Validate() != nil {
		return splitStoryWritePlan{}, ErrInvalidField("scope", "valid scope is required")
	}
	if !ValidUUID(req.SourceID) {
		return splitStoryWritePlan{}, ErrInvalidField("source.id", "source id must be a UUID")
	}
	if !ValidUUID(req.BaselineID) {
		return splitStoryWritePlan{}, ErrInvalidField("baseline_id", "baseline id must be a UUID")
	}
	actor := strings.TrimSpace(req.Identity.UserID)
	if !ValidUUID(actor) {
		return splitStoryWritePlan{}, ErrHumanRequired("a human user is required to create stories")
	}
	epicID, expectedRequirementID, terr := splitStoryEpicTarget(req)
	if terr != nil {
		return splitStoryWritePlan{}, terr
	}
	values, verr := splitNormalizeStoryNodeValues(node, req.TemplateFields)
	if verr != nil {
		return splitStoryWritePlan{}, verr
	}
	return splitStoryWritePlan{
		Actor:                 actor,
		EpicID:                epicID,
		ExpectedRequirementID: expectedRequirementID,
		Values:                values,
	}, nil
}

// splitStoryEpicTarget resolves the parent epic of a story node. Root story
// nodes belong to the split source epic; child story nodes belong to the epic
// node created earlier in the same requirement split transaction.
func splitStoryEpicTarget(req SplitTargetWriteRequest) (string, string, *Error) {
	node := req.Node
	field := "nodes[" + node.LocalID + "].parent_local_id"
	if req.Parent != nil {
		if req.Parent.Kind != SplitKindEpic || !ValidUUID(req.Parent.ID) {
			return "", "", ErrInvalidField(field, "story parent must be a newly created epic")
		}
		if req.SourceKind != SplitSourceRequirement {
			return "", "", ErrInvalidField(field, "only requirement splits can nest story nodes under a new epic")
		}
		if node.ParentLocalID == nil || strings.TrimSpace(*node.ParentLocalID) == "" {
			return "", "", ErrInvalidField(field, "parent_local_id is required for child story nodes")
		}
		return req.Parent.ID, req.SourceID, nil
	}
	if node.ParentLocalID != nil {
		return "", "", ErrInvalidField(field, "parent_local_id does not resolve to a created target")
	}
	if req.SourceKind != SplitSourceEpic {
		return "", "", ErrInvalidField("source.kind", "root story nodes can only split an epic source")
	}
	return req.SourceID, "", nil
}

func splitNormalizeStoryNodeValues(node SplitNode, templateFields []FieldDef) (splitStoryNodeValues, *Error) {
	title, terr := normalizeEpicTitle(node.Fields.Title)
	if terr != nil {
		return splitStoryNodeValues{}, splitWriterFieldError(node, "title", terr)
	}
	description, derr := normalizeStoryDescription(node.Fields.Description, true)
	if derr != nil {
		return splitStoryNodeValues{}, splitWriterFieldError(node, "description", derr)
	}
	storyType, tyerr := normalizeStoryType(node.Fields.Type, true)
	if tyerr != nil {
		return splitStoryNodeValues{}, splitWriterFieldError(node, "type", tyerr)
	}
	ownerType, ownerID := "", ""
	if owner := node.Fields.Owner; owner != nil {
		if owner.Type != SplitOwnerTypeUser && owner.Type != SplitOwnerTypeAgent {
			return splitStoryNodeValues{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.type", "story owner must be a user or agent")
		}
		normalized, oerr := normalizeOwnerID(owner.ID)
		if oerr != nil {
			return splitStoryNodeValues{}, splitWriterFieldError(node, "owner.id", oerr)
		}
		if normalized == "" {
			return splitStoryNodeValues{}, ErrInvalidField("nodes["+node.LocalID+"].fields.owner.id", "story owner must be a UUID")
		}
		ownerType, ownerID = owner.Type, normalized
	}
	followers, ferr := normalizeUUIDList(node.Fields.Followers, "followers")
	if ferr != nil {
		return splitStoryNodeValues{}, splitWriterFieldError(node, "followers", ferr)
	}
	if followers == nil {
		followers = []string{}
	}
	criteria, cerr := normalizeStoryCriteria(node.Fields.Criteria)
	if cerr != nil {
		return splitStoryNodeValues{}, splitWriterFieldError(node, "criteria", cerr)
	}
	if criteria == nil {
		criteria = []string{}
	}
	custom, cuerr := splitValidateStoryCustom(node, node.Fields.Custom, templateFields)
	if cuerr != nil {
		return splitStoryNodeValues{}, cuerr
	}
	return splitStoryNodeValues{
		Title:       title,
		Description: description,
		Type:        storyType,
		OwnerType:   ownerType,
		OwnerID:     ownerID,
		Followers:   followers,
		Criteria:    criteria,
		Custom:      custom,
	}, nil
}

// splitValidateStoryCustom validates story custom values against the pinned
// trusted template definitions. Only configured custom fields with values
// matching the declared field type and options are accepted; unknown fields
// and type mismatches fail with a field-level error pointing at the node's
// custom key.
func splitValidateStoryCustom(node SplitNode, raw map[string]any, templateFields []FieldDef) (map[string]any, *Error) {
	normalized, nerr := normalizeStoryCustom(raw)
	if nerr != nil {
		return nil, splitWriterFieldError(node, "custom", nerr)
	}
	defs := make(map[string]FieldDef, len(templateFields))
	for _, field := range templateFields {
		defs[field.Key] = field
	}
	keys := make([]string, 0, len(normalized))
	for key := range normalized {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(normalized))
	for _, key := range keys {
		fieldPath := "nodes[" + node.LocalID + "].fields.custom." + key
		def, ok := defs[key]
		if !ok {
			return nil, ErrInvalidField(fieldPath, "custom field is not defined by the template")
		}
		if verr := validateConfigValue(fieldPath, def.Type, def.Options, normalized[key]); verr != nil {
			return nil, verr
		}
		out[key] = normalized[key]
	}
	return out, nil
}

// splitPinStorySolutionRefs enforces solution version pinning for story
// writes. A story always binds the parent epic's current active solutions:
// empty refs inherit every active version, explicit refs must match that
// active set exactly, and templates that require a solution cannot create a
// story while the epic has none.
func splitPinStorySolutionRefs(activeIDs, requested []string, requireSolution bool, node SplitNode) ([]string, *Error) {
	field := "nodes[" + node.LocalID + "].fields.solution_refs"
	active := append([]string{}, activeIDs...)
	sort.Strings(active)
	if len(requested) == 0 {
		if len(active) == 0 && requireSolution {
			return nil, newError(http.StatusUnprocessableEntity, "SOLUTION_REQUIRED", "an active solution is required for this layer", field)
		}
		return active, nil
	}
	refs, nerr := normalizeUUIDList(requested, "solution_refs")
	if nerr != nil {
		return nil, splitWriterFieldError(node, "solution_refs", nerr)
	}
	stale := newError(http.StatusUnprocessableEntity, "SOLUTION_REQUIRED", "solution_refs must reference the current active solution versions of the parent epic", field)
	if len(active) == 0 {
		return nil, stale
	}
	activeSet := make(map[string]bool, len(active))
	for _, id := range active {
		activeSet[id] = true
	}
	if len(refs) != len(active) {
		return nil, stale
	}
	for _, ref := range refs {
		if !activeSet[ref] {
			return nil, stale
		}
	}
	return active, nil
}

// CreateSplitTarget validates the story node fields, pins the parent epic's
// active product/technical solution versions and inserts one draft story bound
// to the confirmed baseline of the split source.
func (w *SplitStoryWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	if w == nil || w.db == nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	plan, perr := splitPlanStoryWrite(req)
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	node := req.Node
	if contextTxFrom(ctx) == nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}

	var epicRequirementID string
	var epicArchivedAt pgtype.Timestamptz
	err := w.db.QueryRow(ctx, `SELECT requirement_id::text, archived_at FROM collab.epic
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, plan.EpicID, req.Scope.TenantID).Scan(&epicRequirementID, &epicArchivedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitTargetWriteResult{}, withEpicNotFoundField(ErrNotFound())
		}
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(err, nil)
	}
	if epicArchivedAt.Valid {
		return SplitTargetWriteResult{}, epicArchivedError()
	}
	if plan.ExpectedRequirementID != "" && epicRequirementID != plan.ExpectedRequirementID {
		return SplitTargetWriteResult{}, ErrInvalidField("nodes["+node.LocalID+"].parent_local_id", "parent epic does not belong to the split source")
	}

	rows, qerr := w.db.Query(ctx, `SELECT id::text, active, archived_at IS NOT NULL FROM collab.solution
		WHERE tenant_id = $1::uuid AND epic_id = $2::uuid ORDER BY id ASC FOR UPDATE`, req.Scope.TenantID, plan.EpicID)
	if qerr != nil {
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(qerr, nil)
	}
	activeIDs := []string{}
	for rows.Next() {
		var id string
		var active, archived bool
		if serr := rows.Scan(&id, &active, &archived); serr != nil {
			rows.Close()
			return SplitTargetWriteResult{}, ErrInternal()
		}
		if active && !archived {
			activeIDs = append(activeIDs, id)
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(rerr, nil)
	}
	rows.Close()

	solutionRefs, pinErr := splitPinStorySolutionRefs(activeIDs, node.Fields.SolutionRefs, req.TemplateRequiresSolution, node)
	if pinErr != nil {
		return SplitTargetWriteResult{}, pinErr
	}

	stateLinkage := map[string]string{}
	if ValidUUID(req.TemplateID) {
		var linkageJSON []byte
		lerr := w.db.QueryRow(ctx, `SELECT story_state_linkage_json FROM collab.template
			WHERE id = $1::uuid AND tenant_id = $2::uuid`, req.TemplateID, req.Scope.TenantID).Scan(&linkageJSON)
		if lerr != nil && !errors.Is(lerr, pgx.ErrNoRows) {
			return SplitTargetWriteResult{}, mapEpicSolutionPGError(lerr, nil)
		}
		if lerr == nil && len(bytes.TrimSpace(linkageJSON)) > 0 && string(bytes.TrimSpace(linkageJSON)) != "null" {
			if jerr := json.Unmarshal(linkageJSON, &stateLinkage); jerr != nil {
				return SplitTargetWriteResult{}, ErrInternal()
			}
		}
	}
	if stateLinkage == nil {
		stateLinkage = map[string]string{}
	}

	values := plan.Values
	followersJSON, jerr := json.Marshal(values.Followers)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	refsJSON, jerr := json.Marshal(solutionRefs)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	criteriaJSON, jerr := json.Marshal(values.Criteria)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	customJSON, jerr := json.Marshal(values.Custom)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}
	linkageJSON, jerr := json.Marshal(stateLinkage)
	if jerr != nil {
		return SplitTargetWriteResult{}, ErrInternal()
	}

	id := uuid.NewString()
	now := time.Now().UTC()
	row := w.db.QueryRow(ctx, `INSERT INTO collab.story (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		epic_id, type, title, description, state, owner_type, owner_id, followers_json, solution_refs_json,
		criteria_json, custom_json, state_linkage_json, baseline_id, progress,
		dispatch_assignee_type, dispatch_assignee_id, dispatch_stage, dispatched_by, dispatched_at
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::text, $11::text, $12::text, $13::text, NULLIF($14::text, ''), $15::uuid, $16::jsonb, $17::jsonb,
		$18::jsonb, $19::jsonb, $20::jsonb, $21::uuid, 0,
		NULLIF($22::text, ''), $23::uuid, $24::text, $25::uuid, $26::timestamptz
	) RETURNING `+storyColumns,
		id, req.Scope.TenantID, string(req.Scope.Kind), nullableScopeUUID(req.Scope.WorkspaceID), nullableScopeUUID(req.Scope.ProjectID), req.Scope.ScopeKey(),
		plan.Actor, now, plan.EpicID, values.Type, values.Title, values.Description, EpicStateDraft, values.OwnerType, nullableScopeUUID(values.OwnerID),
		followersJSON, refsJSON, criteriaJSON, customJSON, linkageJSON, req.BaselineID,
		"", nil, "", nil, nil)
	out, err := scanStory(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23514", "23502", "22P02":
				return SplitTargetWriteResult{}, ErrInvalidField(fmt.Sprintf("nodes[%s]", node.LocalID), "story fields violate storage constraints")
			}
		}
		return SplitTargetWriteResult{}, mapEpicSolutionPGError(err, nil)
	}
	if syncErr := NewPGSplitSync(w.db).StoryChanged(ctx, out, "", plan.Actor, now); syncErr != nil {
		return SplitTargetWriteResult{}, syncErr
	}
	return SplitTargetWriteResult{ID: out.ID, Code: storyCodeForID(out.ID)}, nil
}
