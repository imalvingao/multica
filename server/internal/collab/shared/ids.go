package shared

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// ErrInvalidStableID marks malformed or missing stable IDs.
var ErrInvalidStableID = errors.New("invalid stable id")

// ObjectKind identifies collab domain objects covered by the stable ID and
// version-reference specification.
type ObjectKind string

const (
	ObjectTemplate    ObjectKind = "template"
	ObjectRequirement ObjectKind = "requirement"
	ObjectBaseline    ObjectKind = "baseline"
	ObjectEpic        ObjectKind = "epic"
	ObjectSolution    ObjectKind = "solution"
	ObjectStory       ObjectKind = "story"
	ObjectDocument    ObjectKind = "document"
	ObjectIssue       ObjectKind = "issue"
	ObjectRun         ObjectKind = "run"
	ObjectComment     ObjectKind = "comment"
	ObjectAttachment  ObjectKind = "attachment"
)

// ObjectOwner tells whether collab owns the object or only stores an upstream
// read-only reference.
type ObjectOwner string

const (
	OwnerCollab           ObjectOwner = "collab"
	OwnerUpstreamReadOnly ObjectOwner = "upstream_read_only"
)

// IDPolicy is the mutation rule for the object's stable ID field. Both values
// make the ID immutable; read-only upstream IDs also reject local writes.
type IDPolicy string

const (
	IDImmutable IDPolicy = "immutable"
	IDReadOnly  IDPolicy = "read_only"
)

// VersionRefMode describes how a version reference field is pinned.
type VersionRefMode string

const (
	// RefFixed pins a specific version/ID and never auto-replaces it.
	RefFixed VersionRefMode = "fixed"
	// RefCurrentPointer is an audited current pointer (for example a
	// requirement's current baseline); old versions stay append-only.
	RefCurrentPointer VersionRefMode = "current_pointer"
	// RefReadOnlySnapshot pins upstream version fields observed at reference time.
	RefReadOnlySnapshot VersionRefMode = "read_only_snapshot"
)

// VersionRefSpec declares a reference field that must keep a fixed version.
type VersionRefSpec struct {
	Field        string
	Target       ObjectKind
	Mode         VersionRefMode
	PinnedFields []string
	Rule         string
}

// ObjectSpec is the normative stable ID and version-reference specification
// for one object kind.
type ObjectSpec struct {
	Kind           ObjectKind
	Owner          ObjectOwner
	StableIDField  string
	StableIDPolicy IDPolicy
	VersionRefs    []VersionRefSpec
}

// StableIDIsImmutable reports whether the object's stable ID is guaranteed to
// stay fixed for the object's lifetime.
func (s ObjectSpec) StableIDIsImmutable() bool {
	return s.StableIDField != "" && (s.StableIDPolicy == IDImmutable || s.StableIDPolicy == IDReadOnly)
}

// VersionRefFor returns the version reference spec for field.
func (s ObjectSpec) VersionRefFor(field string) (VersionRefSpec, bool) {
	for _, ref := range s.VersionRefs {
		if ref.Field == field {
			return ref, true
		}
	}
	return VersionRefSpec{}, false
}

// ImmutableFieldSet returns the stable ID field plus every pinned field of
// fixed and read-only references. A current pointer itself can move, but its
// pinned version fields remain immutable once set.
func (s ObjectSpec) ImmutableFieldSet() map[string]bool {
	fields := make(map[string]bool)
	if s.StableIDField != "" {
		fields[s.StableIDField] = true
	}
	for _, ref := range s.VersionRefs {
		if ref.Mode == RefCurrentPointer {
			continue
		}
		if ref.Field != "" {
			fields[ref.Field] = true
		}
		for _, field := range ref.PinnedFields {
			fields[field] = true
		}
	}
	return fields
}

var objectSpecs = []ObjectSpec{
	{
		Kind:           ObjectTemplate,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{{
			Field:        "version",
			Target:       ObjectTemplate,
			Mode:         RefFixed,
			PinnedFields: []string{"template_id", "type", "version"},
			Rule:         "Requirements and gates pin the template version they were created with; config edits create a new version.",
		}},
	},
	{
		Kind:           ObjectRequirement,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{
			{
				Field:        "template_rev",
				Target:       ObjectTemplate,
				Mode:         RefFixed,
				PinnedFields: []string{"template_rev"},
				Rule:         "The requirement keeps the template version in force at creation.",
			},
			{
				Field:        "current_baseline",
				Target:       ObjectBaseline,
				Mode:         RefCurrentPointer,
				PinnedFields: []string{"baseline_id", "baseline_no", "baseline_snapshot"},
				Rule:         "Confirmed baselines are append-only; the current pointer moves only through an explicit audited baseline confirmation.",
			},
		},
	},
	{
		Kind:           ObjectBaseline,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{{
			Field:        "snapshot",
			Target:       ObjectBaseline,
			Mode:         RefFixed,
			PinnedFields: []string{"requirement_id", "no", "snapshot", "confirmed_by", "confirmed_at", "proof"},
			Rule:         "A confirmed baseline is immutable; changes create a new baseline version.",
		}},
	},
	{
		Kind:           ObjectEpic,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{{
			Field:        "baseline",
			Target:       ObjectBaseline,
			Mode:         RefFixed,
			PinnedFields: []string{"requirement_id", "baseline_id", "baseline_no"},
			Rule:         "An epic fixes the requirement baseline version when linked; newer baselines do not rewrite it.",
		}},
	},
	{
		Kind:           ObjectSolution,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{
			{
				Field:        "baseline",
				Target:       ObjectBaseline,
				Mode:         RefFixed,
				PinnedFields: []string{"requirement_id", "baseline_id", "baseline_no"},
				Rule:         "A solution version traces the requirement baseline it was designed against.",
			},
			{
				Field:        "version",
				Target:       ObjectSolution,
				Mode:         RefFixed,
				PinnedFields: []string{"solution_id", "epic_id", "no", "tag"},
				Rule:         "Solution version rows are immutable; switching the active version is an explicit audited action.",
			},
		},
	},
	{
		Kind:           ObjectStory,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{{
			Field:        "solution_refs",
			Target:       ObjectSolution,
			Mode:         RefFixed,
			PinnedFields: []string{"solution_id", "no", "tag"},
			Rule:         "Stories pin solution versions; a superseded reference stays fixed and is flagged stale.",
		}},
	},
	{
		Kind:           ObjectDocument,
		Owner:          OwnerCollab,
		StableIDField:  "id",
		StableIDPolicy: IDImmutable,
		VersionRefs: []VersionRefSpec{{
			Field:        "version_ref",
			Target:       ObjectDocument,
			Mode:         RefFixed,
			PinnedFields: []string{"document_id", "version", "file_ref"},
			Rule:         "A document reference pins a document version and file reference; revisions append new versions.",
		}},
	},
	{
		Kind:           ObjectIssue,
		Owner:          OwnerUpstreamReadOnly,
		StableIDField:  "issue_id",
		StableIDPolicy: IDReadOnly,
		VersionRefs: []VersionRefSpec{{
			Field:        "issue_ref",
			Target:       ObjectIssue,
			Mode:         RefReadOnlySnapshot,
			PinnedFields: []string{"issue_id", "issue_updated_at"},
			Rule:         "issue_id is an upstream Multica UUID stored read-only; ownership and workspace membership are re-checked in the transaction.",
		}},
	},
	{
		Kind:           ObjectRun,
		Owner:          OwnerUpstreamReadOnly,
		StableIDField:  "run_id",
		StableIDPolicy: IDReadOnly,
		VersionRefs: []VersionRefSpec{{
			Field:        "run_ref",
			Target:       ObjectRun,
			Mode:         RefReadOnlySnapshot,
			PinnedFields: []string{"run_id", "issue_id", "started_at"},
			Rule:         "run_id is an upstream Multica UUID stored read-only together with the observed issue and start snapshot.",
		}},
	},
	{
		Kind:           ObjectComment,
		Owner:          OwnerUpstreamReadOnly,
		StableIDField:  "comment_id",
		StableIDPolicy: IDReadOnly,
		VersionRefs: []VersionRefSpec{{
			Field:        "comment_ref",
			Target:       ObjectComment,
			Mode:         RefReadOnlySnapshot,
			PinnedFields: []string{"comment_id", "issue_id", "created_at"},
			Rule:         "comment_id is an upstream Multica UUID stored read-only with its issue and created_at snapshot.",
		}},
	},
	{
		Kind:           ObjectAttachment,
		Owner:          OwnerUpstreamReadOnly,
		StableIDField:  "attachment_id",
		StableIDPolicy: IDReadOnly,
		VersionRefs: []VersionRefSpec{{
			Field:        "attachment_ref",
			Target:       ObjectAttachment,
			Mode:         RefReadOnlySnapshot,
			PinnedFields: []string{"attachment_id", "file_ref", "checksum"},
			Rule:         "attachment_id is an upstream Multica UUID stored read-only with its immutable file_ref and checksum.",
		}},
	},
}

// AllObjectSpecs returns a copy of the normative object specifications.
func AllObjectSpecs() []ObjectSpec {
	specs := make([]ObjectSpec, len(objectSpecs))
	for i, spec := range objectSpecs {
		specs[i] = spec
		specs[i].VersionRefs = append([]VersionRefSpec(nil), spec.VersionRefs...)
	}
	return specs
}

// SpecFor returns the specification for kind.
func SpecFor(kind ObjectKind) (ObjectSpec, bool) {
	for _, spec := range objectSpecs {
		if spec.Kind == kind {
			spec.VersionRefs = append([]VersionRefSpec(nil), spec.VersionRefs...)
			return spec, true
		}
	}
	return ObjectSpec{}, false
}

// NewStableID allocates a new opaque stable object ID. Stable IDs are UUIDs,
// assigned once and never derived from display codes or editable fields.
func NewStableID() uuid.UUID {
	return uuid.New()
}

// ValidateStableID rejects a missing stable ID.
func ValidateStableID(id uuid.UUID) error {
	if id == uuid.Nil {
		return fmt.Errorf("%w: stable id must not be nil", ErrInvalidStableID)
	}
	return nil
}

// ParseStableID parses an externally supplied stable UUID.
func ParseStableID(raw string) (uuid.UUID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return uuid.Nil, fmt.Errorf("%w: stable id is required", ErrInvalidStableID)
	}
	id, err := uuid.Parse(trimmed)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("%w: %q is not a valid UUID", ErrInvalidStableID, raw)
	}
	return id, nil
}
