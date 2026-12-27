package handler

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/tenantctx"
	tenantdb "github.com/multica-ai/multica/server/internal/tenantquery/tenantdb"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// T-16q query extension adapters.
//
// Tenant-aware reads are implemented in internal/tenantquery/queries.sql and
// generated into internal/tenantquery/tenantdb. They run only when tenant
// checks are enabled (dual/tenant mode) and the handler has a direct DB handle.
// In tenant/dual mode a handler without a direct DB handle fails closed instead
// of falling back to the legacy queries, which scope tasks by agent home
// workspace and therefore do not provide equivalent isolation. Legacy mode
// keeps the upstream queries unchanged so pre-migration behavior is preserved.
//
// Both paths share the same authorization / redaction logic in the handlers,
// and the extension queries are the source of truth for the tenant-aware agent
// set and task ownership.

var errTenantQueryRequiresDB = errors.New("tenant-aware query requires a direct database handle")

func tenantExtensionEnabled() bool {
	return tenantctx.ModeFromEnv().TenantChecksEnabled()
}

func (h *Handler) tenantQueries() (*tenantdb.Queries, error) {
	if !tenantExtensionEnabled() {
		return nil, nil
	}
	if h.DB == nil {
		return nil, errTenantQueryRequiresDB
	}
	return tenantdb.New(h.DB), nil
}

func convertTenantAgents(in []tenantdb.Agent) []db.Agent {
	out := make([]db.Agent, len(in))
	for i := range in {
		// Compiles only while the extension row names every agent column.
		out[i] = db.Agent(in[i])
	}
	return out
}

func convertTenantTaskQueueRows(in []tenantdb.AgentTaskQueue) []db.AgentTaskQueue {
	out := make([]db.AgentTaskQueue, len(in))
	for i := range in {
		// Compiles only while the extension snapshot names every task column;
		// a missing fork column (tenant_id, project_id, execution_scope,
		// execution_namespace, stopped_reason, ...) fails the build.
		out[i] = db.AgentTaskQueue(in[i])
	}
	return out
}

func (h *Handler) listAgentsForWorkspaceIn(ctx context.Context, workspaceID pgtype.UUID, includeArchived bool) ([]db.Agent, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		if includeArchived {
			rows, err := q.ListAllAgentsForWorkspace(ctx, workspaceID)
			return convertTenantAgents(rows), err
		}
		rows, err := q.ListAgentsForWorkspace(ctx, workspaceID)
		return convertTenantAgents(rows), err
	}
	if includeArchived {
		return h.Queries.ListAllAgentsForWorkspace(ctx, workspaceID)
	}
	return h.Queries.ListAgentsForWorkspace(ctx, workspaceID)
}

func (h *Handler) listAllAgentsForWorkspaceIn(ctx context.Context, workspaceID pgtype.UUID) ([]db.Agent, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		rows, err := q.ListAllAgentsForWorkspace(ctx, workspaceID)
		return convertTenantAgents(rows), err
	}
	return h.Queries.ListAllAgentsForWorkspace(ctx, workspaceID)
}

func (h *Handler) listAllAgentsAnyKindForWorkspaceIn(ctx context.Context, workspaceID pgtype.UUID) ([]db.Agent, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		rows, err := q.ListAllAgentsAnyKind(ctx, workspaceID)
		return convertTenantAgents(rows), err
	}
	return h.Queries.ListAllAgentsAnyKind(ctx, workspaceID)
}

func (h *Handler) getAgentForWorkspaceIn(ctx context.Context, agentID, workspaceID pgtype.UUID) (db.Agent, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return db.Agent{}, err
	}
	if q != nil {
		row, err := q.GetAgentForWorkspace(ctx, tenantdb.GetAgentForWorkspaceParams{ID: agentID, WorkspaceID: workspaceID})
		return db.Agent(row), err
	}
	return h.Queries.GetAgentForWorkspace(ctx, db.GetAgentForWorkspaceParams{ID: agentID, WorkspaceID: workspaceID})
}

type workspaceAgentRunCountRow struct {
	AgentID  pgtype.UUID
	RunCount int32
}

func (h *Handler) listWorkspaceAgentRunCountsIn(ctx context.Context, workspaceID pgtype.UUID) ([]workspaceAgentRunCountRow, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		rows, err := q.GetWorkspaceAgentRunCounts(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		out := make([]workspaceAgentRunCountRow, len(rows))
		for i, row := range rows {
			out[i] = workspaceAgentRunCountRow{AgentID: row.AgentID, RunCount: row.RunCount}
		}
		return out, nil
	}
	rows, err := h.Queries.GetWorkspaceAgentRunCounts(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]workspaceAgentRunCountRow, len(rows))
	for i, row := range rows {
		out[i] = workspaceAgentRunCountRow{AgentID: row.AgentID, RunCount: row.RunCount}
	}
	return out, nil
}

type workspaceAgentActivityRow struct {
	AgentID        pgtype.UUID
	Bucket         pgtype.Timestamptz
	TaskCount      int32
	FailedCount    int32
	CompletedCount int32
	CancelledCount int32
	DurationMs     float64
	DurationCount  int32
}

func (h *Handler) listWorkspaceAgentActivity30dIn(ctx context.Context, workspaceID pgtype.UUID) ([]workspaceAgentActivityRow, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		rows, err := q.GetWorkspaceAgentActivity30d(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		out := make([]workspaceAgentActivityRow, len(rows))
		for i, row := range rows {
			out[i] = workspaceAgentActivityRow{
				AgentID: row.AgentID, Bucket: row.Bucket, TaskCount: row.TaskCount,
				FailedCount: row.FailedCount, CompletedCount: row.CompletedCount,
				CancelledCount: row.CancelledCount, DurationMs: row.DurationMs,
				DurationCount: row.DurationCount,
			}
		}
		return out, nil
	}
	rows, err := h.Queries.GetWorkspaceAgentActivity30d(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]workspaceAgentActivityRow, len(rows))
	for i, row := range rows {
		out[i] = workspaceAgentActivityRow{
			AgentID: row.AgentID, Bucket: row.Bucket, TaskCount: row.TaskCount,
			FailedCount: row.FailedCount, CompletedCount: row.CompletedCount,
			CancelledCount: row.CancelledCount, DurationMs: row.DurationMs,
			DurationCount: row.DurationCount,
		}
	}
	return out, nil
}

func (h *Handler) listWorkspaceAgentTaskSnapshotIn(ctx context.Context, workspaceID pgtype.UUID) ([]db.AgentTaskQueue, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		rows, err := q.ListWorkspaceAgentTaskSnapshot(ctx, workspaceID)
		return convertTenantTaskQueueRows(rows), err
	}
	return h.Queries.ListWorkspaceAgentTaskSnapshot(ctx, workspaceID)
}

// listAgentTasksInWorkspaceIn returns agent run history scoped to the request
// workspace. In tenant/dual mode it uses the extension query so another
// workspace's tasks can never appear in this workspace's history; a handler
// without a direct DB handle fails closed instead of using the legacy query.
func (h *Handler) listAgentTasksInWorkspaceIn(
	ctx context.Context,
	agentID, workspaceID pgtype.UUID,
	beforeCreatedAt pgtype.Timestamptz,
	beforeID pgtype.UUID,
	pageLimit int32,
) ([]db.AgentTaskQueue, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		arg := tenantdb.ListAgentTasksInWorkspaceParams{
			WorkspaceID: workspaceID, AgentID: agentID,
			BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID, PageLimit: pageLimit,
		}
		query := func(ctx context.Context, dbtx db.DBTX) ([]db.AgentTaskQueue, error) {
			rows, err := tenantdb.New(dbtx).ListAgentTasksInWorkspace(ctx, arg)
			if err != nil {
				return nil, err
			}
			out := make([]db.AgentTaskQueue, len(rows))
			for i := range rows {
				// Compiles only while the extension row names every task column.
				out[i] = db.AgentTaskQueue(rows[i])
			}
			return out, nil
		}
		if h.ReadSelector == nil {
			return query(ctx, h.DB)
		}
		return dbreader.ReadRaw(ctx, h.ReadSelector, dbreader.BusinessAgentTasks, dbreader.EventualConsistency, h.DB, query)
	}

	legacy := func(ctx context.Context, queries *db.Queries) ([]db.AgentTaskQueue, error) {
		rows, err := queries.ListAgentTasks(ctx, db.ListAgentTasksParams{
			AgentID: agentID, BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID,
			PageLimit: pageLimit,
		})
		if err != nil {
			return nil, err
		}
		out := make([]db.AgentTaskQueue, len(rows))
		for i, row := range rows {
			// The conversion compiles only while the query names every column
			// of the table, so a new column cannot silently go missing from
			// history.
			out[i] = db.AgentTaskQueue(row)
		}
		return out, nil
	}
	if h.ReadSelector == nil {
		return legacy(ctx, h.Queries)
	}
	return dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessAgentTasks, dbreader.EventualConsistency, legacy)
}

type workingAgentQueryRow struct {
	ID               pgtype.UUID
	Name             string
	AvatarURL        pgtype.Text
	RunningTaskCount int32
	IssueIDs         []pgtype.UUID
}

func (h *Handler) listWorkspaceWorkingAgentsIn(ctx context.Context, arg db.ListWorkspaceWorkingAgentsParams) ([]workingAgentQueryRow, error) {
	q, err := h.tenantQueries()
	if err != nil {
		return nil, err
	}
	if q != nil {
		extArg := tenantdb.ListWorkspaceWorkingAgentsParams{
			ID: arg.WorkspaceID, WorkType: arg.WorkType, MineRelation: arg.MineRelation,
			MemberID: arg.MemberID, ParentIssueID: arg.ParentIssueID, ProjectID: arg.ProjectID,
		}
		query := func(ctx context.Context, dbtx db.DBTX) ([]workingAgentQueryRow, error) {
			rows, err := tenantdb.New(dbtx).ListWorkspaceWorkingAgents(ctx, extArg)
			if err != nil {
				return nil, err
			}
			out := make([]workingAgentQueryRow, len(rows))
			for i, row := range rows {
				out[i] = workingAgentQueryRow{ID: row.ID, Name: row.Name, AvatarURL: row.AvatarUrl, RunningTaskCount: row.RunningTaskCount, IssueIDs: row.IssueIds}
			}
			return out, nil
		}
		if h.ReadSelector == nil {
			return query(ctx, h.DB)
		}
		return dbreader.ReadRaw(ctx, h.ReadSelector, dbreader.BusinessWorkingAgents, dbreader.EventualConsistency, h.DB, query)
	}

	legacy := func(ctx context.Context, queries *db.Queries) ([]db.ListWorkspaceWorkingAgentsRow, error) {
		return queries.ListWorkspaceWorkingAgents(ctx, arg)
	}
	var rows []db.ListWorkspaceWorkingAgentsRow
	var legacyErr error
	if h.ReadSelector == nil {
		rows, legacyErr = legacy(ctx, h.Queries)
	} else {
		rows, legacyErr = dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessWorkingAgents, dbreader.EventualConsistency, legacy)
	}
	if legacyErr != nil {
		return nil, legacyErr
	}
	out := make([]workingAgentQueryRow, len(rows))
	for i, row := range rows {
		out[i] = workingAgentQueryRow{ID: row.ID, Name: row.Name, AvatarURL: row.AvatarUrl, RunningTaskCount: row.RunningTaskCount, IssueIDs: row.IssueIds}
	}
	return out, nil
}
