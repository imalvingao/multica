package collabv1

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type failingAuditExecer struct {
	calls int
	err   error
}

func (f *failingAuditExecer) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.calls++
	return pgconn.CommandTag{}, f.err
}

func TestPGAuditSinkLogsWriteFailure(t *testing.T) {
	var buf bytes.Buffer
	execer := &failingAuditExecer{err: errors.New("audit insert rejected")}
	sink := &PGAuditSink{
		DB:     execer,
		Logger: slog.New(slog.NewJSONHandler(&buf, nil)),
	}
	sink.Record(context.Background(), AuditRecord{
		TenantID:   uuid.NewString(),
		Category:   AuditCategoryCollab,
		Action:     string(PermBindingRead),
		Result:     "success",
		ReasonCode: "resolved",
		TargetType: "requirement",
		TargetID:   uuid.NewString(),
		Metadata:   map[string]any{"users": []string{uuid.NewString()}},
	})
	if execer.calls != 1 {
		t.Fatalf("audit exec calls = %d, want 1", execer.calls)
	}
	logged := buf.String()
	for _, want := range []string{"collab audit record write failed", string(PermBindingRead), "audit insert rejected"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("audit failure log missing %q: %s", want, logged)
		}
	}
	if strings.Contains(logged, "users") {
		t.Fatalf("audit failure log leaked metadata: %s", logged)
	}
}
