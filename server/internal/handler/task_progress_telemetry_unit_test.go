package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

func decodeTaskUsageRequest(t *testing.T, body map[string]any) taskUsageRequest {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var req taskUsageRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	return req
}

func TestParseTaskUsageTelemetryValidAndLegacy(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	progress := now.Add(-10 * time.Minute)
	effective := now.Add(-5 * time.Minute)
	checkpoint := now.Add(-4 * time.Minute)
	req := decodeTaskUsageRequest(t, map[string]any{
		"last_progress_at":           progress.Format(time.RFC3339Nano),
		"last_effective_progress_at": effective.Format(time.RFC3339),
		"last_checkpoint_at":         checkpoint.Format(time.RFC3339Nano),
		"checkpoint_extensions":      2,
		"compactions":                4,
		"total_compactions":          9,
	})
	got := parseTaskUsageTelemetry(req, now)
	if got.InvalidReason != "" {
		t.Fatalf("valid telemetry invalid reason = %q", got.InvalidReason)
	}
	if got.LastProgressAt == nil || !got.LastProgressAt.Equal(progress) {
		t.Fatalf("last progress = %v, want %v", got.LastProgressAt, progress)
	}
	if got.LastEffectiveProgressAt == nil || !got.LastEffectiveProgressAt.Equal(effective) {
		t.Fatalf("last effective = %v, want %v", got.LastEffectiveProgressAt, effective)
	}
	if got.LastCheckpointAt == nil || !got.LastCheckpointAt.Equal(checkpoint) {
		t.Fatalf("last checkpoint = %v, want %v", got.LastCheckpointAt, checkpoint)
	}
	if got.CheckpointExtensions == nil || *got.CheckpointExtensions != 2 {
		t.Fatalf("extensions = %v, want 2", got.CheckpointExtensions)
	}
	if got.Compactions != 4 || got.TotalCompactions != 9 {
		t.Fatalf("compactions = %d/%d, want 4/9", got.Compactions, got.TotalCompactions)
	}

	legacy := parseTaskUsageTelemetry(decodeTaskUsageRequest(t, map[string]any{
		"last_progress_at": progress.Format(time.RFC3339Nano),
	}), now)
	if legacy.InvalidReason != "" || legacy.LastEffectiveProgressAt != nil || legacy.CheckpointExtensions != nil {
		t.Fatalf("legacy telemetry = %+v, want only last progress", legacy)
	}
	nulls := parseTaskUsageTelemetry(decodeTaskUsageRequest(t, map[string]any{
		"last_progress_at":           progress.Format(time.RFC3339Nano),
		"last_effective_progress_at": nil,
		"last_checkpoint_at":         nil,
		"checkpoint_extensions":      nil,
		"compactions":                nil,
		"total_compactions":          nil,
	}), now)
	if nulls.InvalidReason != "" || nulls.LastEffectiveProgressAt != nil || nulls.CheckpointExtensions != nil {
		t.Fatalf("null optional telemetry = %+v, want absent", nulls)
	}
}

func TestParseTaskUsageTelemetryToleratesMalformedFields(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	progress := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)
	tests := []struct {
		name   string
		field  string
		value  any
		reason string
	}{
		{"invalid last progress", "last_progress_at", "yesterday", "invalid_last_progress_at"},
		{"wrong type last progress", "last_progress_at", 42, "invalid_last_progress_at"},
		{"future last progress", "last_progress_at", now.Add(progressguard.MaxFutureSkew + time.Minute).Format(time.RFC3339), "future_last_progress_at"},
		{"invalid effective", "last_effective_progress_at", "not-a-time", "invalid_last_effective_progress_at"},
		{"wrong type effective", "last_effective_progress_at", true, "invalid_last_effective_progress_at"},
		{"future effective", "last_effective_progress_at", now.Add(progressguard.MaxFutureSkew + time.Minute).Format(time.RFC3339), "future_last_effective_progress_at"},
		{"invalid checkpoint", "last_checkpoint_at", "", "invalid_last_checkpoint_at"},
		{"future checkpoint", "last_checkpoint_at", now.Add(progressguard.MaxFutureSkew + time.Minute).Format(time.RFC3339), "future_last_checkpoint_at"},
		{"invalid extensions type", "checkpoint_extensions", "two", "invalid_checkpoint_extensions"},
		{"float extensions", "checkpoint_extensions", 1.5, "invalid_checkpoint_extensions"},
		{"negative extensions", "checkpoint_extensions", -1, "invalid_checkpoint_extensions"},
		{"invalid compactions", "compactions", "six", "invalid_compactions"},
		{"negative compactions", "compactions", -2, "invalid_compactions"},
		{"invalid total compactions", "total_compactions", 2.5, "invalid_total_compactions"},
		{"negative total compactions", "total_compactions", -1, "invalid_total_compactions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := map[string]any{"last_progress_at": progress}
			if tt.field != "last_progress_at" {
				body["last_effective_progress_at"] = now.Add(-time.Minute).Format(time.RFC3339)
				body["checkpoint_extensions"] = 1
			}
			body[tt.field] = tt.value
			got := parseTaskUsageTelemetry(decodeTaskUsageRequest(t, body), now)
			if got.InvalidReason != tt.reason {
				t.Fatalf("invalid reason = %q, want %q", got.InvalidReason, tt.reason)
			}
		})
	}
}

func TestParseTaskUsageTelemetryStopSnapshotReference(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	digest := "sha256:" + strings.Repeat("a", 64)
	valid := map[string]any{
		"available":  true,
		"run_id":     "00000000-0000-0000-0000-000000000901",
		"digest":     digest,
		"stop_class": "in_progress",
		"stop_seq":   3,
		"ref":        "../../escape",
	}
	got := parseTaskUsageTelemetry(decodeTaskUsageRequest(t, map[string]any{"stop_snapshot": valid}), now)
	if got.InvalidReason != "" {
		t.Fatalf("valid stop snapshot invalidated telemetry: %q", got.InvalidReason)
	}
	if got.StopSnapshot == nil || !got.StopSnapshot.Available || got.StopSnapshot.Digest != digest ||
		got.StopSnapshot.RunID != "00000000-0000-0000-0000-000000000901" || got.StopSnapshot.StopSeq != 3 ||
		got.StopSnapshot.StopClass != "in_progress" || got.StopSnapshot.Ref != ".multica-stop-state.json" {
		t.Fatalf("parsed stop snapshot = %+v, want sanitized available reference", got.StopSnapshot)
	}

	// Malformed, unavailable, and digest-missing references are dropped
	// without invalidating the rest of the telemetry report.
	for name, value := range map[string]any{
		"malformed":         "not-an-object",
		"malformed digest":  map[string]any{"available": true, "digest": "bad", "run_id": "00000000-0000-0000-0000-000000000901"},
		"unavailable":       map[string]any{"available": false, "missing_reason": "write_failed"},
		"null":              nil,
		"wrong digest type": map[string]any{"available": true, "digest": 42},
	} {
		t.Run(name, func(t *testing.T) {
			body := map[string]any{
				"last_progress_at": now.Add(-time.Minute).Format(time.RFC3339),
				"stop_snapshot":    value,
			}
			telemetry := parseTaskUsageTelemetry(decodeTaskUsageRequest(t, body), now)
			if telemetry.InvalidReason != "" {
				t.Fatalf("dropped stop snapshot invalidated telemetry: %q", telemetry.InvalidReason)
			}
			if telemetry.StopSnapshot != nil {
				t.Fatalf("stop snapshot = %+v, want nil", telemetry.StopSnapshot)
			}
			if telemetry.LastProgressAt == nil {
				t.Fatal("valid progress time was lost alongside the dropped stop snapshot")
			}
		})
	}
}
