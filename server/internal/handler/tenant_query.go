package handler

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	tenantdb "github.com/multica-ai/multica/server/internal/tenantquery/tenantdb"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// T-16q query extension adapters.
//
// Tenant-aware reads are implemented in internal/tenantquery/queries.sql and
// generated into internal/tenantquery/tenantdb. Runtime handlers with a direct
// DB handle use the extension queries; handlers constructed with only
// *db.Queries (light unit tests) keep using the legacy queries. Both paths
// share the exact same authorization / redaction logic in the handlers, and the
// extension queries are the source of truth for the tenant-aware agent set.

func (h *Handler) tenantQueries() *tenantdb.Queries {
	if h.DB == nil {
		return nil
	}
	return tenantdb.New(h.DB)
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
	if q := h.tenantQueries(); q != nil {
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
	if q := h.tenantQueries(); q != nil {
		rows, err := q.ListAllAgentsForWorkspace(ctx, workspaceID)
		return convertTenantAgents(rows), err
	}
	return h.Queries.ListAllAgentsForWorkspace(ctx, workspaceID)
}

func (h *Handler) listAllAgentsAnyKindForWorkspaceIn(ctx context.Context, workspaceID pgtype.UUID) ([]db.Agent, error) {
	if q := h.tenantQueries(); q != nil {
		rows, err := q.ListAllAgentsAnyKind(ctx, workspaceID)
		return convertTenantAgents(rows), err
	}
	return h.Queries.ListAllAgentsAnyKind(ctx, workspaceID)
}

func (h *Handler) getAgentForWorkspaceIn(ctx context.Context, agentID, workspaceID pgtype.UUID) (db.Agent, error) {
	if q := h.tenantQueries(); q != nil {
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
	if q := h.tenantQueries(); q != nil {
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
	if q := h.tenantQueries(); q != nil {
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
	if q := h.tenantQueries(); q != nil {
		rows, err := q.ListWorkspaceAgentTaskSnapshot(ctx, workspaceID)
		return convertTenantTaskQueueRows(rows), err
	}
	return h.Queries.ListWorkspaceAgentTaskSnapshot(ctx, workspaceID)
}

type workingAgentQueryRow struct {
	ID               pgtype.UUID
	Name             string
	AvatarURL        pgtype.Text
	RunningTaskCount int32
	IssueIDs         []pgtype.UUID
}

func (h *Handler) listWorkspaceWorkingAgentsIn(ctx context.Context, arg db.ListWorkspaceWorkingAgentsParams) ([]workingAgentQueryRow, error) {
	if h.DB == nil {
		rows, err := dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessWorkingAgents, dbreader.EventualConsistency,
			func(ctx context.Context, q *db.Queries) ([]db.ListWorkspaceWorkingAgentsRow, error) {
				return q.ListWorkspaceWorkingAgents(ctx, arg)
			})
		if err != nil {
			return nil, err
		}
		out := make([]workingAgentQueryRow, len(rows))
		for i, row := range rows {
			out[i] = workingAgentQueryRow{ID: row.ID, Name: row.Name, AvatarURL: row.AvatarUrl, RunningTaskCount: row.RunningTaskCount, IssueIDs: row.IssueIds}
		}
		return out, nil
	}

	extArg := tenantdb.ListWorkspaceWorkingAgentsParams{
		WorkspaceID: arg.WorkspaceID, WorkType: arg.WorkType, MineRelation: arg.MineRelation,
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
