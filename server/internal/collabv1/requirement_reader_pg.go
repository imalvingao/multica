package collabv1

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// PGRequirementReader loads authoritative requirement snapshots from
// collab.requirement for planning validation and read filtering. The reader is
// globally visible by ID (cross-tenant hiding happens in the service) and
// supports both pool reads and reads through the active planning transaction.
type PGRequirementReader struct {
	db PeopleDB
}

// NewPGRequirementReader creates a PostgreSQL-backed RequirementReader.
func NewPGRequirementReader(db PeopleDB) *PGRequirementReader {
	return &PGRequirementReader{db: bindTxDB(db)}
}

const requirementReaderSelect = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, state, archived_at`

func scanRequirementReaderRow(row rowScanner, want uuid.UUID) (RequirementInfo, *Error) {
	var (
		id, tenantID, scopeKind, ws, proj, scopeKey, state string
		rev                                                int64
		archivedAt                                         pgtype.Timestamptz
	)
	if err := row.Scan(&id, &tenantID, &scopeKind, &ws, &proj, &scopeKey, &rev, &state, &archivedAt); err != nil {
		return RequirementInfo{}, mapPeoplePGError(err, nil)
	}
	parsedID, err := parseScannedUUID(id)
	if err != nil || parsedID != want {
		return RequirementInfo{}, ErrInternal()
	}
	tid, err := parseScannedUUID(tenantID)
	if err != nil {
		return RequirementInfo{}, ErrInternal()
	}
	scope := Scope{
		Kind:        ScopeKind(scopeKind),
		TenantID:    tid.String(),
		WorkspaceID: ws,
		ProjectID:   proj,
	}
	if scope.Validate() != nil {
		return RequirementInfo{}, ErrInternal()
	}
	return RequirementInfo{
		ID:       parsedID,
		Scope:    scope,
		State:    state,
		Rev:      rev,
		Editable: !archivedAt.Valid,
	}, nil
}

// LoadRequirement reads one requirement outside a planning transaction.
func (r *PGRequirementReader) LoadRequirement(ctx context.Context, id uuid.UUID) (RequirementInfo, *Error) {
	if r == nil || r.db == nil {
		return RequirementInfo{}, ErrInternal()
	}
	row := r.db.QueryRow(ctx, `SELECT `+requirementReaderSelect+` FROM collab.requirement WHERE id = $1::uuid`, uuidArg(id))
	return scanRequirementReaderRow(row, id)
}

// LoadRequirementTx locks and reads one requirement through the active
// planning transaction so association validation shares the mutation snapshot
// and holds the row FOR SHARE until commit; a concurrent archive or ownership
// change must wait for the planning transaction to finish.
func (r *PGRequirementReader) LoadRequirementTx(ctx context.Context, q RequirementQueryer, id uuid.UUID) (RequirementInfo, *Error) {
	if r == nil || q == nil {
		return RequirementInfo{}, ErrInternal()
	}
	row := q.QueryRow(ctx, `SELECT `+requirementReaderSelect+` FROM collab.requirement WHERE id = $1::uuid FOR SHARE`, uuidArg(id))
	return scanRequirementReaderRow(row, id)
}
