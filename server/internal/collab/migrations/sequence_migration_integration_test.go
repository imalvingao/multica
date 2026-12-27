package migrations

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestV01EventSequenceConstraintMigrationGuards(t *testing.T) {
	pool, ctx := newCollabTestPool(t)

	insertEvent := func(tenant uuid.UUID, stream string, seq int64, source string) error {
		scope, err := sharedTenantScope(tenant)
		if err != nil {
			return err
		}
		return insertCollabRow(ctx, pool, "event", scope.scope, 1,
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{stream, seq, "created", map[string]any{"kind": "system"}, source,
				map[string]any{}, testNow, map[string]any{}})
	}

	// Existing data created under the old (tenant, stream, seq) allocation can
	// interleave sources and leave a gap for one source. The upgrade must refuse
	// instead of renumbering stored events.
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0027_event_trace_id"}); err != nil {
		t.Fatalf("Run(up to 0027) error = %v", err)
	}
	tenant := uuid.New()
	gapStream := "release:" + uuid.NewString()
	for _, row := range []struct {
		seq    int64
		source string
	}{
		{1, "demand"},
		{2, "execution"},
		{3, "demand"},
	} {
		if err := insertEvent(tenant, gapStream, row.seq, row.source); err != nil {
			t.Fatalf("seed gap row seq=%d source=%s: %v", row.seq, row.source, err)
		}
	}
	_, err := Run(ctx, pool, Options{Direction: Up})
	if err == nil || !strings.Contains(err.Error(), "per-source sequence gap") ||
		!strings.Contains(err.Error(), gapStream) || !strings.Contains(err.Error(), "never renumbered") {
		t.Fatalf("Run(up 0028 with gap) error = %v, want per-source sequence gap refusal", err)
	}
	var applied int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab.schema_version").Scan(&applied); err != nil || applied != 27 {
		t.Errorf("applied migrations after refused up = %d, %v; want 27", applied, err)
	}
	var oldConstraint, newConstraint int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE conname = 'event_stream_seq_unique'),
		       count(*) FILTER (WHERE conname = 'event_source_stream_seq_unique')
		  FROM pg_constraint
		 WHERE connamespace = 'collab'::regnamespace`).Scan(&oldConstraint, &newConstraint); err != nil {
		t.Fatalf("inspect event constraints after refused up: %v", err)
	}
	if oldConstraint != 1 || newConstraint != 0 {
		t.Errorf("constraints after refused up = old:%d new:%d, want old:1 new:0", oldConstraint, newConstraint)
	}

	// Downgrading after per-source sequences overlap must refuse with recovery
	// guidance and leave the schema on the current constraint.
	dropCollabSchema(t, pool)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	tenant = uuid.New()
	collisionStream := "release:" + uuid.NewString()
	for _, source := range []string{"demand", "execution"} {
		if err := insertEvent(tenant, collisionStream, 1, source); err != nil {
			t.Fatalf("seed collision source=%s: %v", source, err)
		}
	}
	_, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0027_event_trace_id"})
	if err == nil || !strings.Contains(err.Error(), "cannot restore event_stream_seq_unique") ||
		!strings.Contains(err.Error(), "back up") {
		t.Fatalf("Run(down 0028 with collision) error = %v, want rollback refusal with backup guidance", err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab.schema_version").Scan(&applied); err != nil || applied != 28 {
		t.Errorf("applied migrations after refused down = %d, %v; want 28", applied, err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE conname = 'event_stream_seq_unique'),
		       count(*) FILTER (WHERE conname = 'event_source_stream_seq_unique')
		  FROM pg_constraint
		 WHERE connamespace = 'collab'::regnamespace`).Scan(&oldConstraint, &newConstraint); err != nil {
		t.Fatalf("inspect event constraints after refused down: %v", err)
	}
	if oldConstraint != 0 || newConstraint != 1 {
		t.Errorf("constraints after refused down = old:%d new:%d, want old:0 new:1", oldConstraint, newConstraint)
	}

	// A contiguous per-source sequence downgrades cleanly and can be re-applied.
	dropCollabSchema(t, pool)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up before clean down) error = %v", err)
	}
	if err := insertEvent(uuid.New(), "release:"+uuid.NewString(), 1, "demand"); err != nil {
		t.Fatalf("seed clean row: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0027_event_trace_id"}); err != nil {
		t.Fatalf("Run(down 0028 clean) error = %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE conname = 'event_stream_seq_unique'),
		       count(*) FILTER (WHERE conname = 'event_source_stream_seq_unique')
		  FROM pg_constraint
		 WHERE connamespace = 'collab'::regnamespace`).Scan(&oldConstraint, &newConstraint); err != nil {
		t.Fatalf("inspect event constraints after clean down: %v", err)
	}
	if oldConstraint != 1 || newConstraint != 0 {
		t.Errorf("constraints after clean down = old:%d new:%d, want old:1 new:0", oldConstraint, newConstraint)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up 0028 after clean down) error = %v", err)
	}
}
