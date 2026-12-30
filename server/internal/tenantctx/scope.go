package tenantctx

import (
	"context"

	"github.com/multica-ai/multica/server/internal/authz"
)

// Decision is the outcome of one scope check. When Allow is false, Status,
// Code and Message mirror the HTTP rejection emitted by the legacy middleware.
// An empty Code means the legacy path writes an error body without a code
// field; an empty Message means the path writes no body (client closed).
type Decision struct {
	Allow   bool
	Status  int
	Code    string
	Message string
}

// Allow is the decision returned when every scope check passes.
var Allow = Decision{Allow: true}

// Deny builds a rejecting decision.
func Deny(status int, code, message string) Decision {
	return Decision{Status: status, Code: code, Message: message}
}

// TokenState describes the outcome of the task-token lookup.
type TokenState int

const (
	// TokenActive means the task-token row was found and is not expired.
	TokenActive TokenState = iota
	// TokenNotFound covers unknown and expired task tokens: the lookup query
	// filters on expires_at > now(), so both yield no row.
	TokenNotFound
	// TokenLookupUnavailable covers database errors other than ErrNoRows.
	TokenLookupUnavailable
	// TokenRequestCanceled covers a lookup aborted by request cancellation.
	TokenRequestCanceled
)

// TokenFacts is everything the task-token auth stage reads. All fields are
// derived from server-side state, never from client-supplied headers.
type TokenFacts struct {
	State      TokenState
	Revoked    bool
	TokenEpoch int64
	// CurrentEpoch is the user's current authorization epoch. It only counts
	// when EpochFound is true; otherwise the default epoch applies, matching
	// the handler-side minting behavior.
	CurrentEpoch   int64
	EpochFound     bool
	EpochLookupErr bool
}

// WorkspaceFacts is everything the workspace tenant-context stage reads.
// TenantHint and TaskTenantBinding carry the header values as seen after the
// auth middleware ran: TenantHint is the client-supplied X-Tenant-ID hint and
// must match the workspace tenant; TaskTokenTenant is the server-stamped
// X-Task-Tenant-ID and must match the workspace tenant for task tokens.
type WorkspaceFacts struct {
	MemberFound        bool
	TenantContextFound bool
	WorkspaceTenantID  string
	TenantHint         string
	ActorSource        string
	TaskTenantBinding  string
	TenantStatus       string
	RestrictedGuest    bool
	MemberRole         string
	MembershipStatus   string
}

// ScopePort is the unified scope decision port. Callers feed it server-derived
// facts and receive a decision; it performs no I/O of its own.
type ScopePort interface {
	AuthorizeToken(ctx context.Context, mode Mode, facts TokenFacts) Decision
	AuthorizeWorkspace(ctx context.Context, mode Mode, facts WorkspaceFacts) Decision
}

// Adapter is the tenant-context implementation of ScopePort. It preserves the
// existing rejection codes, messages and check order, including epoch-based
// task-token revocation.
type Adapter struct{}

// NewAdapter returns the default tenant-context adapter.
func NewAdapter() *Adapter { return &Adapter{} }

var _ ScopePort = (*Adapter)(nil)

// AuthorizeToken evaluates the task-token auth stage.
//
// Legacy mode skips the user authorization epoch check, matching the original
// middleware. Dual and tenant modes require the token epoch to equal the
// user's current epoch; a missing epoch row means the default epoch, and an
// epoch lookup failure fails closed.
func (a *Adapter) AuthorizeToken(_ context.Context, mode Mode, f TokenFacts) Decision {
	switch f.State {
	case TokenLookupUnavailable:
		return Deny(503, "", "task token lookup unavailable")
	case TokenRequestCanceled:
		return Deny(499, "", "")
	case TokenNotFound:
		return Deny(401, "", "invalid token")
	}
	if f.Revoked {
		return Deny(401, "token_revoked", "token revoked")
	}
	if !mode.TenantChecksEnabled() {
		return Allow
	}
	current := authz.DefaultUserAuthzEpoch
	if f.EpochFound {
		current = f.CurrentEpoch
	}
	if f.EpochLookupErr || current != f.TokenEpoch {
		return Deny(401, "token_revoked", "token revoked")
	}
	return Allow
}

// AuthorizeWorkspace evaluates workspace membership and the tenant context
// checks that follow it.
//
// Legacy mode still rejects a missing workspace member but skips every tenant
// check: tenant hints, task-token tenant binding, tenant status, restricted
// guests and tenant membership status have no effect.
func (a *Adapter) AuthorizeWorkspace(_ context.Context, mode Mode, f WorkspaceFacts) Decision {
	if !f.MemberFound {
		return Deny(404, "", "workspace not found")
	}
	if !mode.TenantChecksEnabled() {
		return Allow
	}
	if !f.TenantContextFound {
		return Deny(404, "not_found", "workspace not found")
	}
	if f.TenantHint != "" && f.TenantHint != f.WorkspaceTenantID {
		return Deny(403, "forbidden", "tenant does not match workspace")
	}
	if f.ActorSource == "task_token" && f.TaskTenantBinding != "" && f.TaskTenantBinding != f.WorkspaceTenantID {
		return Deny(401, "token_revoked", "task token is bound to a different tenant")
	}
	switch f.TenantStatus {
	case "suspended":
		return Deny(403, "tenant_suspended", "tenant is suspended")
	case "active":
	default:
		return Deny(404, "not_found", "workspace not found")
	}
	if f.RestrictedGuest && f.MemberRole != "guest" {
		return Deny(404, "not_found", "workspace not found")
	}
	if f.ActorSource != "task_token" &&
		f.MembershipStatus != "active" &&
		!(f.RestrictedGuest && f.MemberRole == "guest") {
		return Deny(404, "not_found", "workspace not found")
	}
	return Allow
}
