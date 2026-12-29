package daemon

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

// fileFingerprint captures enough metadata and content identity to prove a
// write tool changed a target file. Hashes are computed outside the progress
// mutex so guard ticks never wait on filesystem I/O.
type fileFingerprint struct {
	Valid   bool
	Exists  bool
	Regular bool
	Size    int64
	Hash    [32]byte
	HashOK  bool
}

type pendingTarget struct {
	path   string
	before fileFingerprint
}

type pendingToolWrite struct {
	tool             string
	callID           string
	workDir          string
	targets          []pendingTarget
	checkpointOnly   bool
	unverifiedReason string
}

func snapshotFileFingerprint(path string) fileFingerprint {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fileFingerprint{Valid: true}
		}
		return fileFingerprint{}
	}
	fp := fileFingerprint{Valid: true, Exists: true, Regular: info.Mode().IsRegular(), Size: info.Size()}
	if !fp.Regular {
		return fp
	}
	f, err := os.Open(path)
	if err != nil {
		return fileFingerprint{}
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fileFingerprint{}
	}
	copy(fp.Hash[:], h.Sum(nil))
	fp.HashOK = true
	return fp
}

func (before fileFingerprint) contentChanged(after fileFingerprint) (changed bool, confirmed bool) {
	if !before.Valid || !after.Valid {
		return false, false
	}
	if before.Exists != after.Exists {
		return true, true
	}
	if !before.Exists {
		return false, true
	}
	if !before.Regular || !after.Regular {
		return false, false
	}
	if before.Size != after.Size {
		return true, true
	}
	if before.HashOK && after.HashOK && before.Hash != after.Hash {
		return true, true
	}
	return false, before.HashOK && after.HashOK
}

func resolveWriteTargets(input map[string]any, workDir string) (targets []string, checkpointOnly bool) {
	rawPaths := extractWritePaths(input)
	if workDir != "" {
		if abs, err := filepath.Abs(workDir); err == nil {
			workDir = abs
		}
	}
	checkpointPath := checkpointPathForWorkDir(workDir)
	seen := map[string]struct{}{}
	for _, raw := range rawPaths {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsAny(raw, "\r\n\x00") {
			continue
		}
		if strings.HasPrefix(raw, "a/") || strings.HasPrefix(raw, "b/") {
			raw = raw[2:]
		}
		path := filepath.Clean(raw)
		if !filepath.IsAbs(path) && workDir != "" {
			path = filepath.Join(workDir, path)
		}
		path = filepath.Clean(path)
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		if sameCheckpointPath(path, checkpointPath, workDir) {
			checkpointOnly = true
			continue
		}
		targets = append(targets, path)
	}
	return targets, checkpointOnly
}

func sameCheckpointPath(path, checkpointPath, workDir string) bool {
	if path == "" {
		return false
	}
	if checkpointPath == "" {
		checkpointPath = checkpointPathForWorkDir(workDir)
	}
	if workDir != "" {
		a, errA := filepath.Abs(path)
		b, errB := filepath.Abs(checkpointPath)
		if errA == nil && errB == nil && filepath.Clean(a) == filepath.Clean(b) {
			return true
		}
	} else if filepath.Clean(path) == filepath.Clean(progressguard.CheckpointRelPath) {
		return true
	}
	// Lexical comparison misses aliases: a symlink (including a dangling one)
	// created inside the workdir, a symlinked parent directory, or a hard link
	// to an existing checkpoint all write the same underlying file. Resolve the
	// real target identity before deciding whether a write is ordinary progress.
	if workDir != "" || filepath.IsAbs(checkpointPath) {
		if resolveSymlinksBestEffort(path) == resolveSymlinksBestEffort(checkpointPath) {
			return true
		}
	}
	if pathInfo, err := os.Stat(path); err == nil {
		if checkpointInfo, err := os.Stat(checkpointPath); err == nil && os.SameFile(pathInfo, checkpointInfo) {
			return true
		}
	}
	return false
}

// resolveSymlinksBestEffort canonicalizes an absolute path by expanding every
// symlink component. Unlike filepath.EvalSymlinks it still resolves a dangling
// final symlink, which is how a write-tool target can point at a checkpoint
// that does not exist yet.
func resolveSymlinksBestEffort(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	for i := 0; i < 255; i++ {
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			return filepath.Clean(resolved)
		}
		if next, changed := expandFirstSymlink(abs); changed {
			abs = next
			continue
		}
		// The final component may not exist yet; canonicalize the existing
		// parent so directory junctions and symlinked parents still match.
		parent := filepath.Dir(abs)
		if parent == abs {
			break
		}
		resolvedParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			break
		}
		candidate := filepath.Join(resolvedParent, filepath.Base(abs))
		if candidate == abs {
			break
		}
		abs = candidate
	}
	return filepath.Clean(abs)
}

func expandFirstSymlink(path string) (string, bool) {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return clean, false
	}
	volume := filepath.VolumeName(clean)
	current := volume + string(filepath.Separator)
	rest := strings.TrimPrefix(clean, volume)
	parts := strings.Split(rest, string(filepath.Separator))
	for i, part := range parts {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return clean, false
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(current)
		if err != nil {
			return clean, false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(current), target)
		}
		for _, remainder := range parts[i+1:] {
			if remainder != "" {
				target = filepath.Join(target, remainder)
			}
		}
		return filepath.Clean(target), true
	}
	return clean, false
}

func extractWritePaths(input map[string]any) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
		if len(out) >= 64 {
			return
		}
	}
	var walk func(value any, key string, depth int)
	walk = func(value any, key string, depth int) {
		if depth > 6 || len(out) >= 64 {
			return
		}
		switch v := value.(type) {
		case string:
			if isPatchKey(key) {
				for _, p := range extractPatchPaths(v) {
					add(p)
				}
				return
			}
			if isPathKey(key) {
				add(v)
			}
		case map[string]any:
			if isPatchKey(key) {
				for _, itemKey := range []string{"patch", "diff", "input", "content"} {
					if raw, ok := v[itemKey].(string); ok {
						for _, p := range extractPatchPaths(raw) {
							add(p)
						}
					}
				}
			}
			pathMap := isPathMapKey(key)
			for childKey, child := range v {
				if pathMap {
					add(childKey)
				}
				walk(child, childKey, depth+1)
			}
		case []any:
			for _, item := range v {
				walk(item, key, depth+1)
			}
		case []string:
			for _, item := range v {
				walk(item, key, depth+1)
			}
		}
	}
	for key, value := range input {
		walk(value, key, 0)
	}
	return out
}

func isPathKey(key string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", ""), "_", ""))
	switch normalized {
	case "path", "filepath", "file", "filename", "targetfile", "targetpath",
		"notebookpath", "absolutepath", "newpath", "oldpath", "moveto",
		"movepath", "destination", "dst", "source", "src", "sourcepath":
		return true
	default:
		return false
	}
}

func isPatchKey(key string) bool {
	switch strings.ToLower(key) {
	case "patch", "diff", "input", "__arg1", "patchtext":
		return true
	default:
		return false
	}
}

func isPathMapKey(key string) bool {
	switch strings.ToLower(key) {
	case "changes", "files", "edits", "filechanges":
		return true
	default:
		return false
	}
}

func extractPatchPaths(patch string) []string {
	var out []string
	scanner := bufio.NewScanner(strings.NewReader(patch))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		for _, prefix := range []string{
			"*** Update File:", "*** Add File:", "*** Delete File:", "*** Move to:",
		} {
			if strings.HasPrefix(line, prefix) {
				out = append(out, strings.TrimSpace(strings.TrimPrefix(line, prefix)))
			}
		}
		switch {
		case strings.HasPrefix(line, "+++ "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if p != "/dev/null" {
				out = append(out, p)
			}
		case strings.HasPrefix(line, "--- "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			if p != "/dev/null" {
				out = append(out, p)
			}
		case strings.HasPrefix(line, "diff --git "):
			fields := strings.Fields(line)
			if len(fields) >= 4 {
				out = append(out, fields[len(fields)-1])
			}
		case strings.HasPrefix(line, "rename to "):
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "rename to ")))
		case strings.HasPrefix(line, "rename from "):
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "rename from ")))
		}
	}
	return out
}

func pendingKey(tool, callID string) string {
	if callID != "" {
		return callID
	}
	return "\x00" + tool
}

// recordToolUse records every tool invocation for handoff diagnostics and
// snapshots write-tool targets before the tool runs. Read-only tools never
// change the progress timers.
func (p *runProgress) recordToolUse(tool, callID string, input map[string]any, awakeNow time.Duration, wallNow time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.toolCalls++
	if len(p.recentTools) >= maxRecentToolNames {
		copy(p.recentTools, p.recentTools[1:])
		p.recentTools[len(p.recentTools)-1] = tool
	} else {
		p.recentTools = append(p.recentTools, tool)
	}
	workDir := p.workDir
	stopped := p.stopped
	p.mu.Unlock()
	if stopped || !isFileWriteTool(tool) {
		return
	}
	paths, checkpointOnly := resolveWriteTargets(input, workDir)
	// M1 authorization roots: a write outside the current workdir and its
	// authorized unoccupied peer workdirs never counts as progress. The path
	// itself is not logged; only an aggregate ignored counter moves.
	if workDir != "" && len(paths) > 0 {
		wall := wallNow.UTC()
		authorized := make([]string, 0, len(paths))
		p.mu.Lock()
		for _, path := range paths {
			if sameCheckpointPath(path, "", workDir) {
				authorized = append(authorized, path)
				continue
			}
			if sameStopStatePath(path, workDir) {
				// N-1 state writeback is bookkeeping, never effective progress.
				continue
			}
			if p.pathWithinAuthorizedRootsLocked(path, wall) {
				authorized = append(authorized, path)
				continue
			}
			p.recordIgnoredEvidenceLocked("outside_authorized_root")
		}
		p.mu.Unlock()
		paths = authorized
	}
	pending := pendingToolWrite{
		tool:           tool,
		callID:         callID,
		workDir:        workDir,
		checkpointOnly: checkpointOnly && len(paths) == 0,
	}
	if len(paths) == 0 && !pending.checkpointOnly {
		pending.unverifiedReason = "no_target_paths"
	}
	for _, path := range paths {
		pending.targets = append(pending.targets, pendingTarget{
			path:   path,
			before: snapshotFileFingerprint(path),
		})
	}
	accounted := writeToolAccountedPaths(paths, workDir)
	p.mu.Lock()
	if !p.stopped {
		p.storePendingLocked(pending)
		p.recordAccountedWritePathsLocked(accounted)
	}
	p.mu.Unlock()
}

// writeToolAccountedPaths canonicalizes write-tool target paths so artifact
// scanning can attribute changes to the tool call instead of counting them a
// second time or laundering failed writes. Checkpoint and stop-state
// bookkeeping aliases are excluded.
func writeToolAccountedPaths(paths []string, workDir string) []string {
	out := make([]string, 0, len(paths)*2)
	seen := map[string]struct{}{}
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	for _, path := range paths {
		if path == "" || sameCheckpointPath(path, "", workDir) || sameStopStatePath(path, workDir) {
			continue
		}
		add(path)
		add(resolveSymlinksBestEffort(path))
	}
	return out
}

func pendingTargetPaths(pending pendingToolWrite) []string {
	out := make([]string, 0, len(pending.targets))
	for _, target := range pending.targets {
		out = append(out, target.path)
	}
	return out
}

func (p *runProgress) recordAccountedWritePathsLocked(paths []string) {
	if p.stopped || len(paths) == 0 {
		return
	}
	if p.accountedWritePaths == nil {
		p.accountedWritePaths = map[string]struct{}{}
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if len(p.accountedWritePaths) >= maxAccountedWritePaths {
			if _, exists := p.accountedWritePaths[path]; !exists {
				continue
			}
		}
		p.accountedWritePaths[path] = struct{}{}
	}
}

func (p *runProgress) storePendingLocked(pending pendingToolWrite) {
	if p.pendingWrites == nil {
		p.pendingWrites = map[string]pendingToolWrite{}
	}
	key := pendingKey(pending.tool, pending.callID)
	p.pendingWrites[key] = pending
	p.pendingOrder = append(p.pendingOrder, key)
}

func (p *runProgress) takePendingLocked(tool, callID string) (pendingToolWrite, bool) {
	if len(p.pendingWrites) == 0 {
		return pendingToolWrite{}, false
	}
	key := ""
	if callID != "" {
		if _, ok := p.pendingWrites[callID]; ok {
			key = callID
		}
	}
	if key == "" && tool != "" {
		for i := len(p.pendingOrder) - 1; i >= 0; i-- {
			k := p.pendingOrder[i]
			if item, ok := p.pendingWrites[k]; ok && item.tool == tool {
				key = k
				break
			}
		}
	}
	if key == "" {
		return pendingToolWrite{}, false
	}
	pending := p.pendingWrites[key]
	delete(p.pendingWrites, key)
	for i := len(p.pendingOrder) - 1; i >= 0; i-- {
		if p.pendingOrder[i] == key {
			p.pendingOrder = append(p.pendingOrder[:i], p.pendingOrder[i+1:]...)
			break
		}
	}
	return pending, true
}

func toolResultIndicatesFailure(isError bool, status string) bool {
	if isError {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "error", "failed", "failure", "declined", "denied", "rejected", "cancelled", "canceled", "partial", "partially_completed":
		return true
	default:
		return false
	}
}

// toolResultConfirmsSuccess reports whether the provider's result evidence is
// enough to treat a changed file as confirmed progress. An empty status keeps
// compatibility with providers that only report the isError flag; any status
// the daemon does not recognize is treated conservatively as unconfirmed so a
// partial or unknown outcome cannot reset the progress timers.
func toolResultConfirmsSuccess(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "completed", "complete", "success", "succeeded", "ok", "done":
		return true
	default:
		return false
	}
}

// recordToolResult confirms a write only when the tool reported success and at
// least one non-checkpoint target's content actually changed. A confirmed write
// starts a fresh no-write segment, resetting strikes, extension quota and the
// hard ceiling.
func (p *runProgress) recordToolResult(tool, callID string, isError bool, status string, awakeNow time.Duration, wallNow time.Time) (bool, string) {
	if p == nil {
		return false, ""
	}
	p.mu.Lock()
	pending, ok := p.takePendingLocked(tool, callID)
	p.mu.Unlock()
	if !ok {
		return false, ""
	}
	accounted := writeToolAccountedPaths(pendingTargetPaths(pending), pending.workDir)
	if len(accounted) > 0 {
		p.mu.Lock()
		if !p.stopped {
			p.recordAccountedWritePathsLocked(accounted)
		}
		p.mu.Unlock()
	}
	if pending.checkpointOnly {
		return false, "checkpoint_write_ignored"
	}
	if toolResultIndicatesFailure(isError, status) {
		return false, "write_failed"
	}
	if !toolResultConfirmsSuccess(status) {
		return false, "write_unconfirmed"
	}
	if len(pending.targets) == 0 {
		if pending.unverifiedReason != "" {
			return false, pending.unverifiedReason
		}
		return false, "no_target_paths"
	}
	checkpointPath := checkpointPathForWorkDir(pending.workDir)
	changed := false
	unverified := false
	checkpointIgnored := false
	stopStateIgnored := false
	verifiedTargets := 0
	for _, target := range pending.targets {
		// Re-check at result time: a target may have been swapped for a
		// symlink to the checkpoint after the tool call started.
		if sameCheckpointPath(target.path, checkpointPath, pending.workDir) {
			checkpointIgnored = true
			continue
		}
		if sameStopStatePath(target.path, pending.workDir) {
			stopStateIgnored = true
			continue
		}
		verifiedTargets++
		after := snapshotFileFingerprint(target.path)
		ok, confirmed := target.before.contentChanged(after)
		if ok {
			changed = true
		}
		if !confirmed {
			unverified = true
		}
	}
	if changed {
		p.mu.Lock()
		if !p.stopped {
			p.evidenceCount++
			p.effectiveEvidenceKind = evidenceKindWriteTool
			acceptedAt := wallNow.UTC()
			p.lastEvidenceAt = &acceptedAt
			p.applyConfirmedWriteLocked(awakeNow, wallNow)
		}
		p.mu.Unlock()
		return true, "progress_recorded"
	}
	if verifiedTargets == 0 && checkpointIgnored {
		return false, "checkpoint_write_ignored"
	}
	if verifiedTargets == 0 && stopStateIgnored {
		return false, "stop_state_write_ignored"
	}
	if unverified {
		return false, "write_unverified"
	}
	return false, "content_unchanged"
}

func (p *runProgress) applyConfirmedWriteLocked(awakeNow time.Duration, wallNow time.Time) {
	wall := wallNow.UTC()
	p.segmentStartAwake = awakeNow
	p.segmentStartWall = wall
	p.lastProgressAwake = awakeNow
	p.lastProgressWall = wall
	p.lastEffectiveAwake = awakeNow
	p.lastEffectiveWall = wall
	p.extensionsUsed = 0
	p.strikes = 0
	p.remindersSent = 0
	if p.policy.Grace > 0 {
		p.nextStrikeAwake = awakeNow + p.policy.Grace
	}
}
