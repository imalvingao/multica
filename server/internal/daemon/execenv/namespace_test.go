package execenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNamespaceShardSegment(t *testing.T) {
	a := namespaceShardSegment("t:1/w:2/p:none/a:3/s:workspace:2/u:4")
	b := namespaceShardSegment("t:1/w:2/p:none/a:3/s:workspace:2/u:5")
	if a == b {
		t.Fatal("different namespaces must not share a shard segment")
	}
	if !strings.HasPrefix(a, "ns_") || len(a) != len("ns_")+16 {
		t.Fatalf("unexpected shard format: %q", a)
	}
	if a != namespaceShardSegment("t:1/w:2/p:none/a:3/s:workspace:2/u:4") {
		t.Fatal("shard segment must be deterministic")
	}
}

func TestHermesMemoryStorePathNamespaceIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := HermesMemoryStorePath("default", "agent-1", home)
	if legacy == "" {
		t.Skip("hermes profile dir unavailable in this environment")
	}
	if got := HermesMemoryStorePathForNamespace("default", "agent-1", home, ""); got != legacy {
		t.Fatalf("empty namespace must keep legacy layout: got %q want %q", got, legacy)
	}
	nsA := "t:t1/w:w1/p:none/a:agent-1/s:workspace:w1/u:u1"
	nsB := "t:t2/w:w2/p:none/a:agent-1/s:workspace:w2/u:u1"
	pathA := HermesMemoryStorePathForNamespace("default", "agent-1", home, nsA)
	pathB := HermesMemoryStorePathForNamespace("default", "agent-1", home, nsB)
	if pathA == "" || pathB == "" {
		t.Fatalf("expected sharded paths, got %q %q", pathA, pathB)
	}
	if pathA == pathB {
		t.Fatal("memory stores for different namespaces must not collide")
	}
	if pathA == legacy {
		t.Fatal("namespaced memory store must be sharded away from legacy path")
	}
	if !strings.Contains(pathA, namespaceShardSegment(nsA)) {
		t.Fatalf("path %q missing namespace shard segment", pathA)
	}
}

func TestCodexSessionStoreKeyNamespaceIsolation(t *testing.T) {
	base := TaskContextForEnv{IssueID: "issue-1"}
	base.ExecutionNamespace = "t:t1/w:w1/p:none/a:a1/s:workspace:w1/u:u1"
	otherNS := TaskContextForEnv{IssueID: "issue-1", ExecutionNamespace: "t:t2/w:w2/p:none/a:a1/s:workspace:w2/u:u1"}
	empty := TaskContextForEnv{IssueID: "issue-1"}
	keyBase := codexSessionStoreKey("default", base)
	keyOther := codexSessionStoreKey("default", otherNS)
	keyEmpty := codexSessionStoreKey("default", empty)
	if keyBase == keyOther {
		t.Fatal("codex session store must be isolated per execution namespace")
	}
	if keyBase == keyEmpty {
		t.Fatal("namespaced codex session store must differ from legacy key")
	}
	if !strings.Contains(keyBase, namespaceShardSegment(base.ExecutionNamespace)) {
		t.Fatalf("key %q missing namespace shard", keyBase)
	}
	if keyEmpty != codexSessionStoreKey("default", TaskContextForEnv{IssueID: "issue-1"}) {
		t.Fatal("legacy key must stay stable")
	}
}

func TestHermesSessionStorePathNamespaceIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const (
		agent = "agent-1"
		issue = "issue-1"
		nsA   = "t:t1/w:w1/p:p1/a:agent-1/s:workspace:w1/u:u1"
		nsB   = "t:t2/w:w1/p:p1/a:agent-1/s:workspace:w1/u:u1"
	)
	source := t.TempDir()
	legacyStore := HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue})
	pathA := HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: nsA})
	pathB := HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: nsB})
	if legacyStore == "" || pathA == "" || pathB == "" {
		t.Fatalf("expected stores, got legacy=%q A=%q B=%q", legacyStore, pathA, pathB)
	}
	if pathA == pathB {
		t.Fatal("namespaces must not share a Hermes session store for the same agent/conversation")
	}
	if pathA == legacyStore || pathB == legacyStore {
		t.Fatal("namespaced session stores must not reuse the legacy unsharded store")
	}
	if !strings.Contains(pathA, string(filepath.Separator)+namespaceShardSegment(nsA)+string(filepath.Separator)) {
		t.Fatalf("path %q missing namespace shard %q", pathA, namespaceShardSegment(nsA))
	}
	if pathA != HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: nsA}) {
		t.Fatal("namespaced session store path must be deterministic")
	}
	if got := HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue}); got != legacyStore {
		t.Fatalf("empty namespace must keep legacy path: got %q want %q", got, legacyStore)
	}
}

func TestPrepareHermesSessionNamespaceDoesNotMountOldTranscript(t *testing.T) {
	requireSymlinks(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const (
		agent              = "agent-1"
		issue              = "issue-1"
		nsPersonal         = "t:t1/w:w1/p:none/a:agent-1/s:personal:u1/u:u1"
		nsExpanded         = "t:t1/w:w1/p:none/a:agent-1/s:workspace:w1/u:shared"
		nsPersonalNewOwner = "t:t1/w:w1/p:none/a:agent-1/s:personal:u2/u:u2"
	)
	source := t.TempDir()
	skills := []SkillContextForEnv{{Name: "fixture", Content: "fixture"}}

	// A legacy pre-namespace task (unchanged scope/transfer, empty namespace)
	// still mounts its own legacy store.
	legacyStore := HermesSessionStorePath("", agent, source, TaskContextForEnv{AgentID: agent, IssueID: issue})
	if legacyStore == "" {
		t.Fatal("legacy store path is empty")
	}
	legacyHome, err := prepareHermesHome(filepath.Join(t.TempDir(), "legacy-home"), source, false, skills, nil, "", legacyStore, testLogger())
	if err != nil {
		t.Fatalf("prepare legacy task: %v", err)
	}
	if !legacyHome.Mounted || legacyHome.HistoryPresent {
		t.Fatalf("legacy first turn mount = %+v, want mounted without history", legacyHome)
	}
	mustWrite(t, filepath.Join(legacyStore, "state.db"), "legacy transcript")
	legacyAgain, err := prepareHermesHome(filepath.Join(t.TempDir(), "legacy-home-2"), source, false, skills, nil, "", legacyStore, testLogger())
	if err != nil || !legacyAgain.Mounted || !legacyAgain.HistoryPresent {
		t.Fatalf("unchanged legacy task lost its legacy history: %+v, %v", legacyAgain, err)
	}

	// After personal -> tenant scope expansion, the same agent/issue uses a new
	// namespace shard and must not mount legacy unsharded data.
	taskExpanded := TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: nsExpanded}
	storeExpanded := HermesSessionStorePath("", agent, source, taskExpanded)
	expandedHome, err := prepareHermesHome(filepath.Join(t.TempDir(), "expanded-home"), source, false, skills, nil, "", storeExpanded, testLogger())
	if err != nil {
		t.Fatalf("prepare expanded task: %v", err)
	}
	if !expandedHome.Mounted {
		t.Fatal("expanded session store was not mounted")
	}
	if expandedHome.HistoryPresent {
		t.Fatal("expanded task inherited legacy transcript history")
	}
	if _, err := os.Stat(filepath.Join(storeExpanded, "state.db")); !os.IsNotExist(err) {
		t.Fatalf("expanded store sees legacy state.db (err = %v)", err)
	}
	got, err := os.ReadFile(filepath.Join(legacyStore, "state.db"))
	if err != nil || string(got) != "legacy transcript" {
		t.Fatalf("legacy transcript changed: %q, %v", got, err)
	}

	// Personal scope keeps history for the same namespace.
	taskA := TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: nsPersonal}
	storeA := HermesSessionStorePath("", agent, source, taskA)
	homeA, err := prepareHermesHome(filepath.Join(t.TempDir(), "a-home"), source, false, skills, nil, "", storeA, testLogger())
	if err != nil {
		t.Fatalf("prepare namespace A: %v", err)
	}
	mustWrite(t, filepath.Join(storeA, "state.db"), "namespace A transcript")
	againA, err := prepareHermesHome(filepath.Join(t.TempDir(), "a-home-2"), source, false, skills, nil, "", storeA, testLogger())
	if err != nil || !againA.HistoryPresent {
		t.Fatalf("same namespace A lost history: %+v, %v", againA, err)
	}

	// Scope expansion and personal-agent transfer both change the namespace;
	// neither may mount another namespace's transcript.
	for _, tc := range []struct {
		name string
		ns   string
		dir  string
	}{
		{"scope_expanded", nsExpanded, "expanded-home-2"},
		{"transferred", nsPersonalNewOwner, "transferred-home"},
	} {
		taskB := TaskContextForEnv{AgentID: agent, IssueID: issue, ExecutionNamespace: tc.ns}
		storeB := HermesSessionStorePath("", agent, source, taskB)
		homeB, err := prepareHermesHome(filepath.Join(t.TempDir(), tc.dir), source, false, skills, nil, "", storeB, testLogger())
		if err != nil || homeB.HistoryPresent {
			t.Fatalf("%s mounted namespace A history: %+v, %v", tc.name, homeB, err)
		}
		if storeA == storeB || homeA.Home == homeB.Home {
			t.Fatalf("%s resolved to namespace A's session home", tc.name)
		}
		if _, err := os.Stat(filepath.Join(storeB, "state.db")); !os.IsNotExist(err) {
			t.Fatalf("%s store sees namespace A state.db (err = %v)", tc.name, err)
		}
	}

	// Direct transcript visibility check: task-local writes in one namespace
	// must not leak into another namespace's mounted store.
	mustWrite(t, filepath.Join(expandedHome.Home, "state.db"), "namespace B transcript")
	gotA, err := os.ReadFile(filepath.Join(storeA, "state.db"))
	if err != nil || string(gotA) != "namespace A transcript" {
		t.Fatalf("namespace A transcript changed: %q, %v", gotA, err)
	}
	gotB, err := os.ReadFile(filepath.Join(storeExpanded, "state.db"))
	if err != nil || string(gotB) != "namespace B transcript" {
		t.Fatalf("namespace B transcript = %q, %v", gotB, err)
	}
}

func TestPruneHermesSessionStoresNamespacedAndLegacy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	root := filepath.Join(home, ".multica", hermesSessionStoreRoot)
	shardA := namespaceShardSegment("t:t1/w:w1/p:p1/a:agent-1/s:workspace:w1/u:u1")
	shardB := namespaceShardSegment("t:t1/w:w1/p:p1/a:agent-1/s:workspace:w1/u:u2")
	shardC := namespaceShardSegment("t:t1/w:w1/p:p1/a:agent-1/s:workspace:w1/u:u3")
	idleA := filepath.Join(root, shardA, "agent-1", "default", "issue-idle")
	freshA := filepath.Join(root, shardC, "agent-1", "default", "issue-fresh")
	idleB := filepath.Join(root, shardB, "agent-2", "default", "issue-idle")
	legacyIdle := filepath.Join(root, "legacy-agent", "default", "issue-legacy")
	unknown := filepath.Join(root, "ns_not-a-shard", "agent-1", "default", "issue-unknown")
	for _, dir := range []string{idleA, freshA, idleB, legacyIdle, unknown} {
		mustWrite(t, filepath.Join(dir, "state.db"), "transcript")
	}
	now := time.Now()
	old := now.Add(-30 * 24 * time.Hour)
	for _, dir := range []string{idleA, idleB, legacyIdle, unknown} {
		if err := os.Chtimes(filepath.Join(dir, "state.db"), old, old); err != nil {
			t.Fatalf("age store: %v", err)
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatalf("age store dir: %v", err)
		}
	}
	held := filepath.Join(root, shardB, "agent-2", "default", "issue-held")
	mustWrite(t, filepath.Join(held, "state.db"), "transcript")
	if err := os.Chtimes(held, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(held, "state.db"), old, old); err != nil {
		t.Fatal(err)
	}
	reserve := func(storeDir string) (func(), bool) {
		if storeDir == held {
			return nil, false
		}
		return func() {}, true
	}
	removed, freed := PruneHermesSessionStores("", 14*24*time.Hour, now, reserve, testLogger())
	if removed != 3 {
		t.Fatalf("removed = %d, want 3 (two namespaced idle + one legacy idle)", removed)
	}
	if freed <= 0 {
		t.Fatalf("bytesFreed = %d, want > 0", freed)
	}
	for _, gone := range []string{idleA, idleB, legacyIdle} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("idle store %s survived prune (err = %v)", gone, err)
		}
	}
	if _, err := os.Stat(freshA); err != nil {
		t.Fatalf("fresh namespaced store reclaimed: %v", err)
	}
	if _, err := os.Stat(held); err != nil {
		t.Fatalf("reserved namespaced store reclaimed: %v", err)
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatalf("malformed shard-prefixed directory was modified: %v", err)
	}
	// The now-empty shard A and legacy agent shell are cleaned up, while shard B
	// remains because it still holds a conversation.
	if _, err := os.Stat(filepath.Join(root, shardA)); !os.IsNotExist(err) {
		t.Fatalf("empty namespace shard survived prune: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "legacy-agent")); !os.IsNotExist(err) {
		t.Fatalf("empty legacy agent dir survived prune: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, shardB)); err != nil {
		t.Fatalf("non-empty namespace shard removed: %v", err)
	}
}
