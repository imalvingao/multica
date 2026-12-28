package collabimport

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	testSource          = "legacy-collab-sample"
	testBatch           = "batch-t17-001"
	testDefaultTenantID = "default-tenant"
	testWorkspaceOldID  = "legacy-ws-1"
	testProjectOldID    = "legacy-proj-1"
)

type fixtureIDs struct {
	TenantID    string
	OperatorID  string
	WorkspaceID string
	ProjectID   string
	Project2ID  string
	User1       string
	User2       string
	User3       string
	User4       string
}

func newFixtureIDs(label string) fixtureIDs {
	h := func(tag string) string {
		return uuid.NewSHA1(uuid.NameSpaceURL, []byte("collab-import-test/"+label+"/"+tag)).String()
	}
	return fixtureIDs{
		TenantID:    h("tenant"),
		OperatorID:  h("operator"),
		WorkspaceID: h("workspace"),
		ProjectID:   h("project"),
		Project2ID:  h("project2"),
		User1:       h("user1"),
		User2:       h("user2"),
		User3:       h("user3"),
		User4:       h("user4"),
	}
}

func baseSample() *Sample {
	return &Sample{
		Format: SampleFormat,
		Source: testSource,
		Teams: []SourceTeam{
			{
				OldID: "legacy-team-1",
				Name:  "Legacy Synthetic Team",
				ScopeRef: &SourceScopeRef{
					Kind:        "tenant",
					TenantOldID: testDefaultTenantID,
				},
				Members: []SourceMember{
					{OldID: "legacy-member-1", UserRef: "legacy-user-1", LegacyRole: "legacy_product", Rank: 1, Primary: true},
					{OldID: "legacy-member-2", UserRef: "legacy-user-2", LegacyRole: "legacy_tech", Rank: 2},
					{OldID: "legacy-member-3", UserRef: "legacy-user-3", LegacyRole: "legacy_dev", Rank: 3},
					{OldID: "legacy-member-4", UserRef: "legacy-user-3", LegacyRole: "legacy_test", Rank: 4},
				},
				Bindings: []SourceBinding{
					{OldID: "legacy-binding-1", LegacyRole: "legacy_tech", Mode: "all"},
				},
			},
		},
		Requirements: []SourceRequirement{
			{
				OldID:      "legacy-req-1",
				ProjectRef: testProjectOldID,
				Type:       "story",
				Title:      "Synthetic authorized requirement one",
				Priority:   "high",
				OwnerRef:   "legacy-user-1",
				State:      "draft",
				Values:     map[string]any{"source": "legacy-sample", "estimate": 3},
				Notes: []SourceNote{
					{OldID: "legacy-note-1", Kind: "comment", Body: "Synthetic note imported only for the authorized sample.", AuthorRef: "legacy-user-1", CreatedAt: "2026-12-20T09:00:00Z"},
				},
				Reviews: []SourceReview{
					{OldID: "legacy-review-1", Result: "passed", Opinion: "Synthetic review opinion.", ReviewerRef: "legacy-user-2", ReviewerType: "user", At: "2026-12-20T10:00:00Z"},
				},
				Baselines: []SourceBaseline{
					{OldID: "legacy-baseline-1", No: 0, State: "draft", Title: "Draft baseline", Snapshot: map[string]any{"summary": "draft"}, Target: "Legacy target draft"},
					{OldID: "legacy-baseline-2", No: 1, State: "confirmed", Title: "Confirmed baseline", Snapshot: map[string]any{"summary": "confirmed"}, Target: "Legacy target confirmed", Proof: map[string]any{"kind": "synthetic"}, ConfirmedByRef: "legacy-user-1", ConfirmedAt: "2026-12-21T09:00:00Z"},
				},
				Changes: []SourceChange{
					{OldID: "legacy-change-1", FromBaselineRef: "legacy-baseline-1", ToBaselineRef: "legacy-baseline-2", Kind: "standard", Reason: "Synthetic scope clarification", Delta: map[string]any{"field": "summary"}, Impact: map[string]any{"scope": "local"}, State: "confirmed", DecidedByRef: "legacy-user-1", DecidedAt: "2026-12-21T08:00:00Z"},
				},
			},
			{
				OldID:      "legacy-req-2",
				ProjectRef: testProjectOldID,
				Type:       "story",
				Title:      "Synthetic authorized requirement two",
				Priority:   "medium",
				OwnerRef:   "legacy-user-2",
				State:      "done",
			},
			{
				OldID:      "legacy-req-3",
				ProjectRef: testProjectOldID,
				Type:       "story",
				Title:      "Synthetic requirement outside the authorization list",
				State:      "draft",
			},
			{
				OldID:      "legacy-req-4",
				ProjectRef: testProjectOldID,
				Type:       "story",
				Title:      "Synthetic requirement excluded by administrator resolution",
				State:      "draft",
			},
		},
		Edges: []SourceEdge{
			{OldID: "legacy-edge-1", SrcRef: "legacy-req-1", DstRef: "legacy-req-2", Kind: "depends_on"},
		},
		Files: []SourceFile{
			{
				OldID:          "legacy-file-1",
				RequirementRef: "legacy-req-1",
				NoteRef:        "legacy-note-1",
				Filename:       "legacy-spec.txt",
				ContentType:    "text/plain",
				ContentBase64:  base64.StdEncoding.EncodeToString([]byte("Synthetic legacy requirement attachment.\n")),
			},
		},
	}
}

func baseAuthorized() []ObjectRef {
	return []ObjectRef{
		{Kind: KindTeam, OldID: "legacy-team-1"},
		{Kind: KindMember, OldID: "legacy-member-1"},
		{Kind: KindMember, OldID: "legacy-member-2"},
		{Kind: KindMember, OldID: "legacy-member-3"},
		{Kind: KindMember, OldID: "legacy-member-4"},
		{Kind: KindBinding, OldID: "legacy-binding-1"},
		{Kind: KindRequirement, OldID: "legacy-req-1"},
		{Kind: KindRequirement, OldID: "legacy-req-2"},
		{Kind: KindRequirement, OldID: "legacy-req-4"},
		{Kind: KindNote, OldID: "legacy-note-1"},
		{Kind: KindReview, OldID: "legacy-review-1"},
		{Kind: KindBaseline, OldID: "legacy-baseline-1"},
		{Kind: KindBaseline, OldID: "legacy-baseline-2"},
		{Kind: KindChange, OldID: "legacy-change-1"},
		{Kind: KindEdge, OldID: "legacy-edge-1"},
		{Kind: KindFile, OldID: "legacy-file-1"},
	}
}

func baseManifest(ids fixtureIDs) *AuthorizationManifest {
	return &AuthorizationManifest{
		Format:           ManifestFormat,
		Source:           testSource,
		Batch:            testBatch,
		ApprovedBy:       "synthetic-product-owner",
		ApprovedAt:       "2026-12-27T10:00:00Z",
		AuthorizationRef: "AUTH-SYNTHETIC-T17-001",
		BackupRef:        "BACKUP-SYNTHETIC-T17-001",
		OperatorUserID:   ids.OperatorID,
		Target: TargetMapping{
			TenantID:           ids.TenantID,
			DefaultTenantOldID: testDefaultTenantID,
			Workspaces:         []WorkspaceMapping{{OldID: testWorkspaceOldID, WorkspaceID: ids.WorkspaceID}},
			Projects:           []ProjectMapping{{OldID: testProjectOldID, WorkspaceOldID: testWorkspaceOldID, ProjectID: ids.ProjectID}},
		},
		Users: []UserMapping{
			{OldID: "legacy-user-1", UserID: ids.User1},
			{OldID: "legacy-user-2", UserID: ids.User2},
			{OldID: "legacy-user-3", UserID: ids.User3},
		},
		RoleMap: map[string]string{
			"legacy_product": "product_manager",
			"legacy_tech":    "tech_manager",
			"legacy_dev":     "developer",
			"legacy_test":    "tester",
		},
		Authorized: baseAuthorized(),
		Resolutions: []Resolution{
			{Kind: KindRequirement, OldID: "legacy-req-4", Action: "exclude"},
		},
	}
}

func addSeededIssues(sample *Sample, manifest *AuthorizationManifest) {
	sample.Teams[0].Members = append(sample.Teams[0].Members, SourceMember{
		OldID: "legacy-member-unknown", UserRef: "legacy-user-2", LegacyRole: "legacy_mystery", Rank: 9,
	})
	sample.Teams[0].Bindings = append(sample.Teams[0].Bindings, SourceBinding{
		OldID: "legacy-binding-unknown", LegacyRole: "legacy_mystery", Mode: "all",
	})
	sample.Files = append(sample.Files, SourceFile{
		OldID:          "legacy-file-svg",
		RequirementRef: "legacy-req-1",
		Filename:       "legacy-diagram.svg",
		ContentType:    "image/svg+xml",
		ContentBase64:  base64.StdEncoding.EncodeToString([]byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")),
	})
	manifest.Authorized = append(manifest.Authorized,
		ObjectRef{Kind: KindMember, OldID: "legacy-member-unknown"},
		ObjectRef{Kind: KindBinding, OldID: "legacy-binding-unknown"},
		ObjectRef{Kind: KindFile, OldID: "legacy-file-svg"},
	)
}

func marshalInputs(t *testing.T, sample *Sample, manifest *AuthorizationManifest) *Inputs {
	t.Helper()
	sampleBytes, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal sample: %v", err)
	}
	if manifest != nil && manifest.SampleSHA256 == "" {
		sum := sha256.Sum256(sampleBytes)
		manifest.SampleSHA256 = hex.EncodeToString(sum[:])
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return ParseInputs(manifestBytes, sampleBytes, true, true)
}

func newTestInputs(t *testing.T, ids fixtureIDs, mutateSample func(*Sample), mutateManifest func(*AuthorizationManifest)) *Inputs {
	t.Helper()
	sample := baseSample()
	manifest := baseManifest(ids)
	if mutateSample != nil {
		mutateSample(sample)
	}
	if mutateManifest != nil {
		mutateManifest(manifest)
	}
	in := marshalInputs(t, sample, manifest)
	if in.Paused || len(in.Blocking) > 0 {
		t.Fatalf("expected valid test inputs, paused=%v reason=%s blocking=%s", in.Paused, in.PauseReason, strings.Join(in.Blocking, "; "))
	}
	return in
}

func sha256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func rawSampleBytes(t *testing.T, sample *Sample) []byte {
	t.Helper()
	b, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal sample: %v", err)
	}
	return b
}

func rawManifestBytes(t *testing.T, manifest *AuthorizationManifest) []byte {
	t.Helper()
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return b
}
