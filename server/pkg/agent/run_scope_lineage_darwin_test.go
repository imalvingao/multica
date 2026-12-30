//go:build darwin

package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// macOS hides the environment of its own binaries, so a detached tree of
// them carries the scope's value where no scan can read it, and the group it
// runs in is led by a shell that is already gone. This is MUL-11349's
// reproduction, run the way Claude Code's Bash tool runs every command: in a
// session of its own. The lineage tracker saw the shell lead that session.
//
// The run ends as soon as the shell has detached the job, while the tracker
// may still be waiting to list what was forked; another run keeps it busy in
// the second pass. In the zombie case the shell is not reaped until later, so
// it can no longer be watched when the tracker lists it, but it still links
// the job to the run.
func TestWaitOwnedProcessTreeStopsDetachedSystemBinaries(t *testing.T) {
	t.Parallel()

	detach := `/usr/bin/perl -e 'use POSIX (); POSIX::setsid(); exec "/bin/sh", "-c", shift' '
(sleep 99994 | tail -n 5) &
echo $! >> "$SCOPE_PID_FILE"
/bin/sh -c "while :; do sleep 1; done" </dev/null >/dev/null 2>&1 &
echo $! >> "$SCOPE_PID_FILE"
exit 144
' </dev/null >/dev/null 2>&1
exit 0
`
	zombie := `/usr/bin/perl -e 'use POSIX (); if (fork) { select undef, undef, undef, 0.3; exit 0 } POSIX::setsid(); exec "/bin/sh", "-c", shift' '
(sleep 99994 | tail -n 5) &
echo $! >> "$SCOPE_PID_FILE"
exit 144
' </dev/null >/dev/null 2>&1
exit 0
`
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, busy := range []bool{false, true} {
		if busy {
			other := NewCommand("/bin/sh", nil).exec(context.Background(), "-c", `while :; do /usr/bin/true; done`)
			if err := startOwnedProcessTree(other, logger); err != nil {
				t.Fatal(err)
			}
			defer func() {
				signalProcessGroup(other, syscall.SIGKILL)
				_ = waitOwnedProcessTree(other)
			}()
		}
		for _, c := range []struct {
			name   string
			script string
			pids   int
		}{{"detach", detach, 2}, {"zombie", zombie, 1}} {
			for i := range 5 {
				cmd, pidFile := startRunScopeFixture(t, context.Background(), c.script)
				if err := waitOwnedProcessTree(cmd); err != nil {
					t.Fatalf("%s busy=%v run %d: err = %v", c.name, busy, i, err)
				}
				pids := readRunScopePIDs(t, pidFile)
				if len(pids) != c.pids {
					t.Fatalf("%s busy=%v run %d: pids = %v, want %d", c.name, busy, i, pids, c.pids)
				}
				waitRunScopeProcessesGone(t, pids, time.Second)
			}
		}
	}
}

// A shell that exits before it is watched cannot be watched, but one more
// listing must still be allowed to link the job it left in its process group.
// Dropping it in the listing where it first appears loses a child forked just
// after that listing's snapshot.
func TestLineageKeepsUnwatchedParentForNextListing(t *testing.T) {
	cmd := exec.Command("/usr/bin/perl", "-e", `use POSIX ();
$| = 1;
POSIX::setsid();
my $pid = fork();
if (!$pid) {
    POSIX::close(1);
    sleep 60;
    POSIX::_exit(0);
}
print "$pid\n";
POSIX::_exit(0);
`)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	parentPID := cmd.Process.Pid
	childPID := 0
	defer func() {
		_ = syscall.Kill(-parentPID, syscall.SIGKILL)
		if childPID > 0 {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
		}
		_ = cmd.Wait()
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read child pid: %v", err)
	}
	childPID, err = strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("bad child pid %q: %v", line, err)
	}
	var childInfo cursorUnixProcessInfo
	deadline := time.Now().Add(5 * time.Second)
	for {
		parentInfo, parentErr := readLineageInfo(parentPID)
		var childErr error
		childInfo, childErr = readLineageInfo(childPID)
		if parentErr == nil && parentInfo.zombie && childErr == nil && !childInfo.zombie && childInfo.pgid == parentPID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("parent %d not left a zombie with child %d in group %d: parent=%+v/%v child=%+v/%v",
				parentPID, childPID, parentPID, parentInfo, parentErr, childInfo, childErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	kq, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(kq)
	self, err := readLineageInfo(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	tracker := &lineageTracker{
		kq: kq,
		procs: map[int]lineageEntry{
			os.Getpid(): {start: self.start, scope: &runScope{}},
		},
		// Hide the child from the first listing: it is forked after that
		// listing's snapshot, as it can be in production.
		known:  map[int]bool{childPID: true},
		listed: time.Now(),
	}
	tracker.adoptNew()
	delete(tracker.known, childPID)
	tracker.adoptNew()

	tracker.mu.Lock()
	entry, followed := tracker.procs[childPID]
	_, parentKept := tracker.procs[parentPID]
	tracker.mu.Unlock()
	if !followed || entry.start != childInfo.start {
		t.Fatalf("child %d of an unwatched parent was not followed", childPID)
	}
	if parentKept {
		t.Fatalf("unwatched parent %d was not dropped after the next listing", parentPID)
	}
}

// BenchmarkRunScopeLineage measures what following a fork-heavy run costs
// the daemon: its own CPU time as a share of one core while the run lasts,
// with ("scoped") and without ("plain") a run scope. The cc workload is a
// parallel C build of 400 files, a few thousand processes a second.
//
//	go test ./pkg/agent -run '^$' -bench RunScopeLineage -benchtime 5x
func BenchmarkRunScopeLineage(b *testing.B) {
	dir := b.TempDir()
	for i := range 400 {
		src := fmt.Sprintf("int f%d(int x) { return x * %d; }\n", i, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.c", i)), []byte(src), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	workloads := []struct{ name, script string }{
		{"fork-loop", `i=0; while [ $i -lt 3000 ]; do /usr/bin/true; i=$((i+1)); done`},
		{"cc-400-j8", `cd "` + dir + `" && rm -f *.o && ls *.c | xargs -P 8 -n 1 cc -O1 -c`},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, w := range workloads {
		for _, scoped := range []bool{false, true} {
			name := w.name + "/plain"
			if scoped {
				name = w.name + "/scoped"
			}
			b.Run(name, func(b *testing.B) {
				var cpu, wall time.Duration
				for range b.N {
					cmd := NewCommand("/bin/sh", nil).exec(context.Background(), "-c", w.script)
					c0, w0 := runScopeBenchCPU(), time.Now()
					var err error
					if scoped {
						if err = startOwnedProcessTree(cmd, logger); err == nil {
							err = waitOwnedProcessTree(cmd)
						}
					} else {
						err = cmd.Run()
					}
					if err != nil {
						b.Fatal(err)
					}
					wall += time.Since(w0)
					cpu += runScopeBenchCPU() - c0
				}
				b.ReportMetric(100*float64(cpu)/float64(wall), "daemon-cpu-%")
			})
		}
	}
}

func runScopeBenchCPU() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
