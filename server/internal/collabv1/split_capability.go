package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// SplitWorkspaceConfigSettingKey is the workspace.settings JSONB key holding
// the split.v1 workspace defaults and dispatch exclusions:
//
//	{"default_agents":{"epic":"<uuid>","story":"<uuid>","issue":"<uuid>"},
//	 "default_profiles":{"epic":"<profile_id>","story":"<profile_id>","issue":"<profile_id>"},
//	 "bindings":{"epic":{"<profile_id>":"<agent_uuid>"}},
//	 "banned_agents":["<uuid>"],
//	 "banned_groups":["<uuid>"]}
//
// The value is optional; a missing key means no workspace defaults and no
// exclusions. Malformed values fail closed instead of silently widening the
// candidate directory.
const SplitWorkspaceConfigSettingKey = "split_config"

// SplitWorkspaceConfig is the workspace-scoped split Agent configuration.
type SplitWorkspaceConfig struct {
	// DefaultAgents maps a layer kind (epic, story, issue) to a workspace
	// default Agent id. Explicit step selection wins, then the template split
	// policy, then this workspace default, then manual prefill.
	DefaultAgents map[string]string
	// DefaultProfiles maps a layer kind (epic, story, issue) to the external
	// model profile selected by default for that step. Explicit request
	// selection wins; a missing default leaves the choice to a human.
	DefaultProfiles map[string]string
	// Bindings maps layer kind -> profile id -> Agent id for external
	// execution. Explicit step bindings win over policy agents and
	// default_agents; only an absent value continues the fallback search.
	Bindings map[string]map[string]string
	// BannedAgents and BannedGroups exclude Agents from split generation.
	// Every group containing a banned Agent is excluded as a whole.
	BannedAgents []string
	BannedGroups []string
}

// Clone returns a defensive copy of the configuration.
func (c SplitWorkspaceConfig) Clone() SplitWorkspaceConfig {
	out := SplitWorkspaceConfig{
		DefaultAgents:   map[string]string{},
		DefaultProfiles: map[string]string{},
		Bindings:        map[string]map[string]string{},
		BannedAgents:    append([]string{}, c.BannedAgents...),
		BannedGroups:    append([]string{}, c.BannedGroups...),
	}
	for k, v := range c.DefaultAgents {
		out.DefaultAgents[k] = v
	}
	for k, v := range c.DefaultProfiles {
		out.DefaultProfiles[k] = v
	}
	for step, byProfile := range c.Bindings {
		if byProfile == nil {
			continue
		}
		copied := make(map[string]string, len(byProfile))
		for profileID, agentID := range byProfile {
			copied[profileID] = agentID
		}
		out.Bindings[step] = copied
	}
	return out
}

// SplitWorkspaceConfigReader reads the workspace-level split configuration.
type SplitWorkspaceConfigReader interface {
	LoadSplitWorkspaceConfig(ctx context.Context, tenantID, workspaceID string) (SplitWorkspaceConfig, *Error)
}

type splitWorkspaceConfigJSON struct {
	DefaultAgents   map[string]string            `json:"default_agents"`
	DefaultProfiles map[string]string            `json:"default_profiles"`
	Bindings        map[string]map[string]string `json:"bindings"`
	BannedAgents    []string                     `json:"banned_agents"`
	BannedGroups    []string                     `json:"banned_groups"`
}

// DecodeSplitWorkspaceConfig strictly decodes a workspace.settings split_config
// object. Unknown fields and malformed identifiers fail closed.
func DecodeSplitWorkspaceConfig(raw []byte) (SplitWorkspaceConfig, *Error) {
	out := emptySplitWorkspaceConfig()
	if len(strings.TrimSpace(string(raw))) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return out, nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var parsed splitWorkspaceConfigJSON
	if err := dec.Decode(&parsed); err != nil {
		return SplitWorkspaceConfig{}, ErrInternal()
	}
	for kind, agentID := range parsed.DefaultAgents {
		switch kind {
		case SplitKindEpic, SplitKindStory, SplitKindIssue:
		default:
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		if !ValidUUID(agentID) {
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		out.DefaultAgents[kind] = agentID
	}
	for kind, profileID := range parsed.DefaultProfiles {
		switch kind {
		case SplitKindEpic, SplitKindStory, SplitKindIssue:
		default:
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		if !validSplitProfileID(profileID) {
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		out.DefaultProfiles[kind] = profileID
	}
	for step, byProfile := range parsed.Bindings {
		switch step {
		case SplitKindEpic, SplitKindStory, SplitKindIssue:
		default:
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		if byProfile == nil {
			return SplitWorkspaceConfig{}, ErrInternal()
		}
		copied := make(map[string]string, len(byProfile))
		for profileID, agentID := range byProfile {
			if !validSplitProfileID(profileID) || !ValidUUID(agentID) {
				return SplitWorkspaceConfig{}, ErrInternal()
			}
			copied[profileID] = agentID
		}
		out.Bindings[step] = copied
	}
	for _, list := range [][]string{parsed.BannedAgents, parsed.BannedGroups} {
		for _, id := range list {
			if !ValidUUID(id) {
				return SplitWorkspaceConfig{}, ErrInternal()
			}
		}
	}
	out.BannedAgents = append([]string{}, parsed.BannedAgents...)
	out.BannedGroups = append([]string{}, parsed.BannedGroups...)
	return out, nil
}

func emptySplitWorkspaceConfig() SplitWorkspaceConfig {
	return SplitWorkspaceConfig{
		DefaultAgents:   map[string]string{},
		DefaultProfiles: map[string]string{},
		Bindings:        map[string]map[string]string{},
	}
}

// validSplitProfileID bounds an external model profile identifier.
func validSplitProfileID(id string) bool {
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

// PGSplitWorkspaceConfigReader reads workspace.settings->split_config.
type PGSplitWorkspaceConfigReader struct {
	db PGExecutor
}

func NewPGSplitWorkspaceConfigReader(db PGExecutor) *PGSplitWorkspaceConfigReader {
	return &PGSplitWorkspaceConfigReader{db: bindTxDB(db)}
}

func (r *PGSplitWorkspaceConfigReader) LoadSplitWorkspaceConfig(ctx context.Context, tenantID, workspaceID string) (SplitWorkspaceConfig, *Error) {
	empty := emptySplitWorkspaceConfig()
	if r == nil || r.db == nil || !ValidUUID(tenantID) || !ValidUUID(workspaceID) {
		return empty, nil
	}
	var raw []byte
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(settings -> $3, '{}'::jsonb)
		FROM workspace
		WHERE id = $1::uuid AND tenant_id = $2::uuid
	`, workspaceID, tenantID, SplitWorkspaceConfigSettingKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, nil
	}
	if err != nil {
		return SplitWorkspaceConfig{}, ErrInternal()
	}
	return DecodeSplitWorkspaceConfig(raw)
}

// MemorySplitWorkspaceConfigReader is a concurrency-safe in-memory config
// reader for tests and the contract harness.
type MemorySplitWorkspaceConfigReader struct {
	mu      sync.RWMutex
	configs map[string]SplitWorkspaceConfig
}

func NewMemorySplitWorkspaceConfigReader() *MemorySplitWorkspaceConfigReader {
	return &MemorySplitWorkspaceConfigReader{configs: map[string]SplitWorkspaceConfig{}}
}

func splitWorkspaceConfigKey(tenantID, workspaceID string) string {
	return tenantID + "\x00" + workspaceID
}

// SetConfig seeds or replaces the configuration for one workspace.
func (r *MemorySplitWorkspaceConfigReader) SetConfig(tenantID, workspaceID string, cfg SplitWorkspaceConfig) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.configs[splitWorkspaceConfigKey(tenantID, workspaceID)] = cfg.Clone()
	r.mu.Unlock()
}

func (r *MemorySplitWorkspaceConfigReader) LoadSplitWorkspaceConfig(_ context.Context, tenantID, workspaceID string) (SplitWorkspaceConfig, *Error) {
	empty := emptySplitWorkspaceConfig()
	if r == nil {
		return empty, nil
	}
	r.mu.RLock()
	cfg, ok := r.configs[splitWorkspaceConfigKey(tenantID, workspaceID)]
	r.mu.RUnlock()
	if !ok {
		return empty, nil
	}
	return cfg.Clone(), nil
}

// runtimeMetadataHasCapability reports whether stored runtime metadata
// advertised capability at registration. Absence fails closed.
func runtimeMetadataHasCapability(metadata []byte, capability string) bool {
	if len(metadata) == 0 {
		return false
	}
	var m struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(metadata, &m); err != nil {
		return false
	}
	for _, c := range m.Capabilities {
		if c == capability {
			return true
		}
	}
	return false
}

// PGSplitAgentCapabilityChecker resolves restricted-task capability from the
// Agent's current runtime row. An Agent without an active lifecycle, archived,
// without a runtime, or on a runtime whose registration metadata does not
// advertise split-restricted-v1 is not eligible. Query errors fail closed.
type PGSplitAgentCapabilityChecker struct {
	db PGExecutor
}

func NewPGSplitAgentCapabilityChecker(db PGExecutor) *PGSplitAgentCapabilityChecker {
	return &PGSplitAgentCapabilityChecker{db: bindTxDB(db)}
}

func (c *PGSplitAgentCapabilityChecker) SupportsRestrictedTask(ctx context.Context, agent SplitAgentCandidate) (bool, *Error) {
	if c == nil || c.db == nil || !ValidUUID(agent.ID) || !ValidUUID(agent.TenantID) {
		return false, nil
	}
	var archived bool
	var lifecycle string
	var runtimePresent bool
	var metadata []byte
	err := c.db.QueryRow(ctx, `
		SELECT a.archived_at IS NOT NULL,
		       COALESCE(a.lifecycle_status, 'active'),
		       r.id IS NOT NULL,
		       COALESCE(r.metadata, '{}'::jsonb)
		FROM agent a
		LEFT JOIN agent_runtime r ON r.id = a.runtime_id
		WHERE a.id = $1::uuid
		  AND a.tenant_id = $2::uuid
	`, agent.ID, agent.TenantID).Scan(&archived, &lifecycle, &runtimePresent, &metadata)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, ErrInternal()
	}
	if archived || lifecycle != "active" || !runtimePresent {
		return false, nil
	}
	return runtimeMetadataHasCapability(metadata, protocol.DaemonCapabilitySplitRestrictedV1), nil
}

// MemorySplitAgentCapabilityChecker is a test capability checker. Agents not
// present in the map are not capable.
type MemorySplitAgentCapabilityChecker struct {
	mu    sync.RWMutex
	allow map[string]bool
}

func NewMemorySplitAgentCapabilityChecker() *MemorySplitAgentCapabilityChecker {
	return &MemorySplitAgentCapabilityChecker{allow: map[string]bool{}}
}

func (c *MemorySplitAgentCapabilityChecker) SetCapability(agentID string, capable bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.allow[agentID] = capable
	c.mu.Unlock()
}

func (c *MemorySplitAgentCapabilityChecker) SupportsRestrictedTask(_ context.Context, agent SplitAgentCandidate) (bool, *Error) {
	if c == nil {
		return false, nil
	}
	c.mu.RLock()
	ok := c.allow[agent.ID]
	c.mu.RUnlock()
	return ok, nil
}

// SplitClaimInput is the trusted identity of a claimed split candidate task.
// BatchID/Step/Attempt identify the associated attempt; the batch row is the
// authoritative source of the source object, initiator and scope.
type SplitClaimInput struct {
	TenantID    string
	WorkspaceID string
	ProjectID   string
	ScopeKind   string
	ScopeKey    string
	BatchID     string
	Step        string
	Attempt     int
	AgentID     string
	InitiatorID string
}

// SplitClaimSourceAuthorizer revalidates the current source read permission
// and step permission for a claim. SplitGuard implements it through the B7
// resolver and authorization path.
type SplitClaimSourceAuthorizer interface {
	AuthorizeClaimSource(ctx context.Context, ident Identity, sourceKind, sourceID, step string) *Error
}

// SplitClaimGuard revalidates the associated batch, current source/step
// permissions, Agent eligibility, workspace configuration and initiator
// membership right before a split candidate run is dispatched. It is the
// claim-time half of the "revocation blocks the run" requirement.
type SplitClaimGuard struct {
	Directory    SplitAgentDirectory
	Capability   SplitAgentCapabilityChecker
	Config       SplitWorkspaceConfigReader
	Source       SplitClaimSourceAuthorizer
	BannedAgents []string
	BannedGroups []string
	DB           PGExecutor
}

// loadClaimBatch loads the trusted source, actor and scope from the batch row.
// The task context only supplies identifiers; any mismatch with the batch is
// denied rather than trusted.
func (g *SplitClaimGuard) loadClaimBatch(ctx context.Context, in SplitClaimInput) (splitClaimBatch, *Error) {
	if g == nil || g.DB == nil {
		return splitClaimBatch{}, ErrInternal()
	}
	var (
		scopeKind, workspaceID, projectID, scopeKey, actor, sourceKind, sourceID string
	)
	err := g.DB.QueryRow(ctx, `
		SELECT scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
		       scope_key::text, actor::text, source_kind, source_id::text
		FROM collab.split_batch
		WHERE id = $1::uuid AND tenant_id = $2::uuid
	`, in.BatchID, in.TenantID).Scan(&scopeKind, &workspaceID, &projectID, &scopeKey, &actor, &sourceKind, &sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return splitClaimBatch{}, ErrDenied("split batch is not available for this claim")
	}
	if err != nil {
		return splitClaimBatch{}, ErrInternal()
	}
	scope := Scope{Kind: ScopeKind(scopeKind), TenantID: in.TenantID, WorkspaceID: workspaceID, ProjectID: projectID}
	if scope.Validate() != nil || scope.ScopeKey() != scopeKey {
		return splitClaimBatch{}, ErrInternal()
	}
	if in.ScopeKind != string(scope.Kind) || in.ScopeKey != scope.ScopeKey() || in.ProjectID != scope.ProjectID {
		return splitClaimBatch{}, ErrDenied("split claim scope does not match its batch")
	}
	if scope.Kind != ScopeKindTenant && in.WorkspaceID != scope.WorkspaceID {
		return splitClaimBatch{}, ErrDenied("split claim workspace does not match its batch")
	}
	if scope.Kind == ScopeKindTenant && in.WorkspaceID == "" {
		return splitClaimBatch{}, ErrInvalidField("workspace_id", "split claim workspace is required")
	}
	if !ValidUUID(actor) {
		return splitClaimBatch{}, ErrInternal()
	}
	if in.InitiatorID != "" && in.InitiatorID != actor {
		return splitClaimBatch{}, ErrDenied("split initiator does not match the batch actor")
	}
	if sourceKind != SplitSourceRequirement && sourceKind != SplitSourceEpic && sourceKind != SplitSourceStory {
		return splitClaimBatch{}, ErrInternal()
	}
	if !ValidUUID(sourceID) {
		return splitClaimBatch{}, ErrInternal()
	}
	return splitClaimBatch{Scope: scope, Actor: actor, SourceKind: sourceKind, SourceID: sourceID}, nil
}

type splitClaimBatch struct {
	Scope      Scope
	Actor      string
	SourceKind string
	SourceID   string
}

// AuthorizeClaim returns nil only when the associated batch still authorizes
// the initiator to read the current source and perform the step, the Agent is
// still an eligible restricted-task candidate for the batch scope, and the
// initiator is still an active workspace member.
func (g *SplitClaimGuard) AuthorizeClaim(ctx context.Context, in SplitClaimInput) *Error {
	if g == nil || g.Directory == nil || g.DB == nil {
		return ErrInternal()
	}
	if !ValidUUID(in.TenantID) || !ValidUUID(in.WorkspaceID) || !ValidUUID(in.AgentID) ||
		!ValidUUID(in.InitiatorID) || !ValidUUID(in.BatchID) || in.Attempt < 1 || !validSplitKind(in.Step) {
		return ErrInvalidField("agent_id", "split claim identity is invalid")
	}
	batch, batchErr := g.loadClaimBatch(ctx, in)
	if batchErr != nil {
		return batchErr
	}
	// The batch actor is the trusted human initiator. Re-check the current
	// source read permission and the target step permission through B7 before
	// any candidate input can leave the server.
	if g.Source == nil {
		return ErrInternal()
	}
	ident := Identity{
		TenantID:        batch.Scope.TenantID,
		UserID:          batch.Actor,
		EffectiveUserID: batch.Actor,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
	}
	if err := g.Source.AuthorizeClaimSource(ctx, ident, batch.SourceKind, batch.SourceID, in.Step); err != nil {
		return err
	}
	workspaceID := batch.Scope.WorkspaceID
	if workspaceID == "" {
		workspaceID = in.WorkspaceID
	}
	projectID := ""
	if batch.Scope.Kind == ScopeKindProject {
		projectID = batch.Scope.ProjectID
	}
	candidates, dirErr := g.Directory.ListSplitAgents(ctx, batch.Scope.TenantID, workspaceID)
	if dirErr != nil {
		return dirErr
	}
	cfg := emptySplitWorkspaceConfig()
	if g.Config != nil {
		loaded, cfgErr := g.Config.LoadSplitWorkspaceConfig(ctx, batch.Scope.TenantID, workspaceID)
		if cfgErr != nil {
			return cfgErr
		}
		cfg = loaded
	}
	eligible, err := FilterSplitAgents(ctx, candidates, SplitDirectoryFilter{
		TenantID:       batch.Scope.TenantID,
		WorkspaceID:    workspaceID,
		ViewerID:       batch.Actor,
		ProjectID:      projectID,
		BannedAgentIDs: append(append([]string{}, g.BannedAgents...), cfg.BannedAgents...),
		BannedGroupIDs: append(append([]string{}, g.BannedGroups...), cfg.BannedGroups...),
	}, g.Capability)
	if err != nil {
		return err
	}
	if _, ok := FindSplitAgent(eligible, in.AgentID); !ok {
		return newError(http.StatusForbidden, CodeRoleForbidden, "selected agent is no longer eligible for restricted split tasks", "agent_id")
	}
	var memberExists bool
	if qerr := g.DB.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM member
			WHERE workspace_id = $1::uuid
			  AND user_id = $2::uuid
			  AND role IN ('owner', 'admin', 'member')
		)
	`, workspaceID, batch.Actor).Scan(&memberExists); qerr != nil {
		return ErrInternal()
	}
	if !memberExists {
		return ErrDenied("split initiator is no longer an active workspace member")
	}
	return nil
}

// NewPGSplitClaimGuard builds the production PostgreSQL-backed claim guard.
// It wires the B7 resolver and authorizer so claim-time source and step
// permissions use the same path as split writes.
func NewPGSplitClaimGuard(db PGExecutor, tx PGTxBeginner, authz *Authorizer) *SplitClaimGuard {
	directory := NewPGSplitAgentDirectory(db)
	capability := NewPGSplitAgentCapabilityChecker(db)
	config := NewPGSplitWorkspaceConfigReader(db)
	resolver := &SplitEligibilityResolver{
		Requirements: NewPGRequirementStoreWithTx(db, tx),
		Templates:    NewPGTemplateStoreWithTx(db, tx),
		Reviews:      NewPGReviewStore(db),
		Baselines:    NewPGBaselineStoreWithTx(db, tx),
		Handovers:    NewPGHandoverStoreWithTx(db, tx),
		Epics:        NewPGEpicStoreWithTx(db, tx),
		Stories:      NewPGStoryStoreWithTx(db, tx),
		Solutions:    NewPGSolutionStoreWithTx(db, tx),
		Policies:     NewPGSplitPolicyReader(db),
	}
	if authz == nil {
		authz = &Authorizer{
			Directory:    NewPGDirectory(db),
			Policies:     NewPGPolicyStore(db),
			Audit:        NewDBAuditSink(db),
			TenantModeOn: true,
		}
	}
	return &SplitClaimGuard{
		Directory:  directory,
		Capability: capability,
		Config:     config,
		Source: &SplitGuard{
			Authz:      authz,
			Resolver:   resolver,
			Directory:  directory,
			Capability: capability,
			Config:     config,
		},
		DB: db,
	}
}
