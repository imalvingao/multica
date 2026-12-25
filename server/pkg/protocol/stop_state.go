package protocol

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// StopStateSchemaV1 is the versioned schema for a bounded pre-stop state
	// snapshot persisted by the daemon in the run workdir.
	StopStateSchemaV1 = "multica.stop_state.v1"
	// StopStateRelPath is the workdir-relative persistent snapshot locator.
	StopStateRelPath = ".multica-stop-state.json"
	// MaxStopStateBytes bounds the persistent per-run snapshot. The existing
	// 4 KiB cancellation handoff comment baseline is intentionally separate and
	// unchanged: comments carry only StopSnapshotRef lines.
	MaxStopStateBytes = 16 << 10
	// StopSnapshotReferencePrefix starts the bounded reference line embedded in
	// cancellation handoffs and terminal-recovery records.
	StopSnapshotReferencePrefix = "stop_snapshot:"
)

// StopSnapshotRef is the bounded, public-safe reference to a persistent stop
// snapshot. It never carries file contents, absolute paths, or credentials.
type StopSnapshotRef struct {
	Available     bool   `json:"available"`
	RunID         string `json:"run_id,omitempty"`
	Digest        string `json:"digest,omitempty"`
	StopClass     string `json:"stop_class,omitempty"`
	StopSeq       int64  `json:"stop_seq,omitempty"`
	Ref           string `json:"ref,omitempty"`
	MissingReason string `json:"missing_reason,omitempty"`
}

// Clone returns a sanitized deep copy safe to persist or include on the wire.
func (r *StopSnapshotRef) Clone() *StopSnapshotRef {
	if r == nil {
		return nil
	}
	out := *r
	SanitizeStopSnapshotRef(&out)
	return &out
}

// SanitizeStopSnapshotRef normalizes external reference fields and strips
// anything that could become a path or comment-injection primitive.
func SanitizeStopSnapshotRef(ref *StopSnapshotRef) {
	if ref == nil {
		return
	}
	ref.RunID = safeStopSnapshotToken(ref.RunID, 64)
	ref.StopClass = safeStopSnapshotToken(ref.StopClass, 48)
	ref.Digest = normalizeStopSnapshotDigest(ref.Digest)
	ref.Ref = StopStateRelPath
	ref.MissingReason = safeStopSnapshotToken(ref.MissingReason, 160)
	if ref.Available {
		if ref.Digest == "" {
			ref.Available = false
			if ref.MissingReason == "" {
				ref.MissingReason = "snapshot_digest_missing"
			}
		} else {
			ref.MissingReason = ""
		}
	} else {
		ref.Digest = ""
		if ref.MissingReason == "" {
			ref.MissingReason = "snapshot_not_reported"
		}
	}
	if ref.StopSeq < 0 {
		ref.StopSeq = 0
	}
}

func safeStopSnapshotToken(value string, maxLen int) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.', r == ':':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= maxLen {
			break
		}
	}
	return strings.Trim(b.String(), "_")
}

func normalizeStopSnapshotDigest(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	value = strings.TrimPrefix(value, "sha256:")
	hexPart := make([]byte, 0, 64)
	for i := 0; i < len(value) && len(hexPart) < 64; i++ {
		c := value[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			hexPart = append(hexPart, c)
		}
	}
	if len(hexPart) < 12 {
		return ""
	}
	return "sha256:" + string(hexPart)
}

// ReferenceLine renders the bounded reference line. It contains no snapshot
// body and no absolute workdir path.
func (r *StopSnapshotRef) ReferenceLine() string {
	ref := r.Clone()
	if ref == nil {
		ref = &StopSnapshotRef{Available: false, Ref: StopStateRelPath, MissingReason: "snapshot_not_reported"}
	}
	if !ref.Available {
		parts := []string{StopSnapshotReferencePrefix, "unavailable"}
		if ref.RunID != "" {
			parts = append(parts, "run_id="+ref.RunID)
		}
		if ref.StopClass != "" {
			parts = append(parts, "stop_class="+ref.StopClass)
		}
		parts = append(parts, "ref="+StopStateRelPath, "reason="+ref.MissingReason)
		return strings.Join(parts, " ")
	}
	parts := []string{StopSnapshotReferencePrefix, "available"}
	if ref.RunID != "" {
		parts = append(parts, "run_id="+ref.RunID)
	}
	parts = append(parts, "digest="+ref.Digest)
	if ref.StopClass != "" {
		parts = append(parts, "stop_class="+ref.StopClass)
	}
	if ref.StopSeq > 0 {
		parts = append(parts, "stop_seq="+strconv.FormatInt(ref.StopSeq, 10))
	}
	parts = append(parts, "ref="+StopStateRelPath)
	return strings.Join(parts, " ")
}

// StopSnapshotReferenceLine renders a reference line for a possibly nil ref.
func StopSnapshotReferenceLine(r *StopSnapshotRef) string {
	if r == nil {
		return (&StopSnapshotRef{Available: false, Ref: StopStateRelPath, MissingReason: "snapshot_not_reported"}).ReferenceLine()
	}
	return r.ReferenceLine()
}

// ParseStopSnapshotReferenceLine extracts the first valid reference line from
// comment/handoff content. Returns nil when no well-formed line exists.
func ParseStopSnapshotReferenceLine(content string) *StopSnapshotRef {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, StopSnapshotReferencePrefix+" ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ref := &StopSnapshotRef{Ref: StopStateRelPath}
		switch strings.ToLower(fields[1]) {
		case "available":
			ref.Available = true
		case "unavailable":
			ref.Available = false
		default:
			continue
		}
		for _, field := range fields[2:] {
			k, v, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			switch k {
			case "run_id":
				ref.RunID = v
			case "digest":
				ref.Digest = v
			case "stop_class":
				ref.StopClass = v
			case "stop_seq":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					ref.StopSeq = n
				}
			case "ref":
				ref.Ref = StopStateRelPath
			case "reason", "missing_reason":
				ref.MissingReason = v
			}
		}
		requestedAvailable := ref.Available
		SanitizeStopSnapshotRef(ref)
		if requestedAvailable && !ref.Available {
			continue
		}
		return ref
	}
	return nil
}

// StopSnapshotReferenceSummary is a compact debug-only description; it keeps
// paths and content out of logs.
func StopSnapshotReferenceSummary(r *StopSnapshotRef) string {
	if r == nil {
		return "unavailable(reason=snapshot_not_reported)"
	}
	ref := r.Clone()
	if ref.Available {
		digest := strings.TrimPrefix(ref.Digest, "sha256:")
		if len(digest) > 12 {
			digest = digest[:12]
		}
		return fmt.Sprintf("available(digest=sha256:%s,class=%s,seq=%d)", digest, ref.StopClass, ref.StopSeq)
	}
	return fmt.Sprintf("unavailable(reason=%s)", ref.MissingReason)
}
