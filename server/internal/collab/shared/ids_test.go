package shared

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestAllObjectSpecsCoverRequiredKinds(t *testing.T) {
	specs := AllObjectSpecs()
	required := []ObjectKind{
		ObjectTemplate, ObjectRequirement, ObjectBaseline, ObjectEpic, ObjectSolution, ObjectStory,
		ObjectDocument, ObjectIssue, ObjectRun, ObjectComment, ObjectAttachment, ObjectNote, ObjectEvidence,
	}
	byKind := map[ObjectKind]ObjectSpec{}
	for _, spec := range specs {
		if _, exists := byKind[spec.Kind]; exists {
			t.Errorf("duplicate spec for kind %q", spec.Kind)
		}
		byKind[spec.Kind] = spec

		if spec.StableIDField == "" {
			t.Errorf("%s: missing stable ID field", spec.Kind)
		}
		if !spec.StableIDIsImmutable() {
			t.Errorf("%s: stable ID must be immutable/read-only", spec.Kind)
		}
		if spec.Owner != OwnerCollab && spec.Owner != OwnerUpstreamReadOnly {
			t.Errorf("%s: unknown owner %q", spec.Kind, spec.Owner)
		}
		switch spec.Owner {
		case OwnerCollab:
			if spec.StableIDPolicy != IDImmutable {
				t.Errorf("%s: collab-owned stable ID policy = %q, want immutable", spec.Kind, spec.StableIDPolicy)
			}
		case OwnerUpstreamReadOnly:
			if spec.StableIDPolicy != IDReadOnly {
				t.Errorf("%s: upstream stable ID policy = %q, want read_only", spec.Kind, spec.StableIDPolicy)
			}
		}
		if len(spec.VersionRefs) == 0 {
			t.Errorf("%s: must declare at least one version reference", spec.Kind)
		}
		seenFields := map[string]bool{}
		for _, ref := range spec.VersionRefs {
			if ref.Field == "" || ref.Rule == "" {
				t.Errorf("%s: version ref must have field and rule: %+v", spec.Kind, ref)
			}
			if seenFields[ref.Field] {
				t.Errorf("%s: duplicate version ref field %q", spec.Kind, ref.Field)
			}
			seenFields[ref.Field] = true
			switch ref.Mode {
			case RefFixed, RefCurrentPointer, RefReadOnlySnapshot:
			default:
				t.Errorf("%s.%s: unknown version ref mode %q", spec.Kind, ref.Field, ref.Mode)
			}
			if ref.Mode == RefReadOnlySnapshot && spec.Owner != OwnerUpstreamReadOnly {
				t.Errorf("%s.%s: read-only snapshot only applies to upstream objects", spec.Kind, ref.Field)
			}
			if len(ref.PinnedFields) == 0 {
				t.Errorf("%s.%s: pinned fields must not be empty", spec.Kind, ref.Field)
			}
			for _, field := range ref.PinnedFields {
				if field == "" {
					t.Errorf("%s.%s: empty pinned field", spec.Kind, ref.Field)
				}
			}
		}
	}
	for _, kind := range required {
		if _, ok := byKind[kind]; !ok {
			t.Errorf("missing required object kind %q", kind)
		}
	}
	// Every declared target must resolve to a known spec, except the explicit
	// polymorphic collab-object target used by notes and evidence.
	for _, spec := range specs {
		for _, ref := range spec.VersionRefs {
			if ref.Target == ObjectCollabObject {
				continue
			}
			if _, ok := byKind[ref.Target]; !ok {
				t.Errorf("%s.%s: target kind %q has no spec", spec.Kind, ref.Field, ref.Target)
			}
		}
	}
}

func TestObjectSpecVersionReferences(t *testing.T) {
	tests := []struct {
		kind       ObjectKind
		field      string
		target     ObjectKind
		mode       VersionRefMode
		mustPin    []string
		stableID   string
		readOnlyID bool
	}{
		{ObjectRequirement, "template_rev", ObjectTemplate, RefFixed, []string{"template_rev"}, "id", false},
		{ObjectRequirement, "current_baseline", ObjectBaseline, RefCurrentPointer, []string{"baseline_id", "baseline_no", "baseline_snapshot"}, "id", false},
		{ObjectEpic, "baseline", ObjectBaseline, RefFixed, []string{"baseline_id", "baseline_no", "requirement_id"}, "id", false},
		{ObjectSolution, "baseline", ObjectBaseline, RefFixed, []string{"baseline_id", "baseline_no", "requirement_id"}, "id", false},
		{ObjectSolution, "version", ObjectSolution, RefFixed, []string{"solution_id", "no", "tag"}, "id", false},
		{ObjectStory, "solution_refs", ObjectSolution, RefFixed, []string{"solution_id", "no", "tag"}, "id", false},
		{ObjectDocument, "version_ref", ObjectDocument, RefFixed, []string{"document_id", "version", "file_ref"}, "id", false},
		{ObjectIssue, "issue_ref", ObjectIssue, RefReadOnlySnapshot, []string{"issue_id", "issue_updated_at"}, "issue_id", true},
		{ObjectRun, "run_ref", ObjectRun, RefReadOnlySnapshot, []string{"run_id", "issue_id", "started_at"}, "run_id", true},
		{ObjectComment, "comment_ref", ObjectComment, RefReadOnlySnapshot, []string{"comment_id", "issue_id", "created_at"}, "comment_id", true},
		{ObjectAttachment, "attachment_ref", ObjectAttachment, RefReadOnlySnapshot, []string{"attachment_id", "file_ref", "checksum"}, "attachment_id", true},
		{ObjectNote, "owner_ref", ObjectCollabObject, RefFixed, []string{"owner_kind", "owner_id", "owner_version"}, "id", false},
		{ObjectEvidence, "evidence_ref", ObjectCollabObject, RefFixed, []string{"owner_kind", "owner_id", "owner_version", "file_ref", "checksum"}, "id", false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind)+"."+tt.field, func(t *testing.T) {
			spec, ok := SpecFor(tt.kind)
			if !ok {
				t.Fatalf("SpecFor(%q) not found", tt.kind)
			}
			if spec.StableIDField != tt.stableID {
				t.Errorf("StableIDField = %q, want %q", spec.StableIDField, tt.stableID)
			}
			if tt.readOnlyID && spec.Owner != OwnerUpstreamReadOnly {
				t.Errorf("owner = %q, want %q", spec.Owner, OwnerUpstreamReadOnly)
			}
			ref, ok := spec.VersionRefFor(tt.field)
			if !ok {
				t.Fatalf("VersionRefFor(%q) not found", tt.field)
			}
			if ref.Target != tt.target {
				t.Errorf("Target = %q, want %q", ref.Target, tt.target)
			}
			if ref.Mode != tt.mode {
				t.Errorf("Mode = %q, want %q", ref.Mode, tt.mode)
			}
			pinned := map[string]bool{}
			for _, field := range ref.PinnedFields {
				pinned[field] = true
			}
			for _, field := range tt.mustPin {
				if !pinned[field] {
					t.Errorf("pinned fields missing %q: %v", field, ref.PinnedFields)
				}
			}
		})
	}

	if _, ok := SpecFor(ObjectKind("unknown")); ok {
		t.Error("SpecFor(unknown) should not resolve")
	}
	spec, _ := SpecFor(ObjectRequirement)
	if _, ok := spec.VersionRefFor("missing"); ok {
		t.Error("VersionRefFor(missing) should not resolve")
	}
}

func TestImmutableFieldSet(t *testing.T) {
	requirement, ok := SpecFor(ObjectRequirement)
	if !ok {
		t.Fatal("requirement spec missing")
	}
	fields := requirement.ImmutableFieldSet()
	if !fields["id"] {
		t.Error("stable ID must be in the immutable field set")
	}
	// template_rev is a fixed reference, so its pinned field is immutable.
	if !fields["template_rev"] {
		t.Error("fixed template_rev must be immutable")
	}
	// current_baseline is an audited pointer: the pointer may move through a
	// baseline confirmation, so pointer-pinned fields are not in the fixed set.
	for _, field := range []string{"current_baseline", "baseline_id", "baseline_no", "baseline_snapshot"} {
		if fields[field] {
			t.Errorf("current pointer field %q must not be in the fixed immutable set", field)
		}
	}

	issue, _ := SpecFor(ObjectIssue)
	issueFields := issue.ImmutableFieldSet()
	if !issueFields["issue_id"] || !issueFields["issue_updated_at"] || !issueFields["issue_ref"] {
		t.Errorf("upstream read-only snapshot fields should be immutable: %v", issueFields)
	}

	// AllObjectSpecs returns a defensive copy: mutating it must not affect the
	// normative registry.
	all := AllObjectSpecs()
	for i := range all {
		if all[i].Kind == ObjectRequirement {
			all[i].VersionRefs[0].Field = "mutated"
			all[i].StableIDField = "mutated"
		}
	}
	fresh, _ := SpecFor(ObjectRequirement)
	if fresh.VersionRefs[0].Field == "mutated" || fresh.StableIDField == "mutated" {
		t.Error("AllObjectSpecs must return a copy of specs")
	}
}

func TestStableIDHelpers(t *testing.T) {
	first := NewStableID()
	second := NewStableID()
	if first == uuid.Nil || second == uuid.Nil {
		t.Fatal("NewStableID must not return nil UUID")
	}
	if first == second {
		t.Error("NewStableID must generate distinct IDs")
	}
	if err := ValidateStableID(first); err != nil {
		t.Errorf("ValidateStableID(valid) error = %v", err)
	}
	if err := ValidateStableID(uuid.Nil); !errors.Is(err, ErrInvalidStableID) {
		t.Errorf("ValidateStableID(nil) error = %v, want ErrInvalidStableID", err)
	}

	if _, err := ParseStableID(first.String()); err != nil {
		t.Errorf("ParseStableID(valid) error = %v", err)
	}
	for _, raw := range []string{"", "   ", "not-a-uuid", uuid.Nil.String()} {
		if _, err := ParseStableID(raw); !errors.Is(err, ErrInvalidStableID) {
			t.Errorf("ParseStableID(%q) error = %v, want ErrInvalidStableID", raw, err)
		}
	}
}

func TestCollabAndUpstreamCommentAttachmentSpecsStayDistinct(t *testing.T) {
	for _, kind := range []ObjectKind{ObjectComment, ObjectAttachment} {
		spec, ok := SpecFor(kind)
		if !ok {
			t.Fatalf("SpecFor(%q) not found", kind)
		}
		if spec.Owner != OwnerUpstreamReadOnly || spec.StableIDPolicy != IDReadOnly {
			t.Errorf("%s must remain an upstream read-only snapshot: owner=%q policy=%q", kind, spec.Owner, spec.StableIDPolicy)
		}
		if spec.StableIDField == "id" {
			t.Errorf("%s upstream stable ID must be its upstream UUID field, not collab id", kind)
		}
	}
	for _, kind := range []ObjectKind{ObjectNote, ObjectEvidence} {
		spec, ok := SpecFor(kind)
		if !ok {
			t.Fatalf("SpecFor(%q) not found", kind)
		}
		if spec.Owner != OwnerCollab || spec.StableIDPolicy != IDImmutable || spec.StableIDField != "id" {
			t.Errorf("%s must be collab-owned with immutable id: owner=%q policy=%q field=%q", kind, spec.Owner, spec.StableIDPolicy, spec.StableIDField)
		}
		for _, ref := range spec.VersionRefs {
			if ref.Mode != RefFixed {
				t.Errorf("%s.%s must pin a fixed owning-object version, got %q", kind, ref.Field, ref.Mode)
			}
		}
	}
	evidence, _ := SpecFor(ObjectEvidence)
	evidenceFields := evidence.ImmutableFieldSet()
	for _, field := range []string{"id", "evidence_ref", "owner_kind", "owner_id", "owner_version", "file_ref", "checksum"} {
		if !evidenceFields[field] {
			t.Errorf("evidence immutable field %q missing from %v", field, evidenceFields)
		}
	}
}

func TestUpstreamStaleReferenceRule(t *testing.T) {
	if got := ResolveUpstreamReference(true, true, true); got != ReferenceAvailable {
		t.Errorf("available reference = %q, want %q", got, ReferenceAvailable)
	}
	for name, state := range map[string]ReferenceState{
		"deleted":       ResolveUpstreamReference(false, true, true),
		"invisible":     ResolveUpstreamReference(true, false, true),
		"out_of_scope":  ResolveUpstreamReference(true, true, false),
		"deleted_scope": ResolveUpstreamReference(false, false, false),
	} {
		if state != ReferenceUnavailable {
			t.Errorf("%s reference = %q, want %q", name, state, ReferenceUnavailable)
		}
		if ReferenceDetailsVisible(state) {
			t.Errorf("%s reference must not expose details", name)
		}
	}
	if !ReferenceDetailsVisible(ReferenceAvailable) {
		t.Error("available reference should expose details")
	}
	behavior := UpstreamStaleBehavior()
	if !behavior.MarkUnavailable {
		t.Error("stale reference must be marked unavailable")
	}
	if behavior.ExposeDetails || behavior.SilentFallback || behavior.AutoReplace || behavior.CascadeDeleteCollab {
		t.Errorf("stale reference policy must hide details, never fall back or auto-replace, and never cascade delete: %+v", behavior)
	}
}
