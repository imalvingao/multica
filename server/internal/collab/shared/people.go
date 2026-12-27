package shared

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Table names for the v01 people organization slice.
const (
	TableOrg        = "org"
	TableOrgMember  = "org_member"
	TableBinding    = "binding"
	TableNomination = "nomination"
)

// PeopleTableNames returns the four people-organization table names created
// by migration v01.
func PeopleTableNames() []string {
	return []string{TableOrg, TableOrgMember, TableBinding, TableNomination}
}

// Lifecycle states shared by org and binding records. Business objects are
// archived, never physically deleted.
const (
	RecordStateActive   = "active"
	RecordStateArchived = "archived"
)

// Multi-assignee resolution modes configured on a binding or stage gate.
const (
	BindingModePrimary    = "primary"
	BindingModeAll        = "all"
	BindingModeAny        = "any"
	BindingModeSequential = "sequential"
)

// ValidBindingMode reports whether mode is a supported multi-assignee mode.
func ValidBindingMode(mode string) bool {
	switch mode {
	case BindingModePrimary, BindingModeAll, BindingModeAny, BindingModeSequential:
		return true
	}
	return false
}

// Org is a people organization (人员组织): a grouping of human users and roles
// bound to a tenant, workspace, or project scope. It is not a Multica project
// and grants no data access by itself.
type Org struct {
	RecordMeta
	Name  string `db:"name" json:"name"`
	State string `db:"state" json:"state"`
}

// Validate checks the org fields against the v01 schema constraints.
func (o Org) Validate() error {
	if err := o.RecordMeta.Validate(); err != nil {
		return err
	}
	name := strings.TrimSpace(o.Name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return fmt.Errorf("%w: org name must be 1-200 characters", ErrInvalidRecord)
	}
	if o.State != RecordStateActive && o.State != RecordStateArchived {
		return fmt.Errorf("%w: invalid org state %q", ErrInvalidRecord, o.State)
	}
	return nil
}

// OrgMember maps one human user to one role inside an org. A user may hold
// several roles and a role may have several users; at most one row per
// (org, role) may be primary, enforced by the partial unique index.
type OrgMember struct {
	RecordMeta
	OrgID     uuid.UUID `db:"org_id" json:"org_id"`
	UserID    uuid.UUID `db:"user_id" json:"user_id"`
	Role      string    `db:"role" json:"role"`
	Rank      int       `db:"rank" json:"rank"`
	IsPrimary bool      `db:"is_primary" json:"is_primary"`
}

// Validate checks the org member fields against the v01 schema constraints.
func (m OrgMember) Validate() error {
	if err := m.RecordMeta.Validate(); err != nil {
		return err
	}
	if m.OrgID == uuid.Nil {
		return fmt.Errorf("%w: org_id is required", ErrInvalidRecord)
	}
	if m.UserID == uuid.Nil {
		return fmt.Errorf("%w: user_id is required", ErrInvalidRecord)
	}
	if strings.TrimSpace(m.Role) == "" {
		return fmt.Errorf("%w: role is required", ErrInvalidRecord)
	}
	if m.Rank < 0 {
		return fmt.Errorf("%w: rank must be non-negative", ErrInvalidRecord)
	}
	return nil
}

// Binding maps a role at a scope to an org and a multi-assignee mode. Only
// one active binding may exist per (tenant, scope, role).
type Binding struct {
	RecordMeta
	OrgID uuid.UUID `db:"org_id" json:"org_id"`
	Role  string    `db:"role" json:"role"`
	Mode  string    `db:"mode" json:"mode"`
	State string    `db:"state" json:"state"`
}

// Validate checks the binding fields against the v01 schema constraints.
func (b Binding) Validate() error {
	if err := b.RecordMeta.Validate(); err != nil {
		return err
	}
	if b.OrgID == uuid.Nil {
		return fmt.Errorf("%w: org_id is required", ErrInvalidRecord)
	}
	if strings.TrimSpace(b.Role) == "" {
		return fmt.Errorf("%w: role is required", ErrInvalidRecord)
	}
	if !ValidBindingMode(b.Mode) {
		return fmt.Errorf("%w: invalid binding mode %q", ErrInvalidRecord, b.Mode)
	}
	if b.State != RecordStateActive && b.State != RecordStateArchived {
		return fmt.Errorf("%w: invalid binding state %q", ErrInvalidRecord, b.State)
	}
	return nil
}

// Nomination records a requirement-level explicit assignment of a role to a
// human user, taking precedence over scope bindings during resolution.
// Rows are soft-archived when removed so that the nomination revision history
// remains monotonic.
type Nomination struct {
	RecordMeta
	ReqID    uuid.UUID `db:"req_id" json:"req_id"`
	Role     string    `db:"role" json:"role"`
	UserID   uuid.UUID `db:"user_id" json:"user_id"`
	State    string    `db:"state" json:"state"`
	Position int       `db:"position" json:"position"`
}

// Validate checks the nomination fields against the v01 schema constraints.
func (n Nomination) Validate() error {
	if err := n.RecordMeta.Validate(); err != nil {
		return err
	}
	if n.ReqID == uuid.Nil {
		return fmt.Errorf("%w: req_id is required", ErrInvalidRecord)
	}
	if n.UserID == uuid.Nil {
		return fmt.Errorf("%w: user_id is required", ErrInvalidRecord)
	}
	if strings.TrimSpace(n.Role) == "" {
		return fmt.Errorf("%w: role is required", ErrInvalidRecord)
	}
	if n.State != RecordStateActive && n.State != RecordStateArchived {
		return fmt.Errorf("%w: invalid nomination state %q", ErrInvalidRecord, n.State)
	}
	if n.Position < 0 {
		return fmt.Errorf("%w: position must be non-negative", ErrInvalidRecord)
	}
	return nil
}
