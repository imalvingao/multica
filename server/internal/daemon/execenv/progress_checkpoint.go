package execenv

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

// CleanupProgressCheckpoint removes the daemon progress checkpoint from a
// successful in-place task. Worktree tasks keep the file as part of the task
// deliverable, and failed or blocked in-place runs retain it for handoff and
// inspection, so callers decide when this cleanup is appropriate.
//
// Symlinks and non-regular entries are left untouched: only a regular file
// created for the checkpoint contract is removed.
func CleanupProgressCheckpoint(workDir string) error {
	if workDir == "" {
		return nil
	}
	path := filepath.Join(workDir, progressguard.CheckpointRelPath)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil
	}
	err = os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
