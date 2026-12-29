package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/progressguard"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func initEvidenceGitRepo(t *testing.T) string {
	t.Helper()
	return initEvidenceGitRepoAt(t, t.TempDir())
}

func initEvidenceGitRepoAt(t *testing.T, dir string) string {
	t.Helper()
	requireGit(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	runGitTest(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.txt\n"), 0o644); err != nil {
		t.Fatalf("write gitignore: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-q", "-m", "seed")
	return dir
}

func newEvidenceProgress(t *testing.T, workDir string, cfg progressEvidenceConfig) *runProgress {
	t.Helper()
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureEvidence(cfg)
	p.configure(progressguard.DefaultPolicy(15*time.Minute), workDir, true)
	return p
}

// AC-R02: non-write-tool change forms (Bash heredoc/cat, python, sed, git
// commit) show up as worktree or commit evidence and keep a run alive past the
// 45 minute point as long as real changes keep arriving.
func TestProgressEvidenceBashWorktreeAndCommit(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newEvidenceProgress(t, repo, progressEvidenceConfig{})
	if p.evidenceCount != 0 {
		t.Fatalf("baseline evidence count = %d, want 0", p.evidenceCount)
	}

	// At 20m a Bash-style write creates a new tracked path.
	if err := os.WriteFile(filepath.Join(repo, "generated.go"), []byte("package generated\n"), 0o644); err != nil {
		t.Fatalf("write generated.go: %v", err)
	}
	result := tickAt(p, 20*time.Minute)
	if result.Cancel {
		t.Fatalf("cancel at 20m despite worktree change: %+v", result)
	}
	if p.evidenceCount != 1 || p.effectiveEvidenceKind != evidenceKindWorktreeChange {
		t.Fatalf("after worktree write: count=%d kind=%q, want 1/%q", p.evidenceCount, p.effectiveEvidenceKind, evidenceKindWorktreeChange)
	}
	if p.lastEffectiveWall.Before(testWallBase.Add(20 * time.Minute)) {
		t.Fatalf("last effective = %v, want >= 20m", p.lastEffectiveWall)
	}

	// Polling the same state again is not new progress.
	result = tickAt(p, 25*time.Minute)
	if p.evidenceCount != 1 || result.Strike != 0 {
		t.Fatalf("duplicate snapshot: count=%d strike=%d, want 1/0", p.evidenceCount, result.Strike)
	}

	// A Bash-run git commit at 30m advances HEAD and counts as commit evidence.
	if err := os.WriteFile(filepath.Join(repo, "generated.go"), []byte("package generated\n\nconst V = 2\n"), 0o644); err != nil {
		t.Fatalf("rewrite generated.go: %v", err)
	}
	runGitTest(t, repo, "add", "generated.go")
	runGitTest(t, repo, "commit", "-q", "-m", "generate")
	result = tickAt(p, 30*time.Minute)
	if result.Cancel {
		t.Fatalf("cancel at 30m despite commit: %+v", result)
	}
	if p.evidenceCount != 2 || p.effectiveEvidenceKind != evidenceKindCommit {
		t.Fatalf("after commit: count=%d kind=%q, want 2/%q", p.evidenceCount, p.effectiveEvidenceKind, evidenceKindCommit)
	}

	// 45m from run start is only 15m after the commit-backed segment start, so
	// the run must not be cancelled.
	result = tickAt(p, 45*time.Minute)
	if result.Cancel {
		t.Fatalf("at 45m after recent commit: cancel=true, want false")
	}
	if strings.Contains(strings.Join(eventMessages(result), " "), "package generated") {
		t.Fatalf("events leaked file content: %+v", result.Events)
	}
}

// AC-R02/R03: sed/python-style rewrites of existing tracked files count as
// worktree changes, while a no-op rewrite does not.
func TestProgressEvidenceRewriteAndNoOp(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newEvidenceProgress(t, repo, progressEvidenceConfig{})
	path := filepath.Join(repo, "README.md")
	if err := os.WriteFile(path, []byte("seed changed\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if result := tickAt(p, 5*time.Minute); result.Cancel || p.evidenceCount != 1 {
		t.Fatalf("rewrite count=%d cancel=%v, want 1/false", p.evidenceCount, result.Cancel)
	}
	// Touching the same content again keeps the digest stable.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := os.Chtimes(path, info.ModTime().Add(time.Minute), info.ModTime().Add(time.Minute)); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	tickAt(p, 10*time.Minute)
	if p.evidenceCount != 1 {
		t.Fatalf("no-op rewrite advanced evidence count to %d, want 1", p.evidenceCount)
	}
}

// AC-R03: failed or unknown tool results, same-content rewrites, read-only
// success, checkpoints, build output, logs and ignored files never count as
// effective progress.
func TestProgressEvidenceNonProgressSignals(t *testing.T) {
	t.Run("failed and unknown writes", func(t *testing.T) {
		dir := t.TempDir()
		p := newEvidenceProgress(t, dir, progressEvidenceConfig{})
		path := filepath.Join(dir, "main.go")

		p.recordToolUse("Edit", "call-failed", map[string]any{"file_path": path}, time.Minute, testWallBase.Add(time.Minute))
		if err := os.WriteFile(path, []byte("failed content\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		ok, reason := p.recordToolResult("Edit", "call-failed", true, "", time.Minute, testWallBase.Add(time.Minute))
		if ok || reason != "write_failed" || p.evidenceCount != 0 {
			t.Fatalf("failed write: ok=%v reason=%q count=%d", ok, reason, p.evidenceCount)
		}

		p.recordToolUse("Edit", "call-unknown", map[string]any{"file_path": path}, 2*time.Minute, testWallBase.Add(2*time.Minute))
		if err := os.WriteFile(path, []byte("unknown status content\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		ok, reason = p.recordToolResult("Edit", "call-unknown", false, "some_new_status", 2*time.Minute, testWallBase.Add(2*time.Minute))
		if ok || reason != "write_unconfirmed" || p.evidenceCount != 0 {
			t.Fatalf("unknown write: ok=%v reason=%q count=%d", ok, reason, p.evidenceCount)
		}

		p.recordToolUse("Write", "call-same", map[string]any{"file_path": path}, 3*time.Minute, testWallBase.Add(3*time.Minute))
		ok, reason = p.recordToolResult("Write", "call-same", false, "completed", 3*time.Minute, testWallBase.Add(3*time.Minute))
		if ok || reason != "content_unchanged" || p.evidenceCount != 0 {
			t.Fatalf("same-content write: ok=%v reason=%q count=%d", ok, reason, p.evidenceCount)
		}

		// Read-only tools never create pending writes regardless of success.
		p.recordToolUse("Read", "call-read", map[string]any{"file_path": path}, 4*time.Minute, testWallBase.Add(4*time.Minute))
		if ok, reason := p.recordToolResult("Read", "call-read", false, "completed", 4*time.Minute, testWallBase.Add(4*time.Minute)); ok {
			t.Fatalf("read-only tool counted as progress: %q", reason)
		}
		tickAt(p, 5*time.Minute)
		if p.evidenceCount != 0 {
			t.Fatalf("non-progress signals advanced evidence count to %d", p.evidenceCount)
		}
	})

	t.Run("build artifacts logs ignored files checkpoint", func(t *testing.T) {
		repo := initEvidenceGitRepo(t)
		p := newEvidenceProgress(t, repo, progressEvidenceConfig{})
		files := map[string]string{
			"ignored.txt":            "ignored\n",
			"dist/app.js":            "bundle\n",
			"build/out.js":           "build\n",
			"coverage/coverage.out":  "coverage\n",
			"tmp/scratch.txt":        "tmp\n",
			"artifacts/report.json":  "{}",
			"debug.log":              "log line\n",
			".multica-progress.json": `{"bad":true}`,
		}
		for rel, content := range files {
			full := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", rel, err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatalf("write %s: %v", rel, err)
			}
		}
		tickAt(p, 10*time.Minute)
		if p.evidenceCount != 0 {
			t.Fatalf("excluded/ignored changes advanced evidence count to %d (kind=%q)", p.evidenceCount, p.effectiveEvidenceKind)
		}
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("real source change\n"), 0o644); err != nil {
			t.Fatalf("write README: %v", err)
		}
		tickAt(p, 20*time.Minute)
		if p.evidenceCount != 1 || p.effectiveEvidenceKind != evidenceKindWorktreeChange {
			t.Fatalf("tracked source change: count=%d kind=%q, want 1/%q", p.evidenceCount, p.effectiveEvidenceKind, evidenceKindWorktreeChange)
		}
	})
}

// AC-R04: authorization admits only the current workdir and same-workspace,
// same-agent, managed, unoccupied peer workdirs; other agents, other
// workspaces, home and tmp paths, and symlink escapes are rejected and counted
// without logging the rejected path or content.
func TestProgressEvidenceAuthorizationRoots(t *testing.T) {
	base := t.TempDir()
	workspaces := filepath.Join(base, "workspaces")
	wsSeg := "ws-a"
	mkEnv := func(task string) (envRoot, workdir string) {
		envRoot = filepath.Join(workspaces, wsSeg, task)
		workdir = filepath.Join(envRoot, "workdir")
		if err := os.MkdirAll(workdir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", workdir, err)
		}
		return envRoot, workdir
	}
	writeProv := func(envRoot, wsID, agentID string) {
		if err := execenv.WriteManagedEnvProvenance(envRoot, execenv.ManagedEnvProvenance{WorkspaceID: wsID, AgentID: agentID}); err != nil {
			t.Fatalf("write provenance: %v", err)
		}
	}
	_, currentWorkdir := mkEnv("task-current")
	writeProv(filepath.Join(workspaces, wsSeg, "task-current"), "ws-1", "agent-1")

	peerEnv, peerWorkdir := mkEnv("task-peer")
	writeProv(peerEnv, "ws-1", "agent-1")

	otherAgentEnv, otherAgentWorkdir := mkEnv("task-other-agent")
	writeProv(otherAgentEnv, "ws-1", "agent-2")

	otherWSEnv, otherWSWorkdir := mkEnv("task-other-ws")
	writeProv(otherWSEnv, "ws-2", "agent-1")

	occupiedEnv, occupiedWorkdir := mkEnv("task-occupied")
	writeProv(occupiedEnv, "ws-1", "agent-1")

	// A symlink inside the current workdir escapes to an outside directory.
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	escapeLink := filepath.Join(currentWorkdir, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Hold the env root lock for the occupied peer before the progress tracker
	// seeds its authorized roots. Root enumeration excludes only peers whose
	// lock is held, so the lock must be in place before construction for the
	// first roots assertion to exercise occupied-peer exclusion.
	wsRoot, err := os.OpenRoot(workspaces)
	if err != nil {
		t.Fatalf("open workspaces root: %v", err)
	}
	defer wsRoot.Close()
	claim, _, err := execenv.LockEnvRootForReuse(wsRoot, filepath.ToSlash(filepath.Join(wsSeg, "task-occupied")), occupiedEnv)
	if err != nil || claim == nil {
		t.Fatalf("lock occupied env root: claim=%v err=%v", claim, err)
	}
	defer claim.Release()

	p := newEvidenceProgress(t, currentWorkdir, progressEvidenceConfig{
		WorkspacesRoot: workspaces,
		WorkspaceID:    "ws-1",
		AgentID:        "agent-1",
	})
	if len(p.evidenceRoots) < 2 {
		t.Fatalf("authorized roots = %d, want current + unoccupied peer", len(p.evidenceRoots))
	}
	for _, root := range p.evidenceRoots {
		if root.path == peerEnv {
			t.Fatalf("env root itself should not be an authorized root")
		}
		if root.path == occupiedWorkdir || root.path == otherAgentWorkdir || root.path == otherWSWorkdir {
			t.Fatalf("unauthorized root admitted: %s", root.path)
		}
	}

	writeAndConfirm := func(callID, target string, at time.Duration, secret string, materialize bool) (bool, string) {
		p.recordToolUse("Write", callID, map[string]any{"file_path": target}, at, testWallBase.Add(at))
		if materialize {
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return false, "mkdir_failed"
			}
			if err := os.WriteFile(target, []byte(secret), 0o644); err != nil {
				return false, "write_failed"
			}
		}
		return p.recordToolResult("Write", callID, false, "completed", at, testWallBase.Add(at))
	}

	allowedCases := []string{
		filepath.Join(currentWorkdir, "src", "current.go"),
		filepath.Join(peerWorkdir, "src", "peer.go"),
	}
	for i, target := range allowedCases {
		at := time.Duration(i+1) * time.Minute
		ok, reason := writeAndConfirm("ok-"+string(rune('a'+i)), target, at, "SECRET_ALLOWED_"+string(rune('a'+i)), true)
		if !ok || reason != "progress_recorded" {
			t.Fatalf("authorized target %s: ok=%v reason=%q", target, ok, reason)
		}
	}

	// Refresh roots after the lock is held so the occupied peer is excluded.
	p.mu.Lock()
	p.evidenceRootsAt = time.Time{}
	p.mu.Unlock()

	deniedCases := []struct {
		name        string
		target      string
		materialize bool
	}{
		{"other agent", filepath.Join(otherAgentWorkdir, "x.go"), true},
		{"other workspace", filepath.Join(otherWSWorkdir, "x.go"), true},
		{"occupied peer", filepath.Join(occupiedWorkdir, "x.go"), true},
		{"outside workdir", filepath.Join(outside, "x.go"), true},
		{"home", filepath.Join(os.Getenv("HOME"), "multica-evidence-denied-test.txt"), false},
		{"tmp", filepath.Join(os.TempDir(), "multica-evidence-denied-test.txt"), false},
		{"symlink escape", filepath.Join(escapeLink, "x.go"), true},
	}
	before := p.ignoredEvidence
	for i, tc := range deniedCases {
		at := time.Duration(10+i) * time.Minute
		ok, _ := writeAndConfirm("denied-"+string(rune('a'+i)), tc.target, at, "SECRET_DENIED_"+string(rune('a'+i)), tc.materialize)
		if ok {
			t.Fatalf("unauthorized target accepted (%s): %s", tc.name, tc.target)
		}
	}
	if p.ignoredEvidence <= before {
		t.Fatalf("ignored evidence counter did not advance: before=%d after=%d", before, p.ignoredEvidence)
	}
	if p.evidenceCount != len(allowedCases) {
		t.Fatalf("evidence count = %d, want %d", p.evidenceCount, len(allowedCases))
	}
	if got := p.ignoredReasons["outside_authorized_root"]; got < len(deniedCases) {
		t.Fatalf("outside_authorized_root ignored count = %d, want >= %d", got, len(deniedCases))
	}
	for reason := range p.ignoredReasons {
		if strings.Contains(reason, "SECRET") || strings.Contains(reason, "x.go") || strings.Contains(reason, "/tmp") {
			t.Fatalf("ignored reason leaked a path or content: %q", reason)
		}
	}
	snap := p.telemetry(15 * time.Minute)
	if snap.IgnoredEvidenceCount == 0 || snap.EvidenceCount != len(allowedCases) {
		t.Fatalf("telemetry snapshot = %+v", snap)
	}
}

// AC-R05/R15: long read-only work never advances progress, tool-wait liveness
// is separate from progress and cannot pause the timer in V1, and 45 minutes
// without authorized-root change still cancels.
func TestProgressEvidenceLongReadOnlyCancelledAt45m(t *testing.T) {
	if progressToolWaitPauseCandidate {
		t.Fatal("tool-wait pause candidate must stay disabled in V1")
	}
	dir := t.TempDir()
	p := newEvidenceProgress(t, dir, progressEvidenceConfig{})
	for minute := 1; minute <= 45; minute++ {
		at := time.Duration(minute) * time.Minute
		p.noteLiveness(at, testWallBase.Add(at), "tool_wait", false)
		result := tickAt(p, at)
		if minute < 45 && result.Cancel {
			t.Fatalf("cancelled early at %dm", minute)
		}
		if minute == 45 {
			if !result.Cancel {
				t.Fatalf("read-only run with no authorized-root change was not cancelled at 45m")
			}
			if result.Trigger != progressguard.TriggerHardCeiling && result.Trigger != progressguard.TriggerNoProgress {
				t.Fatalf("cancel trigger = %q", result.Trigger)
			}
		}
	}
	if p.evidenceCount != 0 {
		t.Fatalf("read-only run recorded %d evidence events", p.evidenceCount)
	}
	if p.lastEffectiveWall.After(testWallBase) {
		t.Fatalf("liveness advanced effective progress to %v", p.lastEffectiveWall)
	}
	snap := p.telemetry(45 * time.Minute)
	if snap.LivenessState != "tool_wait" || snap.LivenessAt == nil {
		t.Fatalf("liveness telemetry missing: %+v", snap)
	}
}

// AC-R03/R05: a checkpoint marked blocked never extends the ceiling and a
// valid checkpoint at K=0 does not delay cancellation.
func TestProgressEvidenceBlockedCheckpointDoesNotExtend(t *testing.T) {
	dir := t.TempDir()
	p := newEvidenceProgress(t, dir, progressEvidenceConfig{})
	fields := checkpointFields()
	fields["status"] = "blocked"
	fields["blocked_reason"] = "waiting for human decision"
	fields["updated_at"] = testWallBase.Add(20 * time.Minute).Format(time.RFC3339)
	writeCheckpointFile(t, dir, checkpointJSON(t, fields))
	result := tickAt(p, 20*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled on blocked checkpoint tick")
	}
	if !p.blockedState {
		t.Fatalf("blocked checkpoint did not set blocked state")
	}
	if p.evidenceCount != 0 {
		t.Fatalf("blocked checkpoint advanced evidence count to %d", p.evidenceCount)
	}
	// A blocked checkpoint must not shift the 45m hard ceiling or extensions.
	if got := p.policy.HardCeiling(); got != 45*time.Minute {
		t.Fatalf("hard ceiling = %v, want 45m", got)
	}
	for minute := 21; minute <= 45; minute++ {
		at := time.Duration(minute) * time.Minute
		result = tickAt(p, at)
		if minute == 45 && !result.Cancel {
			t.Fatalf("blocked checkpoint delayed cancellation past 45m")
		}
	}
}

func TestEvidenceExcludedPathTable(t *testing.T) {
	excluded := []string{
		".git/index",
		"node_modules/pkg/index.js",
		".next/build.js",
		"dist/app.js",
		"build/out",
		"coverage/lcov.info",
		"tmp/file.txt",
		"artifacts/report.json",
		"debug.log",
		"SUB/DEBUG.LOG",
		".multica-progress.json",
		".multica/daemon_task_context.json",
	}
	for _, path := range excluded {
		if !evidenceExcludedPath(path) {
			t.Errorf("expected excluded: %s", path)
		}
	}
	included := []string{"main.go", "src/app.ts", "docs/readme.md", "internal/logger/logger.go"}
	for _, path := range included {
		if evidenceExcludedPath(path) {
			t.Errorf("expected included: %s", path)
		}
	}
}

func TestParsePorcelainStatus(t *testing.T) {
	out := " M main.go\x00?? new file.txt\x00R  renamed.go\x00old.go\x00 D gone.go\x00"
	entries := parsePorcelainStatus(out)
	if len(entries) != 4 {
		t.Fatalf("entries = %+v, want 4", entries)
	}
	want := []porcelainEntry{
		{xy: " M", path: "main.go"},
		{xy: "??", path: "new file.txt"},
		{xy: "R ", path: "renamed.go"},
		{xy: " D", path: "gone.go"},
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entry %d = %+v, want %+v", i, entries[i], want[i])
		}
	}
	if got := parsePorcelainStatus(""); got != nil {
		t.Fatalf("empty parse = %+v, want nil", got)
	}
}

// Regression (I74-294): a non-git workdir root with verification artifacts
// written to subdirectories counts as progress when content actually changes.
// Repeated polls, same-content rewrites, mtime-only touches and reverts to an
// earlier tree state never count.
func TestProgressEvidenceNonGitRootArtifactsInSubdirectory(t *testing.T) {
	root := t.TempDir()
	p := newEvidenceProgress(t, root, progressEvidenceConfig{})

	evidenceDir := filepath.Join(root, "t16u-rerun-evidence")
	report := filepath.Join(evidenceDir, "verification-report.md")
	logPath := filepath.Join(evidenceDir, "go-test.log")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	write(report, "report v1\n")
	write(logPath, "--- PASS: TestA\n")
	result := tickAt(p, 20*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled despite new subdirectory artifacts: %+v", result)
	}
	if p.evidenceCount != 1 || p.effectiveEvidenceKind != evidenceKindArtifact {
		t.Fatalf("after subdirectory artifacts: count=%d kind=%q, want 1/%q", p.evidenceCount, p.effectiveEvidenceKind, evidenceKindArtifact)
	}
	if p.lastEffectiveWall.Before(testWallBase.Add(20 * time.Minute)) {
		t.Fatalf("last effective = %v, want >= 20m", p.lastEffectiveWall)
	}

	// Polling the same tree state again is not new progress.
	result = tickAt(p, 25*time.Minute)
	if result.Cancel || p.evidenceCount != 1 || result.Strike != 0 {
		t.Fatalf("duplicate snapshot: count=%d strike=%d cancel=%v, want 1/0/false", p.evidenceCount, result.Strike, result.Cancel)
	}

	// Rewriting the same content and touching mtime are not new progress.
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat log: %v", err)
	}
	if err := os.Chtimes(logPath, info.ModTime().Add(time.Minute), info.ModTime().Add(time.Minute)); err != nil {
		t.Fatalf("chtimes log: %v", err)
	}
	write(logPath, "--- PASS: TestA\n")
	result = tickAt(p, 30*time.Minute)
	if result.Cancel || p.evidenceCount != 1 {
		t.Fatalf("no-op rewrite: count=%d cancel=%v, want 1/false", p.evidenceCount, result.Cancel)
	}

	// A real content change counts as new artifact evidence.
	write(logPath, "--- PASS: TestA\n--- PASS: TestB\n")
	result = tickAt(p, 35*time.Minute)
	if result.Cancel || p.evidenceCount != 2 || p.effectiveEvidenceKind != evidenceKindArtifact {
		t.Fatalf("real log update: count=%d kind=%q cancel=%v, want 2/%q/false", p.evidenceCount, p.effectiveEvidenceKind, result.Cancel, evidenceKindArtifact)
	}

	// Reverting to the 20m tree state replays a seen digest and is not progress.
	write(logPath, "--- PASS: TestA\n")
	result = tickAt(p, 40*time.Minute)
	if result.Cancel || p.evidenceCount != 2 {
		t.Fatalf("reverted tree: count=%d cancel=%v, want 2/false", p.evidenceCount, result.Cancel)
	}

	// Fresh artifacts at the 45m mark start a new segment instead of cancelling.
	write(report, "report v2\n")
	result = tickAt(p, 45*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled at 45m despite real artifact change: %+v", result)
	}
	if p.evidenceCount != 3 || p.effectiveEvidenceKind != evidenceKindArtifact {
		t.Fatalf("fresh report: count=%d kind=%q, want 3/%q", p.evidenceCount, p.effectiveEvidenceKind, evidenceKindArtifact)
	}
	if strings.Contains(strings.Join(eventMessages(result), " "), "report v2") ||
		strings.Contains(strings.Join(eventMessages(result), " "), "--- PASS") {
		t.Fatalf("events leaked artifact content: %+v", result.Events)
	}
	result = tickAt(p, 50*time.Minute)
	if result.Cancel || p.evidenceCount != 3 || result.Strike != 0 {
		t.Fatalf("after accepted artifact: count=%d strike=%d cancel=%v, want 3/0/false", p.evidenceCount, result.Strike, result.Cancel)
	}
}

// Regression (I74-294): a non-git workdir root can contain a nested git
// worktree next to verification outputs. Real nested worktree changes and
// commits count, while clean polls and ignored nested outputs do not.
func TestProgressEvidenceNestedWorktreeUnderNonGitRoot(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	nested := filepath.Join(root, "t16u-resolved")
	initEvidenceGitRepoAt(t, nested)
	evidenceDir := filepath.Join(root, "t16u-rerun-evidence")
	report := filepath.Join(evidenceDir, "verification-report.md")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	write(report, "report v1\n")

	p := newEvidenceProgress(t, root, progressEvidenceConfig{})
	result := tickAt(p, 5*time.Minute)
	if result.Cancel || p.evidenceCount != 0 {
		t.Fatalf("clean baseline: count=%d cancel=%v, want 0/false", p.evidenceCount, result.Cancel)
	}

	// Ignored nested files are excluded by the worktree scanner and nested
	// worktree contents are not re-counted by the artifact scanner.
	write(filepath.Join(nested, "ignored.txt"), "ignored\n")
	result = tickAt(p, 10*time.Minute)
	if result.Cancel || p.evidenceCount != 0 {
		t.Fatalf("ignored nested file: count=%d cancel=%v, want 0/false", p.evidenceCount, result.Cancel)
	}

	// A real nested worktree change counts.
	write(filepath.Join(nested, "src", "generated.go"), "package generated\n")
	result = tickAt(p, 15*time.Minute)
	if result.Cancel || p.evidenceCount != 1 || p.effectiveEvidenceKind != evidenceKindWorktreeChange {
		t.Fatalf("nested worktree change: count=%d kind=%q cancel=%v, want 1/%q/false", p.evidenceCount, p.effectiveEvidenceKind, result.Cancel, evidenceKindWorktreeChange)
	}

	// Polling the same nested state is not new progress.
	result = tickAt(p, 20*time.Minute)
	if result.Cancel || p.evidenceCount != 1 || result.Strike != 0 {
		t.Fatalf("duplicate nested poll: count=%d strike=%d cancel=%v, want 1/0/false", p.evidenceCount, result.Strike, result.Cancel)
	}

	// A commit in the nested worktree counts as commit evidence.
	write(filepath.Join(nested, "src", "generated.go"), "package generated\n\nconst V = 1\n")
	runGitTest(t, nested, "add", "src/generated.go")
	runGitTest(t, nested, "commit", "-q", "-m", "generate")
	result = tickAt(p, 25*time.Minute)
	if result.Cancel || p.evidenceCount != 2 || p.effectiveEvidenceKind != evidenceKindCommit {
		t.Fatalf("nested commit: count=%d kind=%q cancel=%v, want 2/%q/false", p.evidenceCount, p.effectiveEvidenceKind, result.Cancel, evidenceKindCommit)
	}

	// Root-level verification artifacts still count while the nested worktree
	// stays clean.
	write(report, "report v2\n")
	result = tickAt(p, 30*time.Minute)
	if result.Cancel || p.evidenceCount != 3 || p.effectiveEvidenceKind != evidenceKindArtifact {
		t.Fatalf("root artifact beside nested worktree: count=%d kind=%q cancel=%v, want 3/%q/false", p.evidenceCount, p.effectiveEvidenceKind, result.Cancel, evidenceKindArtifact)
	}
	result = tickAt(p, 35*time.Minute)
	if result.Cancel || p.evidenceCount != 3 {
		t.Fatalf("clean repeat: count=%d cancel=%v, want 3/false", p.evidenceCount, result.Cancel)
	}
}

// Regression (I74-294): unchanged non-git workdirs and failed or unconfirmed
// write-tool mutations never count as progress and still cancel at the 45m
// hard ceiling.
func TestProgressEvidenceNonGitRootNoActualChangeCancels(t *testing.T) {
	root := t.TempDir()
	reportDir := filepath.Join(root, "existing")
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		t.Fatalf("mkdir report dir: %v", err)
	}
	report := filepath.Join(reportDir, "report.md")
	if err := os.WriteFile(report, []byte("baseline report\n"), 0o644); err != nil {
		t.Fatalf("write baseline: %v", err)
	}
	p := newEvidenceProgress(t, root, progressEvidenceConfig{})

	info, err := os.Stat(report)
	if err != nil {
		t.Fatalf("stat baseline: %v", err)
	}
	if err := os.Chtimes(report, info.ModTime().Add(time.Minute), info.ModTime().Add(time.Minute)); err != nil {
		t.Fatalf("chtimes baseline: %v", err)
	}
	tickAt(p, 10*time.Minute)

	if err := os.WriteFile(report, []byte("baseline report\n"), 0o644); err != nil {
		t.Fatalf("rewrite same content: %v", err)
	}
	tickAt(p, 20*time.Minute)
	if p.evidenceCount != 0 {
		t.Fatalf("touch/same-content rewrite advanced evidence count to %d", p.evidenceCount)
	}

	// A failed write materializes new content but must not count through the
	// artifact scanner on the next poll.
	p.recordToolUse("Write", "failed-write", map[string]any{"file_path": report}, 30*time.Minute, testWallBase.Add(30*time.Minute))
	if err := os.WriteFile(report, []byte("FAILED_SECRET\n"), 0o644); err != nil {
		t.Fatalf("write failed content: %v", err)
	}
	if ok, reason := p.recordToolResult("Write", "failed-write", true, "failed", 30*time.Minute, testWallBase.Add(30*time.Minute)); ok || reason != "write_failed" {
		t.Fatalf("failed write: ok=%v reason=%q", ok, reason)
	}
	result := tickAt(p, 30*time.Minute)
	if result.Cancel || p.evidenceCount != 0 {
		t.Fatalf("failed write artifact: count=%d cancel=%v, want 0/false", p.evidenceCount, result.Cancel)
	}

	// An unconfirmed tool result behaves the same way.
	other := filepath.Join(root, "new", "output.txt")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatalf("mkdir other dir: %v", err)
	}
	p.recordToolUse("Write", "unknown-write", map[string]any{"file_path": other}, 35*time.Minute, testWallBase.Add(35*time.Minute))
	if err := os.WriteFile(other, []byte("UNKNOWN_SECRET\n"), 0o644); err != nil {
		t.Fatalf("write unknown content: %v", err)
	}
	if ok, reason := p.recordToolResult("Write", "unknown-write", false, "some_new_status", 35*time.Minute, testWallBase.Add(35*time.Minute)); ok || reason != "write_unconfirmed" {
		t.Fatalf("unknown write: ok=%v reason=%q", ok, reason)
	}
	result = tickAt(p, 35*time.Minute)
	if result.Cancel || p.evidenceCount != 0 {
		t.Fatalf("unconfirmed write artifact: count=%d cancel=%v, want 0/false", p.evidenceCount, result.Cancel)
	}

	for minute := 36; minute <= 45; minute++ {
		result = tickAt(p, time.Duration(minute)*time.Minute)
		if minute < 45 && result.Cancel {
			t.Fatalf("cancelled early at %dm", minute)
		}
	}
	if !result.Cancel {
		t.Fatalf("non-git workdir with no real change was not cancelled at 45m")
	}
	if p.evidenceCount != 0 {
		t.Fatalf("no-change run recorded %d evidence events", p.evidenceCount)
	}
	if msgs := strings.Join(eventMessages(result), " "); strings.Contains(msgs, "SECRET") {
		t.Fatalf("events leaked file content: %+v", result.Events)
	}
}

// Regression (I74-294): checkpoints in a non-git root keep the existing schema
// validation and extension behavior, and the checkpoint file itself never
// counts as artifact evidence.
func TestProgressEvidenceNonGitRootCheckpointSchemaValidation(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "evidence"), 0o755); err != nil {
		t.Fatalf("mkdir evidence: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "evidence", "report.md"), []byte("baseline\n"), 0o644); err != nil {
		t.Fatalf("write baseline artifact: %v", err)
	}
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}, root, true)

	invalidFields := checkpointFields()
	invalidFields["status"] = "paused"
	invalidFields["updated_at"] = testWallBase.Add(16 * time.Minute).Format(time.RFC3339)
	writeCheckpointFile(t, root, checkpointJSON(t, invalidFields))
	result := tickAt(p, 16*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled on invalid checkpoint tick: %+v", result)
	}
	if !hasEvent(result, "checkpoint_rejected") || eventAttr(result, "checkpoint_rejected", "reason") != "invalid_status" {
		t.Fatalf("invalid checkpoint schema not rejected with invalid_status: %+v", result.Events)
	}
	if p.evidenceCount != 0 || p.extensionsUsed != 0 {
		t.Fatalf("invalid checkpoint advanced state: count=%d extensions=%d", p.evidenceCount, p.extensionsUsed)
	}
	result = tickAt(p, 18*time.Minute)
	if result.Cancel || p.evidenceCount != 0 {
		t.Fatalf("invalid checkpoint file counted as artifact: count=%d cancel=%v", p.evidenceCount, result.Cancel)
	}

	validFields := checkpointFields()
	validFields["updated_at"] = testWallBase.Add(21 * time.Minute).Format(time.RFC3339)
	writeCheckpointFile(t, root, checkpointJSON(t, validFields))
	result = tickAt(p, 21*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled on valid checkpoint tick: %+v", result)
	}
	if !hasEvent(result, "checkpoint_accepted") || eventAttr(result, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("valid checkpoint not accepted with extension: %+v", result.Events)
	}
	if p.evidenceCount != 1 || p.effectiveEvidenceKind != evidenceKindCheckpoint || p.extensionsUsed != 1 {
		t.Fatalf("valid checkpoint state: count=%d kind=%q extensions=%d, want 1/%q/1", p.evidenceCount, p.effectiveEvidenceKind, p.extensionsUsed, evidenceKindCheckpoint)
	}

	writeCheckpointFile(t, root, []byte("{not json"))
	result = tickAt(p, 24*time.Minute)
	if result.Cancel {
		t.Fatalf("cancelled on malformed checkpoint tick: %+v", result)
	}
	if !hasEvent(result, "checkpoint_rejected") || eventAttr(result, "checkpoint_rejected", "reason") != "invalid_json" {
		t.Fatalf("malformed checkpoint not rejected with invalid_json: %+v", result.Events)
	}
	if p.evidenceCount != 1 {
		t.Fatalf("malformed checkpoint file counted as artifact: count=%d, want 1", p.evidenceCount)
	}
}
