package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	// The progress evidence kinds reported on telemetry and in structured logs.
	evidenceKindWriteTool      = "write_tool"
	evidenceKindWorktreeChange = "worktree_change"
	evidenceKindCommit         = "commit"
	evidenceKindCheckpoint     = "checkpoint"

	// maxEvidenceLedgerEntries bounds remembered evidence digests so a long run
	// cannot grow the daemon's memory without limit.
	maxEvidenceLedgerEntries = 512
	// maxCrossTaskEvidenceRoots bounds how many unoccupied peer workdirs one
	// run scans per tick.
	maxCrossTaskEvidenceRoots = 16
	// evidenceRootsRefreshInterval throttles re-enumerating peer workdirs.
	evidenceRootsRefreshInterval = time.Minute
	// evidenceGitTimeout bounds one git invocation per root.
	evidenceGitTimeout = 2 * time.Second
	// maxEvidenceFiles bounds how many changed files are fingerprinted per root.
	maxEvidenceFiles = 2000
	// maxEvidenceFileBytes bounds hashing of one oversized file.
	maxEvidenceFileBytes = 8 << 20
	// maxEvidenceTotalBytes bounds total file content hashed per root scan.
	maxEvidenceTotalBytes = 64 << 20
	// progressToolWaitPauseCandidate is the candidate tool-wait pause switch.
	// V1 keeps it disabled: a tool in flight does not pause the no-progress
	// timer, so a hung tool still reaches the 45 minute cancellation.
	progressToolWaitPauseCandidate = false
)

// progressEvidenceConfig supplies the provenance used to authorize peer
// workdirs: only same-workspace, same-agent, managed, unoccupied env roots
// are admitted. Empty values restrict evidence to the current workdir.
type progressEvidenceConfig struct {
	WorkspacesRoot string
	WorkspaceID    string
	AgentID        string
}

// progressEvidenceRoot is one authorized root admitted for progress evidence.
type progressEvidenceRoot struct {
	path    string
	envRoot string
	id      string
	current bool
}

// evidenceLedger remembers accepted and baseline digests (never file content)
// so a repeated or reverted tree state cannot be counted as new progress.
type evidenceLedger struct {
	seen  map[string]struct{}
	order []string
}

func newEvidenceLedger() *evidenceLedger {
	return &evidenceLedger{seen: map[string]struct{}{}}
}

// markSeen records a digest and returns true when it was already present.
func (l *evidenceLedger) markSeen(key string) bool {
	if l == nil || key == "" {
		return false
	}
	if _, ok := l.seen[key]; ok {
		return true
	}
	l.seen[key] = struct{}{}
	l.order = append(l.order, key)
	for len(l.order) > maxEvidenceLedgerEntries {
		oldest := l.order[0]
		l.order = l.order[1:]
		delete(l.seen, oldest)
	}
	return false
}

// evidenceSnapshot is the bounded summary of one authorized git worktree.
// Digest is a hash over HEAD, status entries and changed-file contents; no
// file contents, paths outside the root, or credentials leave the scanner.
type evidenceSnapshot struct {
	Digest   string
	Head     string
	Files    int
	Degraded bool
}

// configureEvidence installs the provenance used for authorization. It is
// safe to call before configure; roots are resolved lazily once the workdir is
// known.
func (p *runProgress) configureEvidence(cfg progressEvidenceConfig) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.evidenceCfg = cfg
	p.evidenceRoots = nil
	p.evidenceRootsAt = time.Time{}
}

// seedEvidenceBaselineLocked captures the starting tree state as the baseline
// without counting it as progress. Changes observed later count only when the
// digest differs from the baseline and has not been seen before.
func (p *runProgress) seedEvidenceBaselineLocked(awakeNow time.Duration, wallNow time.Time, result *progressTickResult) {
	if !p.armed || p.workDir == "" {
		return
	}
	p.refreshEvidenceRootsLocked(wallNow, true)
	if p.ledger == nil {
		p.ledger = newEvidenceLedger()
	}
	if p.rootDigests == nil {
		p.rootDigests = map[string]string{}
	}
	if p.rootHeads == nil {
		p.rootHeads = map[string]string{}
	}
	for _, root := range p.evidenceRoots {
		if _, ok := p.rootDigests[root.id]; ok {
			continue
		}
		snap, ok, err := p.scanRootEvidence(root.path)
		if err != nil || !ok {
			continue
		}
		p.rootDigests[root.id] = snap.Digest
		p.rootHeads[root.id] = snap.Head
		p.ledger.markSeen(root.id + "|" + snap.Digest)
	}
	_ = awakeNow
	_ = result
}

// scanRootEvidence calls the configured scanner (tests may replace it).
func (p *runProgress) scanRootEvidence(root string) (evidenceSnapshot, bool, error) {
	if p.evidenceScan != nil {
		return p.evidenceScan(root)
	}
	return scanWorktreeEvidence(root)
}

// refreshEvidenceRootsLocked rebuilds the authorized root set. It always
// admits the current run workdir and admits peer env roots only when their
// managed provenance names the same workspace and agent and no live execution
// holds the env root lock.
func (p *runProgress) refreshEvidenceRootsLocked(wallNow time.Time, force bool) {
	if !force && !p.evidenceRootsAt.IsZero() && wallNow.Sub(p.evidenceRootsAt) < evidenceRootsRefreshInterval && len(p.evidenceRoots) > 0 {
		return
	}
	p.evidenceRootsAt = wallNow.UTC()
	roots := make([]progressEvidenceRoot, 0, maxCrossTaskEvidenceRoots+1)
	seen := map[string]struct{}{}
	addRoot := func(path, envRoot, id string, current bool) {
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		roots = append(roots, progressEvidenceRoot{path: path, envRoot: envRoot, id: id, current: current})
	}
	if p.workDir != "" {
		current := p.workDir
		if resolved, err := util.ResolveSymlinks(current); err == nil {
			current = resolved
		} else if resolved := resolveSymlinksBestEffort(current); resolved != "" {
			current = resolved
		}
		addRoot(filepath.Clean(current), "", "current", true)
	}
	cfg := p.evidenceCfg
	if cfg.WorkspacesRoot == "" || cfg.WorkspaceID == "" || cfg.AgentID == "" {
		p.evidenceRoots = roots
		return
	}
	canonicalRoot, err := util.ResolveSymlinks(cfg.WorkspacesRoot)
	if err != nil {
		p.evidenceRoots = roots
		return
	}
	wsEntries, err := os.ReadDir(canonicalRoot)
	if err != nil {
		p.evidenceRoots = roots
		return
	}
	added := 0
	for _, wsEntry := range wsEntries {
		if !wsEntry.IsDir() || strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		wsPath := filepath.Join(canonicalRoot, wsEntry.Name())
		taskEntries, err := os.ReadDir(wsPath)
		if err != nil {
			continue
		}
		for _, taskEntry := range taskEntries {
			if added >= maxCrossTaskEvidenceRoots {
				break
			}
			if !taskEntry.IsDir() || strings.HasPrefix(taskEntry.Name(), ".") {
				continue
			}
			envRoot := filepath.Join(wsPath, taskEntry.Name())
			resolvedEnvRoot, err := util.ResolveSymlinks(envRoot)
			if err != nil || !isPathInside(canonicalRoot, resolvedEnvRoot) {
				continue
			}
			prov, err := execenv.ReadManagedEnvProvenance(resolvedEnvRoot)
			if err != nil || prov.ManagedBy != execenv.ManagedEnvProvenanceManagedBy ||
				prov.WorkspaceID != cfg.WorkspaceID || prov.AgentID != cfg.AgentID {
				continue
			}
			workDir := filepath.Join(resolvedEnvRoot, "workdir")
			info, err := os.Lstat(workDir)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			resolvedWorkDir, err := util.ResolveSymlinks(workDir)
			if err != nil || !isPathInside(resolvedEnvRoot, resolvedWorkDir) {
				continue
			}
			if _, ok := seen[resolvedWorkDir]; ok {
				continue
			}
			if execenv.EnvRootIsLocked(resolvedEnvRoot) {
				p.recordIgnoredEvidenceLocked("occupied_cross_task_root")
				continue
			}
			rel, err := filepath.Rel(canonicalRoot, resolvedEnvRoot)
			if err != nil || rel == "" {
				continue
			}
			digest := sha256.Sum256([]byte(rel))
			addRoot(resolvedWorkDir, resolvedEnvRoot, "cross:"+hex.EncodeToString(digest[:6]), false)
			added++
		}
	}
	p.evidenceRoots = roots
}

func isPathInside(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "" || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// pathWithinAuthorizedRoots reports whether target (already canonicalized as
// far as possible) lies in one of the authorized roots and is not the
// checkpoint file itself.
func (p *runProgress) pathWithinAuthorizedRootsLocked(target string, wallNow time.Time) bool {
	if target == "" {
		return false
	}
	canonical := resolveSymlinksBestEffort(target)
	if canonical == "" {
		return false
	}
	p.refreshEvidenceRootsLocked(wallNow, false)
	for _, root := range p.evidenceRoots {
		if isPathInside(root.path, canonical) {
			if sameCheckpointPath(canonical, "", p.workDir) || sameStopStatePath(canonical, p.workDir) {
				return false
			}
			return true
		}
	}
	return false
}

func (p *runProgress) recordIgnoredEvidenceLocked(reason string) {
	p.ignoredEvidence++
	if reason == "" {
		return
	}
	if p.ignoredReasons == nil {
		p.ignoredReasons = map[string]int{}
	}
	if len(p.ignoredReasons) < 16 {
		p.ignoredReasons[reason]++
	}
}

// recordEvidenceAcceptLocked is the single path that promotes new, confirmed
// evidence into effective progress. It starts a fresh segment and resets
// strikes; it never resets absolute budgets (self-reported token budget and
// the wall clock ceiling are tracked outside this state).
func (p *runProgress) recordEvidenceAcceptLocked(kind, rootID string, awakeNow time.Duration, wallNow time.Time, files int, degraded bool, result *progressTickResult) {
	p.evidenceCount++
	p.effectiveEvidenceKind = kind
	acceptedAt := wallNow.UTC()
	p.lastEvidenceAt = &acceptedAt
	p.applyConfirmedWriteLocked(awakeNow, wallNow)
	p.scheduleStopStateRefreshLocked(wallNow, true)
	if result != nil {
		result.Events = append(result.Events, progressLogEvent{
			Level: slog.LevelInfo,
			Msg:   "progress evidence accepted",
			Attrs: []any{
				"kind", kind,
				"root", rootID,
				"files", files,
				"degraded", degraded,
				"evidence_count", p.evidenceCount,
			},
		})
	}
}

// scanEvidenceLocked advances the worktree/commit evidence for every
// authorized root. The first snapshot of a root is its baseline; subsequent
// snapshots count only when the digest is new. Ignored and excluded files are
// filtered by the scanner and never appear in the digest.
func (p *runProgress) scanEvidenceLocked(awakeNow time.Duration, wallNow time.Time, result *progressTickResult) {
	if !p.armed || p.stopped || p.workDir == "" {
		return
	}
	p.refreshEvidenceRootsLocked(wallNow, false)
	if p.ledger == nil {
		p.ledger = newEvidenceLedger()
	}
	if p.rootDigests == nil {
		p.rootDigests = map[string]string{}
	}
	if p.rootHeads == nil {
		p.rootHeads = map[string]string{}
	}
	for _, root := range p.evidenceRoots {
		snap, ok, err := p.scanRootEvidence(root.path)
		if err != nil || !ok || snap.Digest == "" {
			continue
		}
		key := root.id + "|" + snap.Digest
		prevDigest, hasBaseline := p.rootDigests[root.id]
		prevHead := p.rootHeads[root.id]
		if !hasBaseline {
			p.rootDigests[root.id] = snap.Digest
			p.rootHeads[root.id] = snap.Head
			p.ledger.markSeen(key)
			continue
		}
		if prevDigest == snap.Digest {
			continue
		}
		p.rootDigests[root.id] = snap.Digest
		p.rootHeads[root.id] = snap.Head
		if p.ledger.markSeen(key) {
			p.recordIgnoredEvidenceLocked("duplicate_evidence")
			continue
		}
		kind := evidenceKindWorktreeChange
		if snap.Head != "" && snap.Head != prevHead {
			kind = evidenceKindCommit
		}
		p.recordEvidenceAcceptLocked(kind, root.id, awakeNow, wallNow, snap.Files, snap.Degraded, result)
	}
}

// noteLiveness records a separate liveness signal (tool in flight, model
// stream). It never advances effective progress and does not pause the guard
// while the tool-wait candidate remains disabled.
func (p *runProgress) noteLiveness(awakeNow time.Duration, wallNow time.Time, state string, blocked bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if state != "" {
		p.livenessState = state
	}
	wall := wallNow.UTC()
	p.livenessAt = &wall
	if blocked {
		p.blockedState = true
	}
	_ = awakeNow
}

// evidenceExcludedPath reports whether a repo-relative path is a build
// artifact, log, VCS metadata, daemon bookkeeping, or the checkpoint itself.
// Such paths never contribute to worktree evidence.
func evidenceExcludedPath(relPath string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(relPath))
	if cleaned == "." || cleaned == "" {
		return true
	}
	if cleaned == progressCheckpointRelPath() || cleaned == protocol.StopStateRelPath ||
		strings.HasPrefix(cleaned, protocol.StopStateRelPath+".tmp-") ||
		strings.HasPrefix(cleaned, "."+protocol.StopStateRelPath+".tmp-") {
		return true
	}
	if cleaned == ".multica" || strings.HasPrefix(cleaned, ".multica/") {
		return true
	}
	if strings.HasSuffix(strings.ToLower(cleaned), ".log") {
		return true
	}
	for _, segment := range strings.Split(cleaned, "/") {
		switch segment {
		case ".git", "node_modules", ".next", "dist", "build", "coverage", "tmp", "artifacts":
			return true
		}
	}
	return false
}

func progressCheckpointRelPath() string {
	return ".multica-progress.json"
}

// scanWorktreeEvidence computes a bounded digest for a git worktree rooted at
// root. A directory without a .git entry is not a worktree and reports ok
// false without invoking git.
func scanWorktreeEvidence(root string) (evidenceSnapshot, bool, error) {
	if root == "" {
		return evidenceSnapshot{}, false, nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return evidenceSnapshot{}, false, nil
	}
	head, err := runEvidenceGit(root, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		// A repository without commits has no HEAD; status still works.
		head = ""
	}
	statusOut, err := runEvidenceGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return evidenceSnapshot{}, true, err
	}
	entries := parsePorcelainStatus(statusOut)
	filtered := entries[:0]
	for _, entry := range entries {
		if evidenceExcludedPath(entry.path) {
			continue
		}
		filtered = append(filtered, entry)
	}
	entries = filtered
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	snap := evidenceSnapshot{Head: strings.TrimSpace(head)}
	degraded := false
	if len(entries) > maxEvidenceFiles {
		entries = entries[:maxEvidenceFiles]
		degraded = true
	}
	snap.Files = len(entries)

	hasher := sha256.New()
	fmt.Fprintf(hasher, "multica-worktree-evidence-v1\nhead=%s\n", snap.Head)
	rootHandle, rootErr := os.OpenRoot(root)
	budget := int64(maxEvidenceTotalBytes)
	for _, entry := range entries {
		fmt.Fprintf(hasher, "entry=%s %q\n", entry.xy, entry.path)
		// Deleted paths contribute their name and status; other entries also
		// fingerprint their content or link target.
		if strings.Contains(entry.xy, "D") && !strings.Contains(entry.xy, "R") {
			continue
		}
		fullPath := filepath.Join(root, filepath.FromSlash(entry.path))
		info, statErr := os.Lstat(fullPath)
		if statErr != nil {
			fmt.Fprintf(hasher, "missing\n")
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, readErr := os.Readlink(fullPath)
			if readErr != nil {
				degraded = true
				continue
			}
			fmt.Fprintf(hasher, "symlink=%q\n", target)
			continue
		}
		if !info.Mode().IsRegular() {
			fmt.Fprintf(hasher, "mode=%s size=%d\n", info.Mode().String(), info.Size())
			continue
		}
		if rootErr != nil || budget <= 0 {
			degraded = true
			fmt.Fprintf(hasher, "stat=size:%d mtime:%d\n", info.Size(), info.ModTime().UnixNano())
			continue
		}
		file, openErr := rootHandle.Open(filepath.FromSlash(entry.path))
		if openErr != nil {
			degraded = true
			fmt.Fprintf(hasher, "stat=size:%d mtime:%d\n", info.Size(), info.ModTime().UnixNano())
			continue
		}
		limit := int64(maxEvidenceFileBytes)
		if limit > budget {
			limit = budget
		}
		fileHasher := sha256.New()
		written, copyErr := io.Copy(fileHasher, io.LimitReader(file, limit+1))
		_ = file.Close()
		if copyErr != nil {
			degraded = true
			continue
		}
		if written > limit {
			degraded = true
			budget = 0
			fmt.Fprintf(hasher, "oversized size=%d partial=%s\n", info.Size(), hex.EncodeToString(fileHasher.Sum(nil)))
			continue
		}
		budget -= written
		fmt.Fprintf(hasher, "content size=%d sha=%s\n", written, hex.EncodeToString(fileHasher.Sum(nil)))
	}
	if rootHandle != nil {
		_ = rootHandle.Close()
	}
	snap.Degraded = degraded
	snap.Digest = hex.EncodeToString(hasher.Sum(nil))
	return snap, true, nil
}

// runEvidenceGit runs a bounded, lock-free git command inside root.
func runEvidenceGit(root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), evidenceGitTimeout)
	defer cancel()
	cmdArgs := append([]string{"-c", "core.fsmonitor=false", "-C", root}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var stdout bytes.Buffer
	cmd.Stdout = &limitWriter{w: &stdout, remaining: 8 << 20}
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// limitWriter keeps at most remaining bytes and silently discards the rest,
// so a huge git output cannot grow the daemon's memory without bound.
type limitWriter struct {
	w         io.Writer
	remaining int64
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.remaining <= 0 {
		return len(p), nil
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.w.Write(p)
	l.remaining -= int64(n)
	if err != nil {
		return n, err
	}
	return len(p), nil
}

type porcelainEntry struct {
	xy   string
	path string
}

// parsePorcelainStatus parses `git status --porcelain=v1 -z` output. Rename
// and copy entries consume their trailing original-path token.
func parsePorcelainStatus(out string) []porcelainEntry {
	if out == "" {
		return nil
	}
	tokens := strings.Split(out, "\x00")
	entries := make([]porcelainEntry, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if len(token) < 4 {
			continue
		}
		xy := token[:2]
		path := token[3:]
		if path == "" {
			continue
		}
		if strings.ContainsAny(xy, "RC") {
			i++
		}
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			continue
		}
		entries = append(entries, porcelainEntry{xy: xy, path: path})
	}
	return entries
}
