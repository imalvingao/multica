package execenv

import (
	"strings"
	"testing"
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
