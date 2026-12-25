package execenv

import (
	"path/filepath"
	"strings"
	"testing"
)

func stopStateTestFiles(workDir string) []string {
	return []string{
		filepath.Join(workDir, ".multica-stop-state.json"),
		filepath.Join(workDir, ".multica-stop-state.json.tmp-12345-7"),
		// Legacy double-dot crash leftovers must also stay out of snapshots.
		filepath.Join(workDir, "..multica-stop-state.json.tmp-12345-8"),
	}
}

// The platform stop-state file and its atomic-write temp siblings are daemon
// bookkeeping, never user work. A turn without agent commits still delivers
// real files but must leave stop-state out of the auto-commit.
func TestFinalizeAutoCommitExcludesStopStateFiles(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	wt := prepareTurn(t, repo, "MUL-10001", turnOneTask)
	for _, path := range stopStateTestFiles(wt.WorkDir) {
		writeFile(t, path, `{"stop_reason":"recent_snapshot"}`+"\n")
	}
	writeFile(t, filepath.Join(wt.WorkDir, "agent.txt"), "uncommitted work\n")

	outcome := finalizeOK(t, wt)
	if !outcome.AutoCommitted || outcome.LeftoverRef != "" {
		t.Fatalf("AutoCommitted = %v, LeftoverRef = %q; want the work committed onto the branch", outcome.AutoCommitted, outcome.LeftoverRef)
	}
	if got := gitRun(t, repo, "show", wt.Branch+":agent.txt"); got != "uncommitted work" {
		t.Errorf("agent.txt on the branch = %q", got)
	}
	files := gitRun(t, repo, "log", "--format=", "--name-only", wt.BaseCommit+".."+wt.Branch)
	if strings.Contains(files, ".multica-stop-state.json") {
		t.Fatalf("stop-state files were committed onto the branch: %q", files)
	}
}

// On a committed turn the leftovers are saved under the hidden ref. Stop-state
// files must not enter the leftover commit either, while genuine leftovers do.
func TestFinalizeLeftoversExcludeStopStateFiles(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	wt := prepareTurn(t, repo, "MUL-10001", turnOneTask)
	writeFile(t, filepath.Join(wt.WorkDir, "doc.md"), "intended\n")
	gitRun(t, wt.Path, "add", "doc.md")
	gitRun(t, wt.Path, "commit", "-m", "docs: intended change")
	for _, path := range stopStateTestFiles(wt.WorkDir) {
		writeFile(t, path, `{"stop_reason":"recent_snapshot"}`+"\n")
	}
	writeFile(t, filepath.Join(wt.WorkDir, "scratch.txt"), "scratch\n")

	outcome := finalizeOK(t, wt)
	requireLeftovers(t, repo, outcome, wt.Branch, map[string]string{"scratch.txt": "scratch"})
	if got := gitRun(t, repo, "ls-tree", "-r", "--name-only", outcome.LeftoverRef); strings.Contains(got, ".multica-stop-state.json") {
		t.Fatalf("stop-state files entered the leftover commit: %v", got)
	}
}
