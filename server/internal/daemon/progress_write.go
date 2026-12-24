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
	if workDir != "" {
		a, errA := filepath.Abs(path)
		b, errB := filepath.Abs(checkpointPath)
		if errA == nil && errB == nil {
			return filepath.Clean(a) == filepath.Clean(b)
		}
	}
	return filepath.Clean(path) == filepath.Clean(progressguard.CheckpointRelPath)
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
	pending := pendingToolWrite{
		tool:           tool,
		callID:         callID,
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
	p.mu.Lock()
	if !p.stopped {
		p.storePendingLocked(pending)
	}
	p.mu.Unlock()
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
	case "error", "failed", "failure", "declined", "denied", "rejected", "cancelled", "canceled":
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
	if pending.checkpointOnly {
		return false, "checkpoint_write_ignored"
	}
	if toolResultIndicatesFailure(isError, status) {
		return false, "write_failed"
	}
	if len(pending.targets) == 0 {
		if pending.unverifiedReason != "" {
			return false, pending.unverifiedReason
		}
		return false, "no_target_paths"
	}
	changed := false
	unverified := false
	for _, target := range pending.targets {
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
			p.applyConfirmedWriteLocked(awakeNow, wallNow)
		}
		p.mu.Unlock()
		return true, "progress_recorded"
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
