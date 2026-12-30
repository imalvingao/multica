package collabimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

var (
	roleFormatRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	typeFormatRe   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	sha256FormatRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func strictDecode(data []byte, dst any) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "input is empty"
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "json: unknown field ") {
			msg = "unknown field " + strings.Trim(strings.TrimPrefix(msg, "json: unknown field "), "\"")
		}
		return msg
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err == nil {
		return "input must contain a single JSON object"
	}
	return ""
}

// LoadInputs reads the manifest and sample files. Missing or empty files
// produce a paused Inputs value rather than an error: a missing authorized
// sample must pause the import before any write.
func LoadInputs(manifestPath, samplePath string) *Inputs {
	manifestPath = strings.TrimSpace(manifestPath)
	samplePath = strings.TrimSpace(samplePath)
	var manifestBytes, sampleBytes []byte
	manifestPresent := false
	samplePresent := false
	if manifestPath != "" {
		if raw, err := os.ReadFile(manifestPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			manifestBytes = raw
			manifestPresent = true
		}
	}
	if samplePath != "" {
		if raw, err := os.ReadFile(samplePath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			sampleBytes = raw
			samplePresent = true
		}
	}
	return ParseInputs(manifestBytes, sampleBytes, manifestPresent, samplePresent)
}

// ParseInputs validates the manifest and sample pair and records every
// blocking issue found before any database work starts.
func ParseInputs(manifestBytes, sampleBytes []byte, manifestPresent, samplePresent bool) *Inputs {
	in := &Inputs{Blocking: []string{}}
	if manifestPresent {
		sum := sha256.Sum256(manifestBytes)
		in.ManifestSHA256 = hex.EncodeToString(sum[:])
	}
	if samplePresent {
		sum := sha256.Sum256(sampleBytes)
		in.SampleSHA256 = hex.EncodeToString(sum[:])
	}
	if !samplePresent {
		in.Paused = true
		in.PauseReason = PauseMissingSample
		return in
	}
	if !manifestPresent {
		in.Paused = true
		in.PauseReason = PauseMissingManifest
		return in
	}

	var manifest AuthorizationManifest
	if msg := strictDecode(manifestBytes, &manifest); msg != "" {
		in.Blocking = append(in.Blocking, "manifest: "+msg)
		return in
	}
	var sample Sample
	if msg := strictDecode(sampleBytes, &sample); msg != "" {
		in.Blocking = append(in.Blocking, "sample: "+msg)
		return in
	}
	in.Manifest = &manifest
	in.Sample = &sample

	if len(manifest.Authorized) == 0 {
		in.Paused = true
		in.PauseReason = PauseMissingAuthorization
		return in
	}
	if strings.TrimSpace(manifest.ApprovedBy) == "" || strings.TrimSpace(manifest.ApprovedAt) == "" ||
		strings.TrimSpace(manifest.AuthorizationRef) == "" || strings.TrimSpace(manifest.BackupRef) == "" {
		in.Paused = true
		in.PauseReason = PauseMissingAuthorization
		in.Blocking = append(in.Blocking, "authorization manifest requires approved_by, approved_at, authorization_ref and backup_ref")
		return in
	}

	if manifest.Format != ManifestFormat {
		in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.format must be %q", ManifestFormat))
	}
	if sample.Format != SampleFormat {
		in.Blocking = append(in.Blocking, fmt.Sprintf("sample.format must be %q", SampleFormat))
	}
	if strings.TrimSpace(manifest.Source) == "" {
		in.Blocking = append(in.Blocking, "manifest.source is required")
	}
	if strings.TrimSpace(manifest.Batch) == "" {
		in.Blocking = append(in.Blocking, "manifest.batch is required")
	}
	if manifest.Source != "" && sample.Source != "" && manifest.Source != sample.Source {
		in.Blocking = append(in.Blocking, "manifest.source and sample.source must match")
	}
	if manifest.SampleSHA256 != "" {
		if !sha256FormatRe.MatchString(manifest.SampleSHA256) {
			in.Blocking = append(in.Blocking, "manifest.sample_sha256 must be 64 lowercase hex characters")
		} else if in.SampleSHA256 != manifest.SampleSHA256 {
			in.Blocking = append(in.Blocking, "sample checksum does not match manifest.sample_sha256")
		}
	}
	if !validCanonicalUUID(manifest.OperatorUserID) {
		in.Blocking = append(in.Blocking, "manifest.operator_user_id must be a canonical UUID")
	}
	if !validCanonicalUUID(manifest.Target.TenantID) {
		in.Blocking = append(in.Blocking, "manifest.target.tenant_id must be a canonical UUID")
	}
	if strings.TrimSpace(manifest.Target.DefaultTenantOldID) == "" {
		in.Blocking = append(in.Blocking, "manifest.target.default_tenant_old_id is required to verify the default tenant mapping")
	}
	if _, ok := parseTimeOrZero(manifest.ApprovedAt); !ok {
		in.Blocking = append(in.Blocking, "manifest.approved_at must be RFC3339")
	}

	seen := map[string]bool{}
	for i, ref := range manifest.Authorized {
		kind := strings.TrimSpace(ref.Kind)
		oldID := strings.TrimSpace(ref.OldID)
		if !validKind(kind) || oldID == "" {
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.authorized[%d] must carry a supported kind and non-empty old_id", i))
			continue
		}
		key := importOldKey(kind, oldID)
		if seen[key] {
			in.Blocking = append(in.Blocking, "duplicate authorization entry "+key)
		}
		seen[key] = true
	}
	for i, res := range manifest.Resolutions {
		if strings.TrimSpace(res.OldID) == "" || !validResolutionKind(strings.TrimSpace(res.Kind)) {
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.resolutions[%d] must carry a supported kind and non-empty old_id", i))
			continue
		}
		switch strings.TrimSpace(res.Action) {
		case "map":
			if !validCanonicalUUID(res.WorkspaceID) && !validCanonicalUUID(res.ProjectID) && !validCanonicalUUID(res.UserID) {
				in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.resolutions[%d].map requires a canonical UUID in workspace_id, project_id or user_id", i))
			}
		case "exclude":
		default:
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.resolutions[%d].action must be map or exclude", i))
		}
	}
	for i, w := range manifest.Target.Workspaces {
		if strings.TrimSpace(w.OldID) == "" || !validCanonicalUUID(w.WorkspaceID) {
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.target.workspaces[%d] requires old_id and workspace_id UUID", i))
		}
	}
	for i, p := range manifest.Target.Projects {
		if strings.TrimSpace(p.OldID) == "" || strings.TrimSpace(p.WorkspaceOldID) == "" || !validCanonicalUUID(p.ProjectID) {
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.target.projects[%d] requires old_id, workspace_old_id and project_id UUID", i))
		}
	}
	for i, u := range manifest.Users {
		if strings.TrimSpace(u.OldID) == "" || !validCanonicalUUID(u.UserID) {
			in.Blocking = append(in.Blocking, fmt.Sprintf("manifest.users[%d] requires old_id and user_id UUID", i))
		}
	}
	for legacy, mapped := range manifest.RoleMap {
		if strings.TrimSpace(legacy) == "" || !roleFormatRe.MatchString(strings.TrimSpace(mapped)) {
			in.Blocking = append(in.Blocking, "manifest.role_map contains an empty legacy role or invalid target role "+mapped)
		}
	}
	if idx := buildSourceIndex(&sample); idx.duplicates != nil {
		for _, dup := range idx.duplicates {
			in.Blocking = append(in.Blocking, "duplicate source old_id "+dup)
		}
	}
	return in
}

func validCanonicalUUID(raw string) bool {
	raw = strings.TrimSpace(raw)
	if len(raw) != 36 {
		return false
	}
	return uuidPatternRe.MatchString(raw)
}

var uuidPatternRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validResolutionKind(kind string) bool {
	switch kind {
	case "workspace", "project", "user":
		return true
	}
	return validKind(kind)
}

func validKind(kind string) bool {
	switch kind {
	case KindTeam, KindMember, KindBinding, KindRequirement, KindNote, KindReview, KindBaseline, KindChange, KindEdge, KindFile:
		return true
	}
	return false
}

// ---- source indexing ----

type indexedMember struct {
	Team   SourceTeam
	Member SourceMember
}

type indexedBinding struct {
	Team    SourceTeam
	Binding SourceBinding
}

type indexedNote struct {
	RequirementOldID string
	Note             SourceNote
}

type indexedReview struct {
	RequirementOldID string
	Review           SourceReview
}

type indexedBaseline struct {
	RequirementOldID string
	Baseline         SourceBaseline
}

type indexedChange struct {
	RequirementOldID string
	Change           SourceChange
}

type sourceIndex struct {
	teams        []SourceTeam
	members      []indexedMember
	bindings     []indexedBinding
	requirements []SourceRequirement
	notes        []indexedNote
	reviews      []indexedReview
	baselines    []indexedBaseline
	changes      []indexedChange
	edges        []SourceEdge
	files        []SourceFile
	byKey        map[string]bool
	duplicates   []string
}

func buildSourceIndex(sample *Sample) *sourceIndex {
	idx := &sourceIndex{byKey: map[string]bool{}}
	if sample == nil {
		return idx
	}
	add := func(kind, oldID string) bool {
		key := importOldKey(kind, oldID)
		if idx.byKey[key] {
			idx.duplicates = append(idx.duplicates, key)
			return false
		}
		idx.byKey[key] = true
		return true
	}
	for _, team := range sample.Teams {
		if add(KindTeam, team.OldID) {
			idx.teams = append(idx.teams, team)
		}
		for _, member := range team.Members {
			if add(KindMember, member.OldID) {
				idx.members = append(idx.members, indexedMember{Team: team, Member: member})
			}
		}
		for _, binding := range team.Bindings {
			if add(KindBinding, binding.OldID) {
				idx.bindings = append(idx.bindings, indexedBinding{Team: team, Binding: binding})
			}
		}
	}
	for _, req := range sample.Requirements {
		if add(KindRequirement, req.OldID) {
			idx.requirements = append(idx.requirements, req)
		}
		for _, note := range req.Notes {
			if add(KindNote, note.OldID) {
				idx.notes = append(idx.notes, indexedNote{RequirementOldID: req.OldID, Note: note})
			}
		}
		for _, review := range req.Reviews {
			if add(KindReview, review.OldID) {
				idx.reviews = append(idx.reviews, indexedReview{RequirementOldID: req.OldID, Review: review})
			}
		}
		for _, baseline := range req.Baselines {
			if add(KindBaseline, baseline.OldID) {
				idx.baselines = append(idx.baselines, indexedBaseline{RequirementOldID: req.OldID, Baseline: baseline})
			}
		}
		for _, change := range req.Changes {
			if add(KindChange, change.OldID) {
				idx.changes = append(idx.changes, indexedChange{RequirementOldID: req.OldID, Change: change})
			}
		}
	}
	for _, edge := range sample.Edges {
		if add(KindEdge, edge.OldID) {
			idx.edges = append(idx.edges, edge)
		}
	}
	for _, file := range sample.Files {
		if add(KindFile, file.OldID) {
			idx.files = append(idx.files, file)
		}
	}
	return idx
}

func (idx *sourceIndex) sourceTotal(kind string) int {
	switch kind {
	case KindTeam:
		return len(idx.teams)
	case KindMember:
		return len(idx.members)
	case KindBinding:
		return len(idx.bindings)
	case KindRequirement:
		return len(idx.requirements)
	case KindNote:
		return len(idx.notes)
	case KindReview:
		return len(idx.reviews)
	case KindBaseline:
		return len(idx.baselines)
	case KindChange:
		return len(idx.changes)
	case KindEdge:
		return len(idx.edges)
	case KindFile:
		return len(idx.files)
	}
	return 0
}

func allKinds() []string {
	return []string{KindTeam, KindMember, KindBinding, KindRequirement, KindNote, KindReview, KindBaseline, KindChange, KindEdge, KindFile}
}

// authorizationView resolves the manifest authorization entries into a lookup
// set, a resolution index and an exclusion set.
type authorizationView struct {
	authorized  map[string]bool
	excluded    map[string]bool
	resolutions map[string]Resolution
}

func newAuthorizationView(m *AuthorizationManifest) *authorizationView {
	v := &authorizationView{
		authorized:  map[string]bool{},
		excluded:    map[string]bool{},
		resolutions: map[string]Resolution{},
	}
	if m == nil {
		return v
	}
	for _, res := range m.Resolutions {
		if strings.TrimSpace(res.Action) == "exclude" {
			v.excluded[importOldKey(res.Kind, res.OldID)] = true
			continue
		}
		v.resolutions[importOldKey(res.Kind, res.OldID)] = res
	}
	for _, ref := range m.Authorized {
		key := importOldKey(ref.Kind, ref.OldID)
		if v.excluded[key] {
			continue
		}
		v.authorized[key] = true
	}
	return v
}

func (v *authorizationView) isAuthorized(kind, oldID string) bool {
	return v.authorized[importOldKey(kind, oldID)]
}

func (v *authorizationView) authorizedCount(idx *sourceIndex, kind string) int {
	count := 0
	switch kind {
	case KindTeam:
		for _, team := range idx.teams {
			if v.isAuthorized(KindTeam, team.OldID) {
				count++
			}
		}
	case KindMember:
		for _, m := range idx.members {
			if v.isAuthorized(KindMember, m.Member.OldID) {
				count++
			}
		}
	case KindBinding:
		for _, b := range idx.bindings {
			if v.isAuthorized(KindBinding, b.Binding.OldID) {
				count++
			}
		}
	case KindRequirement:
		for _, r := range idx.requirements {
			if v.isAuthorized(KindRequirement, r.OldID) {
				count++
			}
		}
	case KindNote:
		for _, n := range idx.notes {
			if v.isAuthorized(KindNote, n.Note.OldID) {
				count++
			}
		}
	case KindReview:
		for _, r := range idx.reviews {
			if v.isAuthorized(KindReview, r.Review.OldID) {
				count++
			}
		}
	case KindBaseline:
		for _, b := range idx.baselines {
			if v.isAuthorized(KindBaseline, b.Baseline.OldID) {
				count++
			}
		}
	case KindChange:
		for _, c := range idx.changes {
			if v.isAuthorized(KindChange, c.Change.OldID) {
				count++
			}
		}
	case KindEdge:
		for _, e := range idx.edges {
			if v.isAuthorized(KindEdge, e.OldID) {
				count++
			}
		}
	case KindFile:
		for _, f := range idx.files {
			if v.isAuthorized(KindFile, f.OldID) {
				count++
			}
		}
	}
	return count
}

func (v *authorizationView) excludedCount(idx *sourceIndex, kind string) int {
	count := 0
	check := func(kind, oldID string) {
		if v.excluded[importOldKey(kind, oldID)] {
			count++
		}
	}
	switch kind {
	case KindTeam:
		for _, x := range idx.teams {
			check(KindTeam, x.OldID)
		}
	case KindMember:
		for _, x := range idx.members {
			check(KindMember, x.Member.OldID)
		}
	case KindBinding:
		for _, x := range idx.bindings {
			check(KindBinding, x.Binding.OldID)
		}
	case KindRequirement:
		for _, x := range idx.requirements {
			check(KindRequirement, x.OldID)
		}
	case KindNote:
		for _, x := range idx.notes {
			check(KindNote, x.Note.OldID)
		}
	case KindReview:
		for _, x := range idx.reviews {
			check(KindReview, x.Review.OldID)
		}
	case KindBaseline:
		for _, x := range idx.baselines {
			check(KindBaseline, x.Baseline.OldID)
		}
	case KindChange:
		for _, x := range idx.changes {
			check(KindChange, x.Change.OldID)
		}
	case KindEdge:
		for _, x := range idx.edges {
			check(KindEdge, x.OldID)
		}
	case KindFile:
		for _, x := range idx.files {
			check(KindFile, x.OldID)
		}
	}
	return count
}
