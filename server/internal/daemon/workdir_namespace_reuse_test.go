package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

const (
	reuseNSPersonal = "t:t1/w:w1/p:none/a:agent-leader/s:personal:u1/u:u1"
	reuseNSTenant   = "t:t1/w:w1/p:none/a:agent-leader/s:workspace:ws-leader/u:shared"
)

type namespaceWorkdirFixture struct {
	envRoot         string
	workDir         string
	workspaceID     string
	issueID         string
	agentID         string
	provenanceNS    string
	markerNS        string
	includeProvNS   bool
	includeMarkerNS bool
}

func writeNamespaceReuseWorkdir(t *testing.T, root string, fixture namespaceWorkdirFixture) (string, string) {
	t.Helper()
	envRoot, err := execenv.ResolveRootDir(execenv.RootDirParams{
		ExecutionNamespace: fixture.provenanceNS,
		WorkspacesRoot:     root,
		WorkspaceID:        fixture.workspaceID,
		WorkspaceSlug:      "ws-leader",
		TaskID:             "prior-task",
		IssueIdentifier:    "issue-leader",
	})
	if err != nil {
		t.Fatalf("resolve prior root: %v", err)
	}
	workDir := filepath.Join(envRoot, "workdir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	prov := execenv.ManagedEnvProvenance{
		WorkspaceID: fixture.workspaceID,
		IssueID:     fixture.issueID,
		AgentID:     fixture.agentID,
	}
	if fixture.includeProvNS {
		prov.ExecutionNamespace = fixture.provenanceNS
	}
	if err := execenv.WriteManagedEnvProvenance(envRoot, prov); err != nil {
		t.Fatalf("write provenance: %v", err)
	}
	marker := `{"managed_by":"` + execenv.TaskContextMarkerManagedBy + `","agent_id":"` + fixture.agentID + `","issue_id":"` + fixture.issueID + `"`
	if fixture.includeMarkerNS {
		marker += `,"execution_namespace":"` + fixture.markerNS + `"`
	}
	marker += `}`
	markerPath := filepath.Join(workDir, execenv.TaskContextMarkerRelPath)
	if err := os.MkdirAll(filepath.Dir(markerPath), 0o755); err != nil {
		t.Fatalf("mkdir marker dir: %v", err)
	}
	if err := os.WriteFile(markerPath, []byte(marker), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	return envRoot, workDir
}

func TestShouldReusePriorWorkdirNamespaceIsolation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	envRoot, workDir := writeNamespaceReuseWorkdir(t, root, namespaceWorkdirFixture{
		workspaceID: "ws-leader", issueID: "issue-leader", agentID: "agent-leader",
		provenanceNS: reuseNSPersonal, markerNS: reuseNSPersonal,
		includeProvNS: true, includeMarkerNS: true,
	})

	task := leaderReuseTestTask("task-tenant")
	task.PriorWorkDir = workDir
	task.ExecutionNamespace = reuseNSPersonal
	if got, ok := shouldReusePriorWorkdir(task, nil, root); !ok || got == "" {
		t.Fatal("same-namespace reuse was rejected")
	}

	// Personal -> tenant scope/transfer with the same workspace, agent, issue,
	// and workdir must not reuse the old namespace's directory.
	cross := task
	cross.ExecutionNamespace = reuseNSTenant
	if _, ok := shouldReusePriorWorkdir(cross, nil, root); ok {
		t.Fatal("cross-namespace reuse was accepted")
	}

	// A legacy task without a namespace must not enter a namespaced root.
	legacy := task
	legacy.ExecutionNamespace = ""
	if _, ok := shouldReusePriorWorkdir(legacy, nil, root); ok {
		t.Fatal("empty-namespace task reused a namespaced workdir")
	}
	// A namespaced task must not enter an empty-namespace root either.
	_ = envRoot
}

func TestShouldReusePriorWorkdirLegacyRootRecordCompatibility(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// root.json carries the namespace, while provenance/marker resemble older
	// builds that did not yet write execution_namespace.
	_, workDir := writeNamespaceReuseWorkdir(t, root, namespaceWorkdirFixture{
		workspaceID: "ws-leader", issueID: "issue-leader", agentID: "agent-leader",
		provenanceNS: reuseNSTenant, markerNS: "",
		includeProvNS: false, includeMarkerNS: false,
	})
	task := leaderReuseTestTask("task-legacy-root")
	task.PriorWorkDir = workDir
	task.ExecutionNamespace = reuseNSTenant
	if _, ok := shouldReusePriorWorkdir(task, nil, root); !ok {
		t.Fatal("legacy workdir whose root.json namespace matches was rejected")
	}
	task.ExecutionNamespace = reuseNSPersonal
	if _, ok := shouldReusePriorWorkdir(task, nil, root); ok {
		t.Fatal("legacy workdir was reused across namespaces")
	}
	task.ExecutionNamespace = ""
	if _, ok := shouldReusePriorWorkdir(task, nil, root); ok {
		t.Fatal("empty-namespace task reused a namespaced legacy workdir")
	}
}

func TestShouldReusePriorWorkdirNamespaceFailsClosedOnMissingOrMalformedRecords(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, root string)
	}{
		{
			name: "missing root record",
			damage: func(t *testing.T, root string) {
				if err := os.RemoveAll(filepath.Join(root, ".task_roots")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "malformed root record",
			damage: func(t *testing.T, root string) {
				records, err := filepath.Glob(filepath.Join(root, ".task_roots", "*", "root.json"))
				if err != nil || len(records) == 0 {
					t.Fatalf("locate root records: %v (%d)", err, len(records))
				}
				for _, record := range records {
					if err := os.WriteFile(record, []byte("{not-json"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			_, workDir := writeNamespaceReuseWorkdir(t, root, namespaceWorkdirFixture{
				workspaceID: "ws-leader", issueID: "issue-leader", agentID: "agent-leader",
				provenanceNS: reuseNSTenant, markerNS: "",
				includeProvNS: false, includeMarkerNS: false,
			})
			tc.damage(t, root)
			task := leaderReuseTestTask("task-damaged")
			task.PriorWorkDir = workDir
			task.ExecutionNamespace = reuseNSTenant
			if _, ok := shouldReusePriorWorkdir(task, nil, root); ok {
				t.Fatal("reuse accepted without a valid namespace record")
			}
		})
	}
}

func TestShouldReusePriorWorkdirNamespaceRejectsPartialOrMismatchedMarker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		provNS       string
		includeProv  bool
		markerNS     string
		includeMarks bool
		taskNS       string
	}{
		{"mismatched provenance", reuseNSPersonal, true, reuseNSTenant, true, reuseNSTenant},
		{"mismatched marker", reuseNSTenant, true, reuseNSPersonal, true, reuseNSTenant},
		{"provenance without marker namespace", reuseNSTenant, true, "", false, reuseNSTenant},
		{"marker without provenance namespace", "", false, reuseNSTenant, true, reuseNSTenant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			_, workDir := writeNamespaceReuseWorkdir(t, root, namespaceWorkdirFixture{
				workspaceID: "ws-leader", issueID: "issue-leader", agentID: "agent-leader",
				provenanceNS: tc.provNS, markerNS: tc.markerNS,
				includeProvNS: tc.includeProv, includeMarkerNS: tc.includeMarks,
			})
			task := leaderReuseTestTask("task-partial")
			task.PriorWorkDir = workDir
			task.ExecutionNamespace = tc.taskNS
			if _, ok := shouldReusePriorWorkdir(task, nil, root); ok {
				t.Fatal("reuse accepted with mismatched or partial namespace records")
			}
		})
	}
}

func TestShouldReusePriorWorkdirEmptyNamespaceRejectsNamespacedRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	envRoot := filepath.Join(root, "ws-leader", "12345678")
	workDir := filepath.Join(envRoot, "workdir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// New-style namespace fields are present and empty, while the task asks for
	// a tenant namespace: reuse must fail closed.
	writeLeaderTaskMarker(t, workDir, "agent-leader", "issue-leader")
	writeLeaderManagedEnvProvenance(t, workDir, "ws-leader", "issue-leader", "agent-leader")
	task := leaderReuseTestTask("task-empty-root")
	task.PriorWorkDir = workDir
	task.ExecutionNamespace = reuseNSTenant
	if _, ok := shouldReusePriorWorkdir(task, nil, root); ok {
		t.Fatal("namespaced task reused an empty-namespace root without a matching record")
	}
}

func TestShouldReusePriorLocalWorktreeRootNamespaceIsolation(t *testing.T) {
	t.Parallel()
	workspacesRoot := t.TempDir()
	repoDir := t.TempDir()
	resolvedRepo, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		resolvedRepo = repoDir
	}
	envRoot, err := execenv.ResolveRootDir(execenv.RootDirParams{
		ExecutionNamespace: reuseNSPersonal,
		WorkspacesRoot:     workspacesRoot,
		WorkspaceID:        "ws-1",
		WorkspaceSlug:      "ws-one",
		TaskID:             "task-one",
		IssueIdentifier:    "MUL-1",
	})
	if err != nil {
		t.Fatalf("resolve worktree root: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(envRoot, execenv.LocalWorktreeDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProv := func(ns string) {
		if err := execenv.WriteManagedEnvProvenance(envRoot, execenv.ManagedEnvProvenance{
			WorkspaceID: "ws-1", ExecutionNamespace: ns, IssueID: "issue-1",
			AgentID: "agent-1", LocalWorktreeSource: resolvedRepo,
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeProv(reuseNSPersonal)
	assign := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repoDir, DaemonID: "d1", ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  repoDir,
		RealPath: resolvedRepo,
	}
	task := Task{
		ID: "task-2", WorkspaceID: "ws-1", IssueID: "issue-1", AgentID: "agent-1",
		ExecutionNamespace: reuseNSPersonal,
		PriorWorkDir:       filepath.Join(envRoot, execenv.LocalWorktreeDirName),
	}
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(task, assign, workspacesRoot); !ok {
		t.Fatal("same-namespace local worktree reuse was rejected")
	}
	cross := task
	cross.ExecutionNamespace = reuseNSTenant
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(cross, assign, workspacesRoot); ok {
		t.Fatal("cross-namespace local worktree reuse was accepted")
	}

	// Legacy provenance without the field still matches via root.json.
	writeProv("")
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(task, assign, workspacesRoot); !ok {
		t.Fatal("legacy local worktree root with matching root.json namespace was rejected")
	}
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(cross, assign, workspacesRoot); ok {
		t.Fatal("legacy local worktree root reused across namespaces")
	}
}

func TestRunTaskCrossNamespaceFollowUpGetsFreshWorkdir(t *testing.T) {
	d, _, cleanup := newLeaderReuseTestDaemon(t)
	defer cleanup()

	first := leaderReuseTestTask("task-first")
	first.ExecutionNamespace = reuseNSPersonal
	firstResult, err := d.runTask(context.Background(), first, "claude", 0, d.logger)
	if err != nil {
		t.Fatalf("first runTask: %v", err)
	}
	if firstResult.WorkDir == "" {
		t.Fatalf("first result missing workdir: %+v", firstResult)
	}

	// Same workspace/agent/issue, but expanded/transferred tenant namespace.
	cross := leaderReuseTestTask("task-cross-ns")
	cross.ExecutionNamespace = reuseNSTenant
	cross.PriorWorkDir = firstResult.WorkDir
	cross.PriorSessionID = firstResult.SessionID
	crossResult, err := d.runTask(context.Background(), cross, "claude", 0, d.logger)
	if err != nil {
		t.Fatalf("cross-namespace runTask: %v", err)
	}
	if sameDir(t, crossResult.WorkDir, firstResult.WorkDir) {
		t.Fatalf("cross-namespace task reused old workdir %q", firstResult.WorkDir)
	}
	if crossResult.EnvRoot == firstResult.EnvRoot {
		t.Fatalf("cross-namespace task reused old env root %q", firstResult.EnvRoot)
	}

	// A follow-up in the new namespace still reuses its own directory.
	same := leaderReuseTestTask("task-same-ns")
	same.ExecutionNamespace = reuseNSTenant
	same.PriorWorkDir = crossResult.WorkDir
	same.PriorSessionID = crossResult.SessionID
	sameResult, err := d.runTask(context.Background(), same, "claude", 0, d.logger)
	if err != nil {
		t.Fatalf("same-namespace runTask: %v", err)
	}
	if !sameDir(t, sameResult.WorkDir, crossResult.WorkDir) {
		t.Fatalf("same-namespace follow-up WorkDir = %q, want reused %q", sameResult.WorkDir, crossResult.WorkDir)
	}
}

func TestRunTaskTenantModeStillRefusesMissingExecutionNamespace(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	d, _, cleanup := newLeaderReuseTestDaemon(t)
	defer cleanup()

	task := leaderReuseTestTask("task-tenant-missing")
	task.ExecutionNamespace = ""
	_, err := d.runTask(context.Background(), task, "claude", 0, d.logger)
	if err == nil || !strings.Contains(err.Error(), "tenant mode requires execution_namespace") {
		t.Fatalf("runTask error = %v, want tenant-mode namespace refusal", err)
	}
}
