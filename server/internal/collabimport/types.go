// Package collabimport implements the authorized legacy-data mapping, staged
// import, reverse reconciliation and reversible cutover described by
// ARCH-MUL-002 §3.2.
//
// The importer reuses the existing upstream tenant / workspace / project /
// user master data and the collab v01 tables. It never creates a second set of
// master-data tables and never writes upstream core tables. A missing
// authorized sample pauses the run without writing anything.
package collabimport

import (
	"time"

	"github.com/google/uuid"
)

const (
	SampleFormat        = "collab_import_v1"
	ManifestFormat      = "collab_import_authorization_v1"
	ReportFormat        = "collab_import_report_v1"
	StateProjectionName = "collab_import_state"
	EventSource         = "demand"
	EventSchemaVersion  = "v0.1"

	EventTypePlanned    = "collab.import.planned"
	EventTypeApplied    = "collab.import.applied"
	EventTypeReconciled = "collab.import.reconciled"
	EventTypeCutover    = "collab.import.cutover"
	EventTypeFallback   = "collab.import.fallback"
	EventTypeRolledBack = "collab.import.rolled_back"
	EventTypeBlocked    = "collab.import.blocked"
)

// Supported object kinds and import_map old_id prefixes.
const (
	KindTeam        = "team"
	KindMember      = "member"
	KindBinding     = "binding"
	KindRequirement = "requirement"
	KindNote        = "note"
	KindReview      = "review"
	KindBaseline    = "baseline"
	KindChange      = "change"
	KindEdge        = "edge"
	KindFile        = "file"
)

// Import stages follow ARCH-MUL-002 §3.2: organization -> people/roles ->
// bindings -> requirements/history -> edges and files.
const (
	StageOrg         = "org"
	StagePeopleRoles = "people_roles"
	StageBinding     = "binding"
	StageRequirement = "requirement_history"
	StageEdgesFiles  = "edges_files"
)

// Report and cutover statuses.
const (
	StatusPlanned         = "planned"
	StatusPaused          = "paused"
	StatusBlocked         = "blocked"
	StatusApplied         = "applied"
	StatusReconciled      = "reconciled"
	StatusReconcileFailed = "reconcile_failed"
	StatusWritesClosed    = "writes_closed"
	StatusSwitched        = "new_read"
	StatusFallbackOldRead = "fallback_old_read"
	StatusRolledBack      = "rolled_back"
)

const (
	CutoverOldRead    = "old_read"
	CutoverNewRead    = "new_read"
	CutoverFallback   = "fallback_old_read"
	CutoverRolledBack = "rolled_back"
)

// Pause reasons mean the run stopped before any write because mandatory
// authorized input is missing.
const (
	PauseMissingSample        = "missing_sample"
	PauseMissingManifest      = "missing_manifest"
	PauseMissingAuthorization = "missing_authorization"
)

// Quarantine reason codes.
const (
	QuarantineScopeAmbiguous    = "scope_ambiguous"
	QuarantineScopeUnmapped     = "scope_unmapped"
	QuarantineScopeConflict     = "scope_conflict"
	QuarantineUserAmbiguous     = "user_ambiguous"
	QuarantineUserUnmapped      = "user_unmapped"
	QuarantineUserNotFound      = "user_not_found"
	QuarantineUserNotMember     = "user_not_member"
	QuarantineRoleUnmapped      = "role_unmapped"
	QuarantineRoleInvalid       = "role_invalid"
	QuarantineParentUnmapped    = "parent_unmapped"
	QuarantineParentQuarantined = "parent_quarantined"
	QuarantineTemplateMissing   = "template_missing"
	QuarantineStateInvalid      = "state_invalid"
	QuarantineInvalidObject     = "invalid_object"
	QuarantineReferenceMissing  = "reference_missing"
	QuarantineScopeMismatch     = "scope_mismatch"
	QuarantineFileRejected      = "file_rejected"
)

// ---- source sample (collab_import_v1) ----

// Sample is the canonical authorized source sample. The production source
// format and sample are still pending upstream delivery; this canonical shape
// is the documented assumption used for mapping and replay in isolation.
type Sample struct {
	Format       string              `json:"format"`
	Source       string              `json:"source"`
	Teams        []SourceTeam        `json:"teams,omitempty"`
	Requirements []SourceRequirement `json:"requirements,omitempty"`
	Edges        []SourceEdge        `json:"edges,omitempty"`
	Files        []SourceFile        `json:"files,omitempty"`
}

type SourceScopeRef struct {
	Kind           string `json:"kind"`
	TenantOldID    string `json:"tenant_old_id,omitempty"`
	WorkspaceOldID string `json:"workspace_old_id,omitempty"`
	ProjectOldID   string `json:"project_old_id,omitempty"`
}

type SourceTeam struct {
	OldID    string          `json:"old_id"`
	Name     string          `json:"name"`
	ScopeRef *SourceScopeRef `json:"scope_ref,omitempty"`
	Members  []SourceMember  `json:"members,omitempty"`
	Bindings []SourceBinding `json:"bindings,omitempty"`
}

type SourceMember struct {
	OldID      string `json:"old_id"`
	UserRef    string `json:"user_ref"`
	LegacyRole string `json:"legacy_role"`
	Rank       int    `json:"rank,omitempty"`
	Primary    bool   `json:"primary,omitempty"`
}

type SourceBinding struct {
	OldID      string          `json:"old_id"`
	LegacyRole string          `json:"legacy_role"`
	Mode       string          `json:"mode,omitempty"`
	ScopeRef   *SourceScopeRef `json:"scope_ref,omitempty"`
}

type SourceRequirement struct {
	OldID      string           `json:"old_id"`
	ProjectRef string           `json:"project_ref"`
	Type       string           `json:"type"`
	Title      string           `json:"title"`
	Priority   string           `json:"priority,omitempty"`
	OwnerRef   string           `json:"owner_ref,omitempty"`
	State      string           `json:"state"`
	Values     map[string]any   `json:"values,omitempty"`
	Notes      []SourceNote     `json:"notes,omitempty"`
	Reviews    []SourceReview   `json:"reviews,omitempty"`
	Baselines  []SourceBaseline `json:"baselines,omitempty"`
	Changes    []SourceChange   `json:"changes,omitempty"`
}

type SourceNote struct {
	OldID     string `json:"old_id"`
	Kind      string `json:"kind,omitempty"`
	Body      string `json:"body"`
	AuthorRef string `json:"author_ref,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type SourceReview struct {
	OldID        string `json:"old_id"`
	Result       string `json:"result"`
	Opinion      string `json:"opinion"`
	ReviewerRef  string `json:"reviewer_ref"`
	ReviewerType string `json:"reviewer_type,omitempty"`
	At           string `json:"at,omitempty"`
}

type SourceBaseline struct {
	OldID          string         `json:"old_id"`
	No             int64          `json:"no"`
	State          string         `json:"state"`
	Title          string         `json:"title,omitempty"`
	Snapshot       map[string]any `json:"snapshot,omitempty"`
	Target         string         `json:"target"`
	Proof          map[string]any `json:"proof,omitempty"`
	ConfirmedByRef string         `json:"confirmed_by_ref,omitempty"`
	ConfirmedAt    string         `json:"confirmed_at,omitempty"`
}

type SourceChange struct {
	OldID           string         `json:"old_id"`
	FromBaselineRef string         `json:"from_baseline_ref"`
	ToBaselineRef   string         `json:"to_baseline_ref,omitempty"`
	Kind            string         `json:"kind,omitempty"`
	Reason          string         `json:"reason"`
	Delta           map[string]any `json:"delta,omitempty"`
	Impact          map[string]any `json:"impact,omitempty"`
	State           string         `json:"state"`
	DecidedByRef    string         `json:"decided_by_ref,omitempty"`
	DecidedAt       string         `json:"decided_at,omitempty"`
}

type SourceEdge struct {
	OldID    string          `json:"old_id"`
	SrcRef   string          `json:"src_ref"`
	DstRef   string          `json:"dst_ref"`
	Kind     string          `json:"kind"`
	ScopeRef *SourceScopeRef `json:"scope_ref,omitempty"`
}

type SourceFile struct {
	OldID          string `json:"old_id"`
	RequirementRef string `json:"requirement_ref"`
	NoteRef        string `json:"note_ref,omitempty"`
	Filename       string `json:"filename"`
	ContentType    string `json:"content_type"`
	SizeBytes      int    `json:"size_bytes,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	ContentBase64  string `json:"content_base64"`
}

// ---- authorization manifest (collab_import_authorization_v1) ----

// AuthorizationManifest is the authorized migration list and real target-ID
// mapping. approved_by/approved_at/authorization_ref/backup_ref are mandatory:
// the import must refuse to start (pause) without a recorded authorization and
// backup reference.
type AuthorizationManifest struct {
	Format           string            `json:"format"`
	Source           string            `json:"source"`
	Batch            string            `json:"batch"`
	ApprovedBy       string            `json:"approved_by"`
	ApprovedAt       string            `json:"approved_at"`
	AuthorizationRef string            `json:"authorization_ref"`
	BackupRef        string            `json:"backup_ref"`
	SampleSHA256     string            `json:"sample_sha256,omitempty"`
	OperatorUserID   string            `json:"operator_user_id"`
	Target           TargetMapping     `json:"target"`
	Users            []UserMapping     `json:"users,omitempty"`
	RoleMap          map[string]string `json:"role_map,omitempty"`
	Authorized       []ObjectRef       `json:"authorized"`
	Resolutions      []Resolution      `json:"resolutions,omitempty"`
}

type TargetMapping struct {
	TenantID           string             `json:"tenant_id"`
	DefaultTenantOldID string             `json:"default_tenant_old_id"`
	Workspaces         []WorkspaceMapping `json:"workspaces,omitempty"`
	Projects           []ProjectMapping   `json:"projects,omitempty"`
}

type WorkspaceMapping struct {
	OldID       string `json:"old_id"`
	WorkspaceID string `json:"workspace_id"`
}

type ProjectMapping struct {
	OldID          string `json:"old_id"`
	WorkspaceOldID string `json:"workspace_old_id"`
	ProjectID      string `json:"project_id"`
}

type UserMapping struct {
	OldID  string `json:"old_id"`
	UserID string `json:"user_id"`
}

type ObjectRef struct {
	Kind  string `json:"kind"`
	OldID string `json:"old_id"`
}

// Resolution is an administrator adjudication for a normally quarantined
// ambiguous/unmapped mapping. "map" supplies the chosen real ID; "exclude"
// removes the item from the authorized import set (no permission is granted).
type Resolution struct {
	Kind        string `json:"kind"`
	OldID       string `json:"old_id"`
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
}

// Inputs is the parsed and validated authorized sample pair.
type Inputs struct {
	Manifest       *AuthorizationManifest
	Sample         *Sample
	ManifestSHA256 string
	SampleSHA256   string
	Paused         bool
	PauseReason    string
	Blocking       []string
}

// ---- report ----

type KindCount struct {
	Kind                string `json:"kind"`
	SourceTotal         int    `json:"source_total"`
	AuthorizedTotal     int    `json:"authorized_total"`
	Success             int    `json:"success"`
	Existing            int    `json:"existing"`
	Created             int    `json:"created"`
	Quarantined         int    `json:"quarantined"`
	UnauthorizedSkipped int    `json:"unauthorized_skipped"`
	Excluded            int    `json:"excluded"`
}

type QuarantineItem struct {
	Kind   string `json:"kind"`
	OldID  string `json:"old_id"`
	Reason string `json:"reason"`
	Field  string `json:"field,omitempty"`
	Detail string `json:"detail,omitempty"`
	Stage  string `json:"stage,omitempty"`
}

type ExcludedItem struct {
	Kind  string `json:"kind"`
	OldID string `json:"old_id"`
}

type AuthDiff struct {
	ExpectedGrants    int      `json:"expected_grants"`
	ActualGrants      int      `json:"actual_grants"`
	Missing           []string `json:"missing"`
	Extra             []string `json:"extra"`
	MissingAuthorized []string `json:"missing_authorized,omitempty"`
	Diff              int      `json:"diff"`
	Passed            bool     `json:"passed"`
	Notes             []string `json:"notes,omitempty"`
}

type OrphanItem struct {
	Kind   string `json:"kind"`
	OldID  string `json:"old_id,omitempty"`
	NewID  string `json:"new_id,omitempty"`
	Reason string `json:"reason"`
}

type OrphanReport struct {
	Count int          `json:"count"`
	Items []OrphanItem `json:"items"`
}

type SampleDownloadItem struct {
	FileOldID    string `json:"file_old_id"`
	AttachmentID string `json:"attachment_id,omitempty"`
	Filename     string `json:"filename,omitempty"`
	SizeBytes    int    `json:"size_bytes,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Passed       bool   `json:"passed"`
	Reason       string `json:"reason,omitempty"`
}

type SampleDownloadReport struct {
	Checked int                  `json:"checked"`
	Passed  int                  `json:"passed"`
	Failed  int                  `json:"failed"`
	Items   []SampleDownloadItem `json:"items"`
}

type RerunReport struct {
	PriorRunFound bool `json:"prior_run_found"`
	Created       int  `json:"created"`
	Existing      int  `json:"existing"`
	NewOnRerun    int  `json:"new_on_rerun"`
	Passed        bool `json:"passed"`
}

type TenantPreflightReport struct {
	TenantID           string         `json:"tenant_id"`
	TargetIDsVerified  bool           `json:"target_ids_verified"`
	VerifiedUsers      int            `json:"verified_users"`
	PendingConflicts   int            `json:"pending_conflicts"`
	ConflictIDs        []string       `json:"conflict_ids,omitempty"`
	ConflictsByType    map[string]int `json:"conflicts_by_type,omitempty"`
	ReadyForTenantMode bool           `json:"ready_for_tenant_mode"`
	Issues             []string       `json:"issues,omitempty"`
}

type CutoverReport struct {
	State              string `json:"state"`
	WritesClosed       bool   `json:"writes_closed"`
	QueueFrozen        bool   `json:"queue_frozen"`
	ReadPath           string `json:"read_path"`
	NewWritesPreserved bool   `json:"new_writes_preserved,omitempty"`
	ReplayRequired     bool   `json:"replay_required,omitempty"`
}

type Checks struct {
	SourceAccounting      bool `json:"source_accounting"`
	AuthorizedSet         bool `json:"authorized_set"`
	NoPrivilegeEscalation bool `json:"no_privilege_escalation"`
	OrphanZero            bool `json:"orphan_zero"`
	SampleDownload        bool `json:"sample_download"`
	RerunZeroNew          bool `json:"rerun_zero_new"`
	QuarantineZero        bool `json:"quarantine_zero"`
	TenantPreflight       bool `json:"tenant_preflight"`
	DBConsistent          bool `json:"db_consistent"`
	Passed                bool `json:"passed"`
}

type DBWindow struct {
	AppliedAt   string              `json:"applied_at,omitempty"`
	RowsByKind  map[string]int      `json:"rows_by_kind,omitempty"`
	ImportedIDs map[string][]string `json:"imported_ids,omitempty"`
	EventIDs    []string            `json:"event_ids,omitempty"`
}

// Report is both the executable output and the stored reconciliation record.
type Report struct {
	Format              string                `json:"format"`
	GeneratedAt         string                `json:"generated_at"`
	BuildSHA            string                `json:"build_sha,omitempty"`
	Source              string                `json:"source,omitempty"`
	Batch               string                `json:"batch,omitempty"`
	RunID               string                `json:"run_id,omitempty"`
	OperatorUserID      string                `json:"operator_user_id,omitempty"`
	ManifestSHA256      string                `json:"manifest_sha256,omitempty"`
	SampleSHA256        string                `json:"sample_sha256,omitempty"`
	Status              string                `json:"status"`
	PauseReason         string                `json:"pause_reason,omitempty"`
	BlockingIssues      []string              `json:"blocking_issues,omitempty"`
	Counts              []KindCount           `json:"counts"`
	Totals              KindCount             `json:"totals"`
	Quarantined         []QuarantineItem      `json:"quarantined"`
	Excluded            []ExcludedItem        `json:"excluded,omitempty"`
	UnauthorizedSkipped []ObjectRef           `json:"unauthorized_skipped,omitempty"`
	Authorization       AuthDiff              `json:"authorization"`
	Orphans             OrphanReport          `json:"orphans"`
	SampleDownload      SampleDownloadReport  `json:"sample_download"`
	Rerun               RerunReport           `json:"rerun"`
	TenantPreflight     TenantPreflightReport `json:"tenant_preflight"`
	Cutover             CutoverReport         `json:"cutover"`
	Checks              Checks                `json:"checks"`
	DB                  DBWindow              `json:"db"`
	Notes               []string              `json:"notes,omitempty"`
}

// RunID derives the stable import run identifier from tenant, source, batch.
func RunID(tenantID, source, batch string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("collab-import/run/"+tenantID+"/"+source+"/"+batch)).String()
}

// ObjectID derives the stable new collab UUID from tenant, source, kind and
// legacy id. Display fields are never part of the identity.
func ObjectID(tenantID, source, kind, oldID string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("collab-import/object/"+tenantID+"/"+source+"/"+kind+"/"+oldID)).String()
}

func importOldKey(kind, oldID string) string {
	return kind + ":" + oldID
}

func parseTimeOrZero(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}
