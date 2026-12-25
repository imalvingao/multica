package execenv

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

func TestCleanupProgressCheckpoint(t *testing.T) {
	t.Run("empty workdir is no-op", func(t *testing.T) {
		if err := CleanupProgressCheckpoint(""); err != nil {
			t.Fatalf("empty workdir: %v", err)
		}
	})
	t.Run("missing file is no-op", func(t *testing.T) {
		if err := CleanupProgressCheckpoint(t.TempDir()); err != nil {
			t.Fatalf("missing checkpoint: %v", err)
		}
	})
	t.Run("regular file is removed", func(t *testing.T) {
		workDir := t.TempDir()
		path := filepath.Join(workDir, progressguard.CheckpointRelPath)
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := CleanupProgressCheckpoint(workDir); err != nil {
			t.Fatalf("cleanup checkpoint: %v", err)
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("checkpoint still present: %v", err)
		}
	})
	t.Run("symlink and target are preserved", func(t *testing.T) {
		workDir := t.TempDir()
		target := filepath.Join(t.TempDir(), "target.json")
		if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(workDir, progressguard.CheckpointRelPath)
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := CleanupProgressCheckpoint(workDir); err != nil {
			t.Fatalf("cleanup symlink checkpoint: %v", err)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("symlink removed: %v", err)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
			t.Fatalf("symlink target changed: data=%q err=%v", data, err)
		}
	})
	t.Run("directory is preserved", func(t *testing.T) {
		workDir := t.TempDir()
		path := filepath.Join(workDir, progressguard.CheckpointRelPath)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := CleanupProgressCheckpoint(workDir); err != nil {
			t.Fatalf("cleanup directory checkpoint: %v", err)
		}
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			t.Fatalf("directory removed: info=%v err=%v", info, err)
		}
	})
}

func TestCleanupSidecarsPreservesProgressCheckpoint(t *testing.T) {
	workDir := t.TempDir()
	envRoot := t.TempDir()
	sidecarDir := filepath.Join(workDir, ".agent_context")
	if err := os.MkdirAll(sidecarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sidecarFile := filepath.Join(sidecarDir, "issue_context.md")
	if err := os.WriteFile(sidecarFile, []byte("context"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkpointPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
	if err := os.WriteFile(checkpointPath, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := &sidecarManifest{
		Files: []string{sidecarFile},
		Dirs:  []string{sidecarDir},
	}
	if err := writeSidecarManifest(envRoot, manifest); err != nil {
		t.Fatal(err)
	}

	if err := CleanupSidecars(envRoot); err != nil {
		t.Fatalf("CleanupSidecars: %v", err)
	}
	if _, err := os.Stat(sidecarFile); !os.IsNotExist(err) {
		t.Fatalf("sidecar file not cleaned: %v", err)
	}
	if data, err := os.ReadFile(checkpointPath); err != nil || string(data) != `{"version":1}` {
		t.Fatalf("progress checkpoint was removed or changed: data=%q err=%v", data, err)
	}
}

func TestLocalDirectoryEnvironmentCleanupPreservesProgressCheckpoint(t *testing.T) {
	workDir := t.TempDir()
	envRoot := t.TempDir()
	checkpointPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
	if err := os.WriteFile(checkpointPath, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env := &Environment{
		WorkDir:        workDir,
		RootDir:        envRoot,
		LocalDirectory: true,
		logger:         discardLogger(),
	}
	if err := env.Cleanup(true); err != nil {
		t.Fatalf("cleanup environment: %v", err)
	}
	if data, err := os.ReadFile(checkpointPath); err != nil || string(data) != `{"version":1}` {
		t.Fatalf("local_directory cleanup removed progress checkpoint: data=%q err=%v", data, err)
	}
	if _, err := os.Stat(envRoot); !os.IsNotExist(err) {
		t.Fatalf("env root not removed: %v", err)
	}
}
