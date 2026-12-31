package splitllm

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestMemoryStatePublishRotationAndDisable(t *testing.T) {
	ctx := context.Background()
	recorder := &MemoryChangeRecorder{}
	store := NewMemoryStateStore(SharedState{Enabled: false, Generation: 0, Digest: "", Rev: 1}, recorder)
	loaded, err := store.Load(ctx)
	if err != nil || loaded.Rev != 1 || loaded.Enabled {
		t.Fatalf("initial load = %+v, %v", loaded, err)
	}

	// Invalid requests fail closed before any state change.
	for _, req := range []PublishRequest{
		{Operator: "", ChangeSummary: "enable", Enabled: true, Generation: 3, Digest: "sha256:abc"},
		{Operator: "ops", ChangeSummary: "", Enabled: true, Generation: 3, Digest: "sha256:abc"},
		{Operator: "ops", ChangeSummary: "enable", Enabled: true, Generation: 0, Digest: "sha256:abc"},
		{Operator: "ops", ChangeSummary: "enable", Enabled: true, Generation: 3, Digest: ""},
	} {
		if _, err := store.Publish(ctx, req); !errors.Is(err, ErrInvalidPublish) {
			t.Fatalf("publish %+v error = %v, want ErrInvalidPublish", req, err)
		}
	}
	if got := len(recorder.Records()); got != 0 {
		t.Fatalf("invalid publishes recorded %d changes", got)
	}

	enabled, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-alice", ChangeSummary: "enable generation 3 for pilot", Enabled: true, Generation: 3, Digest: "sha256:gen3",
	})
	if err != nil {
		t.Fatalf("enable publish: %v", err)
	}
	if !enabled.Enabled || enabled.Generation != 3 || enabled.Rev != 2 || enabled.Digest != "sha256:gen3" {
		t.Fatalf("enabled state = %+v", enabled)
	}
	records := recorder.Records()
	if len(records) != 1 || records[0].Operator != "ops-alice" || records[0].ChangeSummary != "enable generation 3 for pilot" ||
		records[0].Before.Enabled || !records[0].After.Enabled || records[0].After.Generation != 3 {
		t.Fatalf("change records = %+v", records)
	}

	// No-op publication leaves state and audit untouched.
	same, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-alice", ChangeSummary: "no-op", Enabled: true, Generation: 3, Digest: "sha256:gen3",
	})
	if err != nil || same.Rev != enabled.Rev || len(recorder.Records()) != 1 {
		t.Fatalf("no-op publish = %+v, %v records=%d", same, err, len(recorder.Records()))
	}

	// Rotation requires a generation bump and records operator/summary.
	if _, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-bob", ChangeSummary: "rotate secret without bump", Enabled: true, Generation: 3, Digest: "sha256:gen3-rotated",
	}); !errors.Is(err, ErrGenerationNotMonotonic) {
		t.Fatalf("same-generation rotation error = %v, want ErrGenerationNotMonotonic", err)
	}
	if _, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-bob", ChangeSummary: "regress", Enabled: true, Generation: 2, Digest: "sha256:old",
	}); !errors.Is(err, ErrGenerationNotMonotonic) {
		t.Fatalf("regression error = %v, want ErrGenerationNotMonotonic", err)
	}
	rotated, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-bob", ChangeSummary: "rotate secret ref to new key", Enabled: true, Generation: 4, Digest: "sha256:gen4",
	})
	if err != nil || rotated.Generation != 4 || rotated.Rev != 3 {
		t.Fatalf("rotation publish = %+v, %v", rotated, err)
	}
	records = recorder.Records()
	if len(records) != 2 || records[1].Operator != "ops-bob" || records[1].ChangeSummary != "rotate secret ref to new key" ||
		records[1].Before.Generation != 3 || records[1].After.Generation != 4 {
		t.Fatalf("rotation records = %+v", records)
	}

	// Disabling may keep the generation and is shared as a stop flag.
	disabled, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-carol", ChangeSummary: "disable external egress", Enabled: false, Generation: 4, Digest: "sha256:gen4",
	})
	if err != nil || disabled.Enabled || disabled.Generation != 4 || disabled.Rev != 4 {
		t.Fatalf("disable publish = %+v, %v", disabled, err)
	}
	// Re-enabling requires a new generation.
	if _, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-carol", ChangeSummary: "re-enable same gen", Enabled: true, Generation: 4, Digest: "sha256:gen4",
	}); !errors.Is(err, ErrGenerationNotMonotonic) {
		t.Fatalf("re-enable same generation error = %v, want ErrGenerationNotMonotonic", err)
	}
	third, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-carol", ChangeSummary: "re-enable generation 5", Enabled: true, Generation: 5, Digest: "sha256:gen5",
	})
	if err != nil || !third.Enabled || third.Generation != 5 || third.Rev != 5 {
		t.Fatalf("re-enable publish = %+v, %v", third, err)
	}

	// Recorder is mandatory.
	noRecorder := NewMemoryStateStore(SharedState{Rev: 1}, nil)
	if _, err := noRecorder.Publish(ctx, PublishRequest{Operator: "ops", ChangeSummary: "x", Enabled: true, Generation: 1, Digest: "d"}); err == nil {
		t.Fatalf("publish without recorder must fail")
	}
	if st, err := noRecorder.Load(ctx); err != nil || st.Enabled {
		t.Fatalf("failed publish mutated state: %+v, %v", st, err)
	}
}

func TestPGStateStoreIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL to run splitllm PostgreSQL state integration tests")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	defer conn.Close(ctx)
	var original SharedState
	err = conn.QueryRow(ctx, `SELECT enabled, generation, digest, rev FROM collab.split_llm_config WHERE name='current'`).
		Scan(&original.Enabled, &original.Generation, &original.Digest, &original.Rev)
	if err != nil {
		t.Fatalf("migration 0112 shared state row is missing: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=$1, generation=$2, digest=$3, rev=$4, updated_at=now() WHERE name='current'`,
			original.Enabled, original.Generation, original.Digest, original.Rev)
	}()
	// Start from a known disabled baseline.
	if _, err := conn.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=false, generation=0, digest='', rev=1, updated_at=now() WHERE name='current'`); err != nil {
		t.Fatalf("reset shared state: %v", err)
	}
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	recorder := &MemoryChangeRecorder{}
	store := NewPGStateStore(conn, conn, recorder)
	store.now = func() time.Time { return now }
	loaded, err := store.Load(ctx)
	if err != nil || loaded.Enabled || loaded.Generation != 0 || loaded.Rev != 1 {
		t.Fatalf("initial PG load = %+v, %v", loaded, err)
	}
	enabled, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-alice", ChangeSummary: "enable generation 3", Enabled: true, Generation: 3, Digest: "sha256:pg-gen3",
	})
	if err != nil || !enabled.Enabled || enabled.Generation != 3 || enabled.Rev != 2 {
		t.Fatalf("PG enable publish = %+v, %v", enabled, err)
	}
	if _, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-bob", ChangeSummary: "rotate without bump", Enabled: true, Generation: 3, Digest: "sha256:pg-gen3-rot",
	}); !errors.Is(err, ErrGenerationNotMonotonic) {
		t.Fatalf("PG same-generation rotation error = %v", err)
	}
	rotated, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-bob", ChangeSummary: "rotate template generation 4", Enabled: true, Generation: 4, Digest: "sha256:pg-gen4",
	})
	if err != nil || rotated.Generation != 4 || rotated.Rev != 3 {
		t.Fatalf("PG rotation publish = %+v, %v", rotated, err)
	}
	// A second store instance observes the shared state.
	other := NewPGStateStore(conn, conn, recorder)
	seen, err := other.Load(ctx)
	if err != nil || seen.Generation != 4 || seen.Digest != "sha256:pg-gen4" || seen.Rev != 3 {
		t.Fatalf("other instance load = %+v, %v", seen, err)
	}
	disabled, err := store.Publish(ctx, PublishRequest{
		Operator: "ops-carol", ChangeSummary: "disable egress", Enabled: false, Generation: 4, Digest: "sha256:pg-gen4",
	})
	if err != nil || disabled.Enabled || disabled.Rev != 4 {
		t.Fatalf("PG disable publish = %+v, %v", disabled, err)
	}
	records := recorder.Records()
	if len(records) != 3 {
		t.Fatalf("PG change records = %d, want 3", len(records))
	}
	if records[0].Operator != "ops-alice" || records[1].Operator != "ops-bob" || records[2].Operator != "ops-carol" {
		t.Fatalf("PG change operators = %+v", records)
	}
	if !records[1].At.Equal(now) || !records[1].After.UpdatedCheck() {
		t.Fatalf("PG change record after = %+v at=%v", records[1].After, records[1].At)
	}
	// Losing the recorder blocks publication.
	noRec := NewPGStateStore(conn, conn, nil)
	if _, err := noRec.Publish(ctx, PublishRequest{Operator: "ops", ChangeSummary: "x", Enabled: true, Generation: 5, Digest: "sha256:pg-gen5"}); err == nil {
		t.Fatalf("PG publish without recorder must fail")
	}
	final, err := store.Load(ctx)
	if err != nil || final.Enabled || final.Generation != 4 {
		t.Fatalf("failed publish mutated PG state: %+v, %v", final, err)
	}
}

// UpdatedCheck is a test helper guarding against accidental zero revision.
func (s SharedState) UpdatedCheck() bool { return s.Rev >= 1 && s.Generation >= 1 }

var _ = time.Second
