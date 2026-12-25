package execenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const (
	reuseNSPersonal = "t:t1/w:w1/p:none/a:agent-1/s:personal:u1/u:u1"
	reuseNSTenant   = "t:t1/w:w1/p:none/a:agent-1/s:workspace:ws-1/u:shared"
)

func stripNamespaceFromProvenance(t *testing.T, envRoot string) {
	t.Helper()
	prov, err := ReadManagedEnvProvenance(envRoot)
	if err != nil {
		t.Fatalf("read provenance: %v", err)
	}
	prov.ExecutionNamespace = ""
	if err := WriteManagedEnvProvenance(envRoot, *prov); err != nil {
		t.Fatalf("rewrite provenance: %v", err)
	}
}

func stripNamespaceFromMarker(t *testing.T, workDir string) {
	t.Helper()
	path := filepath.Join(workDir, TaskContextMarkerRelPath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decode marker: %v", err)
	}
	delete(payload, "execution_namespace")
	updated, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode marker: %v", err)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		t.Fatalf("rewrite marker: %v", err)
	}
}

func corruptTaskRootRecords(t *testing.T, workspacesRoot string) {
	t.Helper()
	records, err := filepath.Glob(filepath.Join(workspacesRoot, taskRootIndexDir, "*", taskRootRecordFile))
	if err != nil || len(records) == 0 {
		t.Fatalf("locate task root records: %v (%d found)", err, len(records))
	}
	for _, path := range records {
		if err := os.WriteFile(path, []byte("{malformed"), 0o644); err != nil {
			t.Fatalf("corrupt %s: %v", path, err)
		}
	}
}

func TestPrepareRecordsExecutionNamespaceAndReuseRejectsMismatch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	taskA := TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", ExecutionNamespace: reuseNSPersonal}
	env, err := Prepare(PrepareParams{
		ExecutionNamespace: reuseNSPersonal,
		WorkspacesRoot:     root,
		WorkspaceID:        "ws-1",
		TaskID:             "task-1",
		Provider:           "claude",
		Task:               taskA,
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	prov, err := ReadManagedEnvProvenance(env.RootDir)
	if err != nil {
		t.Fatalf("read provenance: %v", err)
	}
	if prov.ExecutionNamespace != reuseNSPersonal {
		t.Fatalf("provenance namespace = %q, want %q", prov.ExecutionNamespace, reuseNSPersonal)
	}
	markerData, err := os.ReadFile(filepath.Join(env.WorkDir, TaskContextMarkerRelPath))
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var marker struct {
		ExecutionNamespace string `json:"execution_namespace"`
	}
	if err := json.Unmarshal(markerData, &marker); err != nil || marker.ExecutionNamespace != reuseNSPersonal {
		t.Fatalf("marker namespace = %q (err %v), want %q", marker.ExecutionNamespace, err, reuseNSPersonal)
	}
	rootNS, found, err := ReadTaskRootNamespace(root, env.RootDir, "ws-1")
	if err != nil || !found || rootNS != reuseNSPersonal {
		t.Fatalf("root record namespace = %q found=%v err=%v", rootNS, found, err)
	}

	same := Reuse(ReuseParams{
		WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
		Provider: "claude", ExecutionNamespace: reuseNSPersonal, Task: taskA,
	}, testLogger())
	if same == nil {
		t.Fatal("same-namespace reuse was rejected")
	}

	taskB := taskA
	taskB.ExecutionNamespace = reuseNSTenant
	if cross := Reuse(ReuseParams{
		WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
		Provider: "claude", ExecutionNamespace: reuseNSTenant, Task: taskB,
	}, testLogger()); cross != nil {
		t.Fatal("cross-namespace reuse was accepted")
	}
	if mismatch := Reuse(ReuseParams{
		WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
		Provider: "claude", ExecutionNamespace: reuseNSPersonal, Task: taskB,
	}, testLogger()); mismatch != nil {
		t.Fatal("reuse accepted when ReuseParams and Task namespaces disagree")
	}
}

func TestReuseLegacyProvenanceUsesRootRecordNamespace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	taskA := TaskContextForEnv{IssueID: "issue-legacy", AgentID: "agent-1", ExecutionNamespace: reuseNSPersonal}
	env, err := Prepare(PrepareParams{
		ExecutionNamespace: reuseNSPersonal,
		WorkspacesRoot:     root,
		WorkspaceID:        "ws-1",
		TaskID:             "task-legacy",
		Provider:           "claude",
		Task:               taskA,
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	// Simulate a root prepared before provenance/marker carried the field while
	// root.json already recorded the namespace.
	stripNamespaceFromProvenance(t, env.RootDir)
	stripNamespaceFromMarker(t, env.WorkDir)

	if got := Reuse(ReuseParams{
		WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
		Provider: "claude", ExecutionNamespace: reuseNSPersonal, Task: taskA,
	}, testLogger()); got == nil {
		t.Fatal("legacy root whose root.json namespace matches was rejected")
	}
	taskB := taskA
	taskB.ExecutionNamespace = reuseNSTenant
	if got := Reuse(ReuseParams{
		WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
		Provider: "claude", ExecutionNamespace: reuseNSTenant, Task: taskB,
	}, testLogger()); got != nil {
		t.Fatal("legacy root with different root.json namespace was accepted for another namespace")
	}
}

func TestReuseFailsClosedWhenNamespaceRecordMissingOrMalformed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, root, envRoot, workDir string)
	}{
		{
			name: "missing root record",
			damage: func(t *testing.T, root, _, _ string) {
				if err := os.RemoveAll(filepath.Join(root, taskRootIndexDir)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "malformed root record",
			damage: func(t *testing.T, root, _, _ string) {
				corruptTaskRootRecords(t, root)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			taskA := TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", ExecutionNamespace: reuseNSPersonal}
			env, err := Prepare(PrepareParams{
				ExecutionNamespace: reuseNSPersonal,
				WorkspacesRoot:     root,
				WorkspaceID:        "ws-1",
				TaskID:             "task-damaged",
				Provider:           "claude",
				Task:               taskA,
			}, testLogger())
			if err != nil {
				t.Fatalf("Prepare failed: %v", err)
			}
			defer env.Cleanup(true)
			stripNamespaceFromProvenance(t, env.RootDir)
			stripNamespaceFromMarker(t, env.WorkDir)
			tc.damage(t, root, env.RootDir, env.WorkDir)

			if got := Reuse(ReuseParams{
				WorkspacesRoot: root, WorkspaceID: "ws-1", WorkDir: env.WorkDir,
				Provider: "claude", ExecutionNamespace: reuseNSPersonal, Task: taskA,
			}, testLogger()); got != nil {
				t.Fatal("reuse succeeded with missing/malformed namespace records")
			}
		})
	}
}

func TestPrepareRejectsConflictingExecutionNamespaces(t *testing.T) {
	t.Parallel()
	_, err := Prepare(PrepareParams{
		ExecutionNamespace: reuseNSPersonal,
		WorkspacesRoot:     t.TempDir(),
		WorkspaceID:        "ws-1",
		TaskID:             "task-conflict",
		Task:               TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", ExecutionNamespace: reuseNSTenant},
	}, testLogger())
	if err == nil {
		t.Fatal("Prepare accepted conflicting execution namespaces")
	}
}
