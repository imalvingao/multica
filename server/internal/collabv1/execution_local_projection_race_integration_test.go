package collabv1

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type localRaceTxBeginner struct {
	inner PGTxBeginner
	wrap  func(pgx.Tx) pgx.Tx
}

func (b *localRaceTxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.inner.Begin(ctx)
	if err != nil || tx == nil {
		return tx, err
	}
	return b.wrap(tx), nil
}

type localRaceDB struct {
	base  PeopleDB
	begin planningTxBeginner
	wrap  func(pgx.Tx) pgx.Tx
}

func (d *localRaceDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return d.base.Exec(ctx, sql, args...)
}

func (d *localRaceDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return d.base.Query(ctx, sql, args...)
}

func (d *localRaceDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return d.base.QueryRow(ctx, sql, args...)
}

func (d *localRaceDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.begin.Begin(ctx)
	if err != nil || tx == nil {
		return tx, err
	}
	return d.wrap(tx), nil
}

type localRaceHookTx struct {
	pgx.Tx
	onExec       func(ctx context.Context, sql string) error
	beforeCommit func(ctx context.Context) error
}

func (t *localRaceHookTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := t.Tx.Exec(ctx, sql, args...)
	if err != nil {
		return tag, err
	}
	if t.onExec != nil {
		if hookErr := t.onExec(ctx, sql); hookErr != nil {
			return tag, hookErr
		}
	}
	return tag, nil
}

func (t *localRaceHookTx) Commit(ctx context.Context) error {
	if t.beforeCommit != nil {
		if err := t.beforeCommit(ctx); err != nil {
			return err
		}
	}
	return t.Tx.Commit(ctx)
}

// waitForProjectionRaceStep waits until either a test signal fires, one of
// the supplied operations finishes, or a transaction in this database blocks
// on an advisory lock. The latter proves the serialization lock is held by the
// other transaction before the projection row exists.
func waitForProjectionRaceStep(t *testing.T, h *execLocalPGHarness, signal <-chan struct{}, waiters ...<-chan struct{}) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if signal != nil {
			select {
			case <-signal:
				return "signal"
			default:
			}
		}
		for _, ch := range waiters {
			select {
			case <-ch:
				return "finished"
			default:
			}
		}
		var waiting bool
		if err := h.pool.QueryRow(h.ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks
			WHERE NOT granted AND locktype = 'advisory'
			  AND (database = (SELECT oid FROM pg_database WHERE datname = current_database()) OR database = 0)
		)`).Scan(&waiting); err != nil {
			t.Fatalf("query advisory lock waiters: %v", err)
		}
		if waiting {
			return "advisory_wait"
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for projection race step")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExecutionLocalFirstProjectionStoryBindingRacePostgresIntegration(t *testing.T) {
	h := newExecLocalPGHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "PG first projection race")
	epicID := h.createEpic(t, baselineID)
	baseStoryTx := h.storyStore.tx

	scenarios := []struct {
		name       string
		objectType string
		storyFirst bool
		progress   int
	}{
		{name: "iteration_story_commits_first", objectType: "iteration", storyFirst: true, progress: 40},
		{name: "iteration_sync_commits_first", objectType: "iteration", storyFirst: false, progress: 100},
		{name: "release_story_commits_first", objectType: "release", storyFirst: true, progress: 100},
		{name: "release_sync_commits_first", objectType: "release", storyFirst: false, progress: 40},
	}

	for i, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			story := h.createStory(t, epicID, fmt.Sprintf("First projection race story %d", i), sc.progress)
			storyID := story["id"].(string)

			mutation := StoryLinkMutation{}
			var targetID, table string
			if sc.objectType == "iteration" {
				iter := h.createIteration(t, fmt.Sprintf("First projection race iteration %d", i))
				targetID = iter["id"].(string)
				mutation.SetIteration = true
				mutation.IterationID = targetID
				table = "collab.execution_iteration_projection"
			} else {
				rel := h.createRelease(t, map[string]any{
					"number": fmt.Sprintf("9.%d.0", i),
					"kind":   "major",
					"target": fmt.Sprintf("release/9.%d.0", i),
				})
				targetID = rel["id"].(string)
				mutation.SetRelease = true
				mutation.ReleaseID = targetID
				table = "collab.execution_release_projection"
			}
			if n := h.countQuery(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, targetID); n != 0 {
				t.Fatalf("%s projection exists before first sync: count=%d", sc.objectType, n)
			}

			storyLinkWritten := make(chan struct{})
			allowStoryContinue := make(chan struct{})
			var releaseStoryOnce sync.Once
			releaseStory := func() { releaseStoryOnce.Do(func() { close(allowStoryContinue) }) }
			syncAtCommit := make(chan struct{})
			allowSyncCommit := make(chan struct{})
			var releaseSyncOnce sync.Once
			releaseSync := func() { releaseSyncOnce.Do(func() { close(allowSyncCommit) }) }

			storyFinished := make(chan struct{})
			syncFinished := make(chan struct{})
			storyStarted, syncStarted := false, false
			var storyErr *Error
			var syncErr *Error
			syncDid := false
			t.Cleanup(func() {
				releaseStory()
				releaseSync()
				if storyStarted {
					<-storyFinished
				}
				if syncStarted {
					<-syncFinished
				}
				h.storyStore.tx = baseStoryTx
			})

			var storyLinkOnce sync.Once
			h.storyStore.tx = &localRaceTxBeginner{inner: baseStoryTx, wrap: func(tx pgx.Tx) pgx.Tx {
				return &localRaceHookTx{Tx: tx, onExec: func(ctx context.Context, sql string) error {
					if strings.Contains(sql, "INSERT INTO collab.work_link") {
						storyLinkOnce.Do(func() { close(storyLinkWritten) })
						select {
						case <-allowStoryContinue:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				}}
			}}
			startStory := func() {
				storyStarted = true
				go func() {
					defer close(storyFinished)
					_, storyErr = h.storyStore.ApplyLinks(context.Background(), h.tenantA, storyID, 1, mutation, h.memberA,
						time.Date(2027, 3, 1, 0, 0, i, 0, time.UTC))
				}()
			}

			syncBase := h.syncStore.db
			syncBeginner, ok := syncBase.(planningTxBeginner)
			if !ok {
				t.Fatalf("sync store database does not support transactions")
			}
			var syncAtCommitOnce sync.Once
			syncHook := &localRaceDB{
				base:  syncBase,
				begin: syncBeginner,
				wrap: func(tx pgx.Tx) pgx.Tx {
					var sawProjection atomic.Bool
					return &localRaceHookTx{
						Tx: tx,
						onExec: func(_ context.Context, sql string) error {
							if strings.Contains(sql, "INSERT INTO "+table) {
								sawProjection.Store(true)
							}
							return nil
						},
						beforeCommit: func(ctx context.Context) error {
							if !sawProjection.Load() {
								return nil
							}
							syncAtCommitOnce.Do(func() { close(syncAtCommit) })
							select {
							case <-allowSyncCommit:
								return nil
							case <-ctx.Done():
								return ctx.Err()
							}
						},
					}
				},
			}
			startSync := func() {
				syncStarted = true
				worker := NewSyncWorker(&PGSyncStore{db: syncHook}, h.audit, h.clock)
				go func() {
					defer close(syncFinished)
					syncDid, syncErr = worker.RunOnce(context.Background())
				}()
			}

			if sc.storyFirst {
				startStory()
				waitForGate(t, storyLinkWritten, "story link insert")
				startSync()
				if outcome := waitForProjectionRaceStep(t, h, syncAtCommit, storyFinished, syncFinished); outcome == "finished" {
					t.Fatalf("concurrent operation finished before the sync commit barrier")
				}
				releaseStory()
				waitForGate(t, storyFinished, "story link commit")
				waitForGate(t, syncAtCommit, "sync transaction at commit")
				releaseSync()
				waitForGate(t, syncFinished, "sync completion")
			} else {
				releaseStory()
				startSync()
				waitForGate(t, syncAtCommit, "sync transaction at commit")
				startStory()
				_ = waitForProjectionRaceStep(t, h, nil, storyFinished, syncFinished)
				releaseSync()
				waitForGate(t, syncFinished, "sync completion")
				waitForGate(t, storyFinished, "story link commit")
			}

			if storyErr != nil {
				t.Fatalf("story ApplyLinks error: %+v", storyErr)
			}
			if syncErr != nil {
				t.Fatalf("sync RunOnce error: %+v", syncErr)
			}
			if !syncDid {
				t.Fatalf("sync RunOnce did not claim the first sync event")
			}

			var local map[string]any
			if sc.objectType == "iteration" {
				local = h.executionIterationItem(t, targetID)["local"].(map[string]any)
			} else {
				local = h.executionReleaseItem(t, targetID)["local"].(map[string]any)
			}
			ids := localStringList(t, local, "story_ids")
			if len(ids) != 1 || ids[0] != storyID {
				t.Fatalf("local story_ids after concurrent first sync = %v, want [%s]", ids, storyID)
			}
			total, done := localProgress(t, local)
			wantDone := 0
			if sc.progress >= 100 {
				wantDone = 1
			}
			if total != 1 || done != wantDone {
				t.Fatalf("local progress after concurrent first sync = %d/%d, want %d/%d", done, total, wantDone, 1)
			}
			if n := h.countQuery(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1::uuid AND id = $2::uuid AND applied_source_version > 0`, h.tenantA, targetID); n != 1 {
				t.Fatalf("%s projection not applied after first sync", sc.objectType)
			}
		})
	}
}
