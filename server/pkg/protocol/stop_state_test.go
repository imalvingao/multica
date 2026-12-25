package protocol

import (
	"strings"
	"testing"
)

func TestStopSnapshotReferenceLineRoundTrip(t *testing.T) {
	ref := &StopSnapshotRef{
		Available: true,
		RunID:     "run-1",
		Digest:    "sha256:" + strings.Repeat("a", 64),
		StopClass: "guard_no_progress",
		StopSeq:   2,
		Ref:       ".multica-stop-state.json",
	}
	line := ref.ReferenceLine()
	for _, want := range []string{"stop_snapshot: available", "run_id=run-1", "digest=sha256:" + strings.Repeat("a", 64), "stop_class=guard_no_progress", "stop_seq=2", "ref=.multica-stop-state.json"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q missing %q", line, want)
		}
	}
	parsed := ParseStopSnapshotReferenceLine("receipt prefix\n" + line + "\nmore")
	if parsed == nil || !parsed.Available || parsed.RunID != "run-1" || parsed.Digest != ref.Digest || parsed.StopClass != "guard_no_progress" || parsed.StopSeq != 2 || parsed.Ref != StopStateRelPath {
		t.Fatalf("parsed = %+v", parsed)
	}

	unavailable := (&StopSnapshotRef{Available: false, RunID: "run-2", StopClass: "guard_hard_ceiling", MissingReason: "write_timeout"}).ReferenceLine()
	if !strings.HasPrefix(unavailable, "stop_snapshot: unavailable") || !strings.Contains(unavailable, "reason=write_timeout") || !strings.Contains(unavailable, "run_id=run-2") {
		t.Fatalf("unavailable line = %q", unavailable)
	}
	parsedUnavailable := ParseStopSnapshotReferenceLine(unavailable)
	if parsedUnavailable == nil || parsedUnavailable.Available || parsedUnavailable.MissingReason != "write_timeout" {
		t.Fatalf("parsed unavailable = %+v", parsedUnavailable)
	}
}

func TestStopSnapshotReferenceSanitizeAndValidation(t *testing.T) {
	ref := &StopSnapshotRef{
		Available: true,
		RunID:     "run ../x\n",
		Digest:    "sha256:" + strings.Repeat("B", 64),
		StopClass: "guard no_progress\n",
		Ref:       "../../etc/passwd",
	}
	SanitizeStopSnapshotRef(ref)
	if ref.Ref != StopStateRelPath {
		t.Fatalf("ref = %q, want fixed relative locator", ref.Ref)
	}
	if strings.ContainsAny(ref.RunID+ref.StopClass, " /\n") {
		t.Fatalf("unsafe tokens survived sanitize: %+v", ref)
	}
	if ref.Digest != "sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("digest = %q, want normalized lowercase", ref.Digest)
	}
	line := ref.ReferenceLine()
	if strings.Contains(line, "../") || strings.Contains(line, "\n") {
		t.Fatalf("reference line unsafe: %q", line)
	}

	bad := &StopSnapshotRef{Available: true, Digest: "not-a-digest", Ref: "/abs/path"}
	SanitizeStopSnapshotRef(bad)
	if bad.Available || bad.MissingReason == "" || bad.Ref != StopStateRelPath {
		t.Fatalf("invalid digest ref = %+v, want unavailable with reason", bad)
	}
	if ParseStopSnapshotReferenceLine("no snapshot line here") != nil {
		t.Fatal("parser accepted content without reference line")
	}
	if ParseStopSnapshotReferenceLine("stop_snapshot: available digest=bad") != nil {
		t.Fatal("parser accepted malformed available digest")
	}
}
