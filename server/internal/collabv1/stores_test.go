package collabv1

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/audit"
)

var _ AuditTxSink = (*PGAuditSink)(nil)

type stubAuditExecer struct {
	calls int
	sql   string
	args  []any
	err   error
}

func (e *stubAuditExecer) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	e.calls++
	e.sql = sql
	e.args = args
	return pgconn.CommandTag{}, e.err
}

func TestPGAuditSinkRecordTxUsesCallerTransactionAndReturnsErrors(t *testing.T) {
	rec := AuditRecord{
		OccurredAt:  time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		TenantID:    "00000000-0000-4000-8000-000000000001",
		WorkspaceID: "00000000-0000-4000-8000-000000000010",
		ProjectID:   "00000000-0000-4000-8000-000000000020",
		Action:      "notice.deliver",
		ActorType:   "user",
		ActorID:     "00000000-0000-4000-8000-000000000031",
		TargetType:  "event",
		TargetID:    "00000000-0000-4000-8000-000000000500",
		Result:      "failure",
		ReasonCode:  "missing_recipient",
		RequestID:   "00000000-0000-4000-8000-000000000900",
		Metadata:    map[string]any{"event_type": "review.requested", "notice_type": "review_pending"},
	}

	poolExec := &stubAuditExecer{}
	sink := NewDBAuditSink(poolExec)
	txExec := &stubAuditExecer{}
	if err := sink.RecordTx(context.Background(), txExec, rec); err != nil {
		t.Fatalf("RecordTx() error = %v", err)
	}
	if txExec.calls != 1 || poolExec.calls != 0 {
		t.Fatalf("exec calls tx=%d pool=%d, want tx only", txExec.calls, poolExec.calls)
	}
	if !strings.Contains(txExec.sql, "INSERT INTO audit_event") || len(txExec.args) != 15 {
		t.Fatalf("RecordTx SQL/args = %q/%d, want audit_event insert with 15 args", txExec.sql, len(txExec.args))
	}
	if txExec.args[4] != AuditCategoryCollab || txExec.args[6] != audit.ActorUser || txExec.args[8] != "event" {
		t.Fatalf("RecordTx defaults = category %v actor_type %v target_type %v", txExec.args[4], txExec.args[6], txExec.args[8])
	}
	if txExec.args[10] != audit.ResultFailure {
		t.Fatalf("RecordTx result = %v, want %v", txExec.args[10], audit.ResultFailure)
	}
	failedRec := rec
	failedRec.Result = "failed"
	if err := sink.RecordTx(context.Background(), txExec, failedRec); err != nil {
		t.Fatalf("RecordTx(failed) error = %v", err)
	}
	if txExec.args[10] != audit.ResultFailure {
		t.Fatalf("RecordTx(failed) stored result = %v, want %v", txExec.args[10], audit.ResultFailure)
	}

	txExec.err = errors.New("tx write failed")
	if err := sink.RecordTx(context.Background(), txExec, rec); err == nil || !strings.Contains(err.Error(), "tx write failed") {
		t.Fatalf("RecordTx() error = %v, want wrapped transaction write error", err)
	}
	if poolExec.calls != 0 {
		t.Fatalf("RecordTx fell back to pool calls=%d", poolExec.calls)
	}

	if err := sink.RecordTx(context.Background(), nil, rec); err == nil {
		t.Fatal("RecordTx(nil tx) error = nil, want error")
	}
	var nilSink *PGAuditSink
	if err := nilSink.RecordTx(context.Background(), txExec, rec); err == nil {
		t.Fatal("nil sink RecordTx() error = nil, want error")
	}
}

func TestPGAuditSinkRecordRemainsBestEffort(t *testing.T) {
	exec := &stubAuditExecer{err: errors.New("pool write failed")}
	sink := NewDBAuditSink(exec)
	// Record intentionally keeps the non-transactional fire-and-forget contract.
	sink.Record(context.Background(), AuditRecord{
		Action:     "notice.read",
		ActorType:  "user",
		TargetType: "notice",
		TargetID:   "00000000-0000-4000-8000-000000000010",
		Result:     "success",
	})
	if exec.calls != 1 {
		t.Fatalf("Record exec calls = %d, want 1", exec.calls)
	}
	var nilSink *PGAuditSink
	nilSink.Record(context.Background(), AuditRecord{})
}
