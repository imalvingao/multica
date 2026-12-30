package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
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
	evidenceKindArtifact       = "artifact_change"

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
	// maxEvidenceFiles bounds how many changed or artifact files are
	// fingerprinted per root.
	maxEvidenceFiles = 2000
	// maxEvidenceFileBytes bounds hashing of one oversized file.
	maxEvidenceFileBytes = 8 << 20
	// maxEvidenceTotalBytes bounds total file content hashed per root scan.
	maxEvidenceTotalBytes = 64 << 20
	// maxEvidenceWalkEntries bounds directory entries visited while discovering
	// nested worktrees and scanning non-git root artifacts.
	maxEvidenceWalkEntries = 20000
	// maxNestedWorktrees bounds nested git worktrees scanned below one root.
	maxNestedWorktrees = 8
	// maxNestedWorktreeDepth bounds how deep nested worktree discovery walks.
	maxNestedWorktreeDepth = 4
	// maxAccountedWritePaths bounds write-tool target paths remembered for
	// attributing artifact changes to confirmed or failed tool writes.
	maxAccountedWritePaths = 4096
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

// evidenceSnapshot is the bounded summary of one authorized root. Digest is a
// hash over worktree state and, for non-git roots, bounded content digests of
// files under the root. No file contents, paths outside the root, or
// credentials leave the scanner.
type evidenceSnapshot struct {
	Digest   string
	Head     string
	Files    int
	Degraded bool
	// RootGit reports whether the scanned root itself is a git worktree.
	RootGit bool
	// HasGit reports whether the root or a nested worktree is a git worktree.
	HasGit bool
	// GitDigest and ArtifactDigest separate the combined Digest so artifact
	// changes can be attributed to write tools without masking git changes.
	GitDigest      string
	ArtifactDigest string
	// ArtifactFiles maps relative paths under a non-git root to bounded
	// content fingerprints. It is nil for git worktree roots.
	ArtifactFiles map[string]string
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
	if p.rootGitDigests == nil {
		p.rootGitDigests = map[string]string{}
	}
	if p.artifactFiles == nil {
		p.artifactFiles = map[string]map[string]string{}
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
		p.rootGitDigests[root.id] = snap.GitDigest
		if snap.ArtifactFiles != nil {
			p.artifactFiles[root.id] = cloneArtifactFiles(snap.ArtifactFiles)
		}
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
	return scanProgressEvidence(root)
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

// scanEvidenceLocked advances the worktree, commit and artifact evidence for
// every authorized root. The first snapshot of a root is its baseline;
// subsequent snapshots count only when the digest is new. Ignored and excluded
// files are filtered by the scanner and never appear in the digest. Changes
// attributable only to write-tool targets are absorbed without counting, so a
// failed or unconfirmed write cannot launder progress through artifact
// scanning and a confirmed write is not double counted.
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
	if p.rootGitDigests == nil {
		p.rootGitDigests = map[string]string{}
	}
	if p.artifactFiles == nil {
		p.artifactFiles = map[string]map[string]string{}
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
			p.rootGitDigests[root.id] = snap.GitDigest
			if snap.ArtifactFiles != nil {
				p.artifactFiles[root.id] = cloneArtifactFiles(snap.ArtifactFiles)
			}
			p.ledger.markSeen(key)
			continue
		}
		if prevDigest == snap.Digest {
			continue
		}
		prevGitDigest := p.rootGitDigests[root.id]
		prevFiles := p.artifactFiles[root.id]
		changedArtifactPaths := diffArtifactPaths(prevFiles, snap.ArtifactFiles, root.path)
		artifactChanged := len(changedArtifactPaths) > 0
		gitChanged := snap.HasGit && (snap.Head != prevHead || snap.GitDigest != prevGitDigest)
		p.rootDigests[root.id] = snap.Digest
		p.rootHeads[root.id] = snap.Head
		p.rootGitDigests[root.id] = snap.GitDigest
		if snap.ArtifactFiles != nil {
			p.artifactFiles[root.id] = cloneArtifactFiles(snap.ArtifactFiles)
		}
		if artifactChanged && !gitChanged && p.consumeAccountedArtifactPathsLocked(changedArtifactPaths) {
			p.ledger.markSeen(key)
			p.recordIgnoredEvidenceLocked("write_tool_attributed")
			continue
		}
		if p.ledger.markSeen(key) {
			p.recordIgnoredEvidenceLocked("duplicate_evidence")
			continue
		}
		kind := evidenceKindWorktreeChange
		switch {
		case snap.Head != "" && snap.Head != prevHead:
			kind = evidenceKindCommit
		case !snap.HasGit:
			kind = evidenceKindArtifact
		case snap.RootGit:
			kind = evidenceKindWorktreeChange
		case artifactChanged && !gitChanged:
			kind = evidenceKindArtifact
		}
		p.recordEvidenceAcceptLocked(kind, root.id, awakeNow, wallNow, snap.Files, snap.Degraded, result)
	}
}

func cloneArtifactFiles(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for rel, fingerprint := range in {
		out[rel] = fingerprint
	}
	return out
}

// diffArtifactPaths returns canonical full paths added, removed, or changed
// between two artifact fingerprints. A nil map means the root was not scanned
// for artifacts (for example a git worktree root).
func diffArtifactPaths(prev, cur map[string]string, root string) []string {
	if prev == nil || cur == nil {
		return nil
	}
	var changed []string
	for rel, curFingerprint := range cur {
		if prevFingerprint, ok := prev[rel]; !ok || prevFingerprint != curFingerprint {
			changed = append(changed, artifactFullPath(root, rel))
		}
	}
	for rel := range prev {
		if _, ok := cur[rel]; !ok {
			changed = append(changed, artifactFullPath(root, rel))
		}
	}
	return changed
}

func artifactFullPath(root, rel string) string {
	return filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
}

// consumeAccountedArtifactPathsLocked reports whether every changed artifact
// path belongs to a recorded write-tool target. Matched targets are consumed so
// later ordinary file changes count again; when a change mixes write-tool and
// non-write-tool paths the caller still accepts it and the known targets are
// consumed because they are part of the accepted snapshot.
func (p *runProgress) consumeAccountedArtifactPathsLocked(paths []string) bool {
	if len(paths) == 0 || len(p.accountedWritePaths) == 0 {
		return false
	}
	all := true
	for _, path := range paths {
		if _, ok := p.accountedWritePaths[path]; !ok {
			all = false
			break
		}
	}
	if all {
		for _, path := range paths {
			delete(p.accountedWritePaths, path)
		}
		return true
	}
	for _, path := range paths {
		delete(p.accountedWritePaths, path)
	}
	return false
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

// evidenceBookkeepingPath reports daemon-owned bookkeeping paths that never
// contribute evidence in any root.
func evidenceBookkeepingPath(cleaned string) bool {
	if cleaned == progressCheckpointRelPath() || cleaned == protocol.StopStateRelPath ||
		strings.HasPrefix(cleaned, protocol.StopStateRelPath+".tmp-") ||
		strings.HasPrefix(cleaned, "."+protocol.StopStateRelPath+".tmp-") {
		return true
	}
	return cleaned == ".multica" || strings.HasPrefix(cleaned, ".multica/")
}

// evidenceExcludedPath reports whether a repo-relative path is a build
// artifact, log, VCS metadata, daemon bookkeeping, or the checkpoint itself.
// Such paths never contribute to git worktree evidence. Non-git roots use
// artifact evidence instead and only skip VCS/dependency metadata and daemon
// bookkeeping, so verification logs and build outputs written there count.
func evidenceExcludedPath(relPath string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(relPath))
	if cleaned == "." || cleaned == "" {
		return true
	}
	if evidenceBookkeepingPath(cleaned) {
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
// false without invoking git. This strict git-only form is retained for the
// stop-state snapshot; progress evidence uses scanProgressEvidence.
func scanWorktreeEvidence(root string) (evidenceSnapshot, bool, error) {
	if root == "" {
		return evidenceSnapshot{}, false, nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return evidenceSnapshot{}, false, nil
	}
	snap, err := scanGitWorktreeEvidence(root)
	if err != nil {
		return evidenceSnapshot{}, true, err
	}
	snap.RootGit = true
	snap.HasGit = true
	snap.GitDigest = snap.Digest
	return snap, true, nil
}

// scanProgressEvidence scans an authorized root for effective progress. A git
// worktree root uses the git status/HEAD scanner; a non-git root combines any
// nested git worktrees with bounded content digests of regular files under the
// root, so verification-only runs that write build/test/report artifacts into
// subdirectories count as progress. Empty or unchanged trees produce a stable
// digest and never count as progress.
func scanProgressEvidence(root string) (evidenceSnapshot, bool, error) {
	if root == "" {
		return evidenceSnapshot{}, false, nil
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return evidenceSnapshot{}, false, nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		snap, err := scanGitWorktreeEvidence(root)
		if err != nil {
			return evidenceSnapshot{}, true, err
		}
		snap.RootGit = true
		snap.HasGit = true
		snap.GitDigest = snap.Digest
		return snap, true, nil
	}

	nested, nestedDegraded := discoverNestedWorktrees(root)
	nestedSet := make(map[string]struct{}, len(nested))
	for _, rel := range nested {
		nestedSet[rel] = struct{}{}
	}
	gitHasher := sha256.New()
	var heads []string
	files := 0
	degraded := nestedDegraded
	hasGit := false
	for _, rel := range nested {
		wsnap, err := scanGitWorktreeEvidence(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			degraded = true
			continue
		}
		hasGit = true
		files += wsnap.Files
		degraded = degraded || wsnap.Degraded
		heads = append(heads, rel+"="+wsnap.Head)
		fmt.Fprintf(gitHasher, "worktree=%q head=%s digest=%s\n", rel, wsnap.Head, wsnap.Digest)
	}
	gitDigest := ""
	if hasGit {
		gitDigest = hex.EncodeToString(gitHasher.Sum(nil))
	}
	artifactDigest, artifactFiles, artifactDegraded := scanArtifactEvidence(root, nestedSet)
	degraded = degraded || artifactDegraded
	files += len(artifactFiles)

	hasher := sha256.New()
	fmt.Fprintf(hasher, "multica-root-evidence-v2\n")
	fmt.Fprintf(hasher, "git=%s\n", gitDigest)
	fmt.Fprintf(hasher, "artifacts=%s\n", artifactDigest)
	return evidenceSnapshot{
		Digest:         hex.EncodeToString(hasher.Sum(nil)),
		Head:           strings.Join(heads, ","),
		Files:          files,
		Degraded:       degraded,
		RootGit:        false,
		HasGit:         hasGit,
		GitDigest:      gitDigest,
		ArtifactDigest: artifactDigest,
		ArtifactFiles:  artifactFiles,
	}, true, nil
}

// discoverNestedWorktrees finds bounded git worktrees below a non-git root.
// It stops descending at each worktree so nested repositories are not counted
// twice, and skips VCS/dependency/daemon metadata directories and symlinks.
func discoverNestedWorktrees(root string) ([]string, bool) {
	type queueItem struct {
		rel   string
		depth int
	}
	queue := []queueItem{{}}
	var found []string
	visited := 0
	degraded := false
	for i := 0; i < len(queue); i++ {
		cur := queue[i]
		dir := root
		if cur.rel != "" {
			dir = filepath.Join(root, filepath.FromSlash(cur.rel))
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			degraded = true
			continue
		}
		for _, entry := range entries {
			visited++
			if visited > maxEvidenceWalkEntries {
				degraded = true
				sort.Strings(found)
				return found, degraded
			}
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			if name == ".git" || name == ".multica" || name == "node_modules" {
				continue
			}
			rel := name
			if cur.rel != "" {
				rel = cur.rel + "/" + name
			}
			childAbs := filepath.Join(dir, name)
			if _, err := os.Lstat(filepath.Join(childAbs, ".git")); err == nil {
				if len(found) >= maxNestedWorktrees {
					degraded = true
					sort.Strings(found)
					return found, degraded
				}
				found = append(found, rel)
				continue
			}
			if cur.depth+1 < maxNestedWorktreeDepth {
				queue = append(queue, queueItem{rel: rel, depth: cur.depth + 1})
			}
		}
	}
	sort.Strings(found)
	return found, degraded
}

// scanArtifactEvidence fingerprints regular files below a non-git root using
// bounded content hashes. Symlinks, non-regular files, nested worktree trees,
// VCS/dependency metadata and daemon bookkeeping are skipped; nothing is read
// outside the root.
func scanArtifactEvidence(root string, nested map[string]struct{}) (string, map[string]string, bool) {
	files := map[string]string{}
	degraded := false
	rootHandle, rootErr := os.OpenRoot(root)
	if rootErr != nil {
		degraded = true
	}
	if rootHandle != nil {
		defer rootHandle.Close()
	}
	var checkpointInfo os.FileInfo
	if info, err := os.Lstat(filepath.Join(root, progressCheckpointRelPath())); err == nil && info.Mode().IsRegular() {
		checkpointInfo = info
	}
	budget := int64(maxEvidenceTotalBytes)
	visited := 0
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			degraded = true
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		visited++
		if visited > maxEvidenceWalkEntries {
			degraded = true
			return fs.SkipAll
		}
		relOS, relErr := filepath.Rel(root, path)
		if relErr != nil || relOS == "." || relOS == "" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, ok := nested[rel]; ok {
				return fs.SkipDir
			}
			if evidenceBookkeepingPath(rel) || artifactMetadataDir(rel) {
				return fs.SkipDir
			}
			return nil
		}
		if evidenceBookkeepingPath(rel) {
			return nil
		}
		if len(files) >= maxEvidenceFiles {
			degraded = true
			return fs.SkipAll
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			degraded = true
			return nil
		}
		if checkpointInfo != nil && os.SameFile(info, checkpointInfo) {
			return nil
		}
		if budget <= 0 || rootHandle == nil {
			degraded = true
			files[rel] = fmt.Sprintf("unscanned size=%d", info.Size())
			return nil
		}
		file, openErr := rootHandle.Open(filepath.FromSlash(rel))
		if openErr != nil {
			degraded = true
			files[rel] = fmt.Sprintf("unreadable size=%d", info.Size())
			return nil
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
			return nil
		}
		if written > limit {
			degraded = true
			budget = 0
			files[rel] = fmt.Sprintf("oversized size=%d partial=%s", info.Size(), hex.EncodeToString(fileHasher.Sum(nil)))
			return nil
		}
		budget -= written
		files[rel] = fmt.Sprintf("content size=%d sha=%s", written, hex.EncodeToString(fileHasher.Sum(nil)))
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		degraded = true
	}
	hasher := sha256.New()
	fmt.Fprintf(hasher, "multica-artifact-evidence-v1\n")
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		fmt.Fprintf(hasher, "file=%q %s\n", rel, files[rel])
	}
	return hex.EncodeToString(hasher.Sum(nil)), files, degraded
}

func artifactMetadataDir(rel string) bool {
	for _, segment := range strings.Split(rel, "/") {
		switch segment {
		case ".git", "node_modules", ".multica":
			return true
		}
	}
	return false
}

// scanGitWorktreeEvidence computes a bounded digest for a git worktree rooted
// at root. It assumes root contains a .git entry.
func scanGitWorktreeEvidence(root string) (evidenceSnapshot, error) {
	head, err := runEvidenceGit(root, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		// A repository without commits has no HEAD; status still works.
		head = ""
	}
	statusOut, err := runEvidenceGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return evidenceSnapshot{}, err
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
	snap := evidenceSnapshot{Head: strings.TrimSpace(head), HasGit: true}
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
	return snap, nil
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
