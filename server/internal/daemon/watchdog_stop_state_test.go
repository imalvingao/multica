package daemon

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func newWatchdogStopStateProgress(taskID, workDir string) *runProgress {
	p := newRunProgress(0, 0, time.Now().UTC())
	p.configureStopState(taskID, "issue-1", "workspace-1")
	return p
}

func TestExecuteAndDrainWatchdogWritesStopSnapshot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		backend    agent.Backend
		idleWindow time.Duration
		toolWindow time.Duration
		wantClass  string
	}{
		{
			name:       "idle watchdog",
			backend:    idleWatchdogBackend{emitOne: true},
			idleWindow: 50 * time.Millisecond,
			wantClass:  "idle_watchdog",
		},
		{
			name:       "tool watchdog",
			backend:    stuckInFlightToolBackend{},
			idleWindow: 50 * time.Millisecond,
			toolWindow: 50 * time.Millisecond,
			wantClass:  "tool_watchdog",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newTestDaemon(t)
			d.cfg.AgentIdleWatchdog = tc.idleWindow
			d.cfg.AgentToolWatchdog = tc.toolWindow
			workDir := t.TempDir()
			progress := newWatchdogStopStateProgress("t-watchdog-"+tc.wantClass, workDir)
			ctx, cancel := context.WithCancel(withRunProgress(context.Background(), progress))
			t.Cleanup(cancel)

			result, _, err := d.executeAndDrain(ctx, tc.backend, "p", agent.ExecOptions{Cwd: workDir}, slog.Default(), "t-watchdog-"+tc.wantClass, "", new(atomic.Int32))
			if err != nil {
				t.Fatalf("executeAndDrain: %v", err)
			}
			if result.Status != "idle_watchdog" {
				t.Fatalf("result status = %q, want idle_watchdog", result.Status)
			}
			snap, err := readStopStateSnapshot(workDir)
			if err != nil {
				t.Fatalf("read watchdog stop snapshot: %v", err)
			}
			if snap.StopClass != tc.wantClass || snap.StopReason != tc.wantClass {
				t.Fatalf("watchdog snapshot class=%q reason=%q, want %q/%q", snap.StopClass, snap.StopReason, tc.wantClass, tc.wantClass)
			}
			if snap.StopSeq != 1 || snap.Snapshot.Digest == "" {
				t.Fatalf("watchdog snapshot metadata = %+v", snap)
			}
			ref := progress.currentStopSnapshotRef()
			if ref == nil || !ref.Available || ref.StopClass != tc.wantClass {
				t.Fatalf("watchdog stop ref = %+v, want available %s", ref, tc.wantClass)
			}
		})
	}
}

func TestExecuteAndDrainWallClockDrainWritesStopSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &Daemon{logger: slog.Default()}
		workDir := t.TempDir()
		progress := newWatchdogStopStateProgress("t-drain", workDir)
		ctx := withRunProgress(context.Background(), progress)
		result, _, err := d.executeAndDrain(ctx, blockingBackend{}, "p", agent.ExecOptions{Cwd: workDir, Timeout: 10 * time.Millisecond}, slog.Default(), "t-drain", "", new(atomic.Int32))
		if err != nil {
			t.Fatalf("executeAndDrain: %v", err)
		}
		if result.Status != "timeout" || !strings.Contains(result.Error, "drain timeout") {
			t.Fatalf("drain result = %+v, want timeout drain result", result)
		}
		snap, err := readStopStateSnapshot(workDir)
		if err != nil {
			t.Fatalf("read drain stop snapshot: %v", err)
		}
		if snap.StopClass != "wall_clock" || snap.StopReason != "wall_clock_exceeded" {
			t.Fatalf("drain snapshot class=%q reason=%q, want wall_clock/wall_clock_exceeded", snap.StopClass, snap.StopReason)
		}
		ref := progress.currentStopSnapshotRef()
		if ref == nil || !ref.Available || ref.StopClass != "wall_clock" {
			t.Fatalf("drain stop ref = %+v, want available wall_clock", ref)
		}
	})
}
