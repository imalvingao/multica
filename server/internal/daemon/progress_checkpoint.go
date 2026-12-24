package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

const (
	checkpointStatusInProgress = "in_progress"
	checkpointStatusBlocked    = "blocked"
	checkpointStatusDone       = "done"
)

// acceptedCheckpoint is the validated, whitelisted subset persisted for
// cancellation handoff. Raw JSON and unknown fields never survive parsing.
type acceptedCheckpoint struct {
	Version       int
	Status        string
	Summary       string
	Evidence      []string
	NextStep      string
	BlockedReason string
	UpdatedAt     time.Time
}

type checkpointPayload struct {
	Version       *int      `json:"version"`
	Status        *string   `json:"status"`
	Summary       *string   `json:"summary"`
	Evidence      *[]string `json:"evidence"`
	NextStep      *string   `json:"next_step"`
	BlockedReason *string   `json:"blocked_reason"`
	UpdatedAt     *string   `json:"updated_at"`
}

// parseAndValidateCheckpoint checks the checkpoint schema and normalizes
// fields for duplicate and new-evidence detection. Returned reason codes are
// safe to log and never contain checkpoint content.
func parseAndValidateCheckpoint(data []byte) (acceptedCheckpoint, string, error) {
	if len(data) > progressguard.MaxCheckpointBytes {
		return acceptedCheckpoint{}, "too_large", fmt.Errorf("checkpoint exceeds %d bytes", progressguard.MaxCheckpointBytes)
	}
	if !utf8.Valid(data) {
		return acceptedCheckpoint{}, "invalid_utf8", errors.New("checkpoint is not valid UTF-8")
	}
	var payload checkpointPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return acceptedCheckpoint{}, "invalid_json", err
	}
	if payload.Version == nil {
		return acceptedCheckpoint{}, "missing_version", errors.New("version is required")
	}
	if *payload.Version != 1 {
		return acceptedCheckpoint{}, "unsupported_version", fmt.Errorf("unsupported version %d", *payload.Version)
	}
	if payload.Status == nil {
		return acceptedCheckpoint{}, "missing_status", errors.New("status is required")
	}
	status := strings.TrimSpace(*payload.Status)
	switch status {
	case checkpointStatusInProgress, checkpointStatusBlocked, checkpointStatusDone:
	default:
		return acceptedCheckpoint{}, "invalid_status", fmt.Errorf("invalid status %q", status)
	}
	if payload.Summary == nil {
		return acceptedCheckpoint{}, "missing_summary", errors.New("summary is required")
	}
	summary := strings.TrimSpace(*payload.Summary)
	if n := utf8.RuneCountInString(summary); n < 20 || n > 2000 {
		if n < 20 {
			return acceptedCheckpoint{}, "summary_too_short", fmt.Errorf("summary length %d is below 20", n)
		}
		return acceptedCheckpoint{}, "summary_too_long", fmt.Errorf("summary length %d exceeds 2000", n)
	}
	if payload.Evidence == nil || len(*payload.Evidence) == 0 {
		return acceptedCheckpoint{}, "missing_evidence", errors.New("evidence must contain at least one entry")
	}
	evidence := make([]string, 0, len(*payload.Evidence))
	for i, raw := range *payload.Evidence {
		item := strings.TrimSpace(raw)
		n := utf8.RuneCountInString(item)
		if n < 8 {
			return acceptedCheckpoint{}, "evidence_too_short", fmt.Errorf("evidence[%d] length %d is below 8", i, n)
		}
		if n > 500 {
			return acceptedCheckpoint{}, "evidence_too_long", fmt.Errorf("evidence[%d] length %d exceeds 500", i, n)
		}
		evidence = append(evidence, item)
	}
	nextStep := ""
	if payload.NextStep != nil {
		nextStep = strings.TrimSpace(*payload.NextStep)
	}
	if status == checkpointStatusInProgress {
		if nextStep == "" {
			return acceptedCheckpoint{}, "missing_next_step", errors.New("next_step is required for in_progress")
		}
		if n := utf8.RuneCountInString(nextStep); n < 10 || n > 1000 {
			if n < 10 {
				return acceptedCheckpoint{}, "next_step_too_short", fmt.Errorf("next_step length %d is below 10", n)
			}
			return acceptedCheckpoint{}, "next_step_too_long", fmt.Errorf("next_step length %d exceeds 1000", n)
		}
	} else if nextStep != "" {
		if n := utf8.RuneCountInString(nextStep); n < 10 || n > 1000 {
			if n < 10 {
				return acceptedCheckpoint{}, "next_step_too_short", fmt.Errorf("next_step length %d is below 10", n)
			}
			return acceptedCheckpoint{}, "next_step_too_long", fmt.Errorf("next_step length %d exceeds 1000", n)
		}
	}
	blockedReason := ""
	if payload.BlockedReason != nil {
		blockedReason = strings.TrimSpace(*payload.BlockedReason)
	}
	if status == checkpointStatusBlocked && blockedReason == "" {
		return acceptedCheckpoint{}, "missing_blocked_reason", errors.New("blocked_reason is required for blocked")
	}
	if blockedReason != "" && utf8.RuneCountInString(blockedReason) > 1000 {
		return acceptedCheckpoint{}, "blocked_reason_too_long", errors.New("blocked_reason exceeds 1000 characters")
	}
	if payload.UpdatedAt == nil {
		return acceptedCheckpoint{}, "missing_updated_at", errors.New("updated_at is required")
	}
	updatedAtRaw := strings.TrimSpace(*payload.UpdatedAt)
	updatedAt, err := time.Parse(time.RFC3339Nano, updatedAtRaw)
	if err != nil {
		return acceptedCheckpoint{}, "invalid_updated_at", err
	}
	return acceptedCheckpoint{
		Version:       *payload.Version,
		Status:        status,
		Summary:       summary,
		Evidence:      evidence,
		NextStep:      nextStep,
		BlockedReason: blockedReason,
		UpdatedAt:     updatedAt,
	}, "", nil
}

// normalizeCheckpointText ignores punctuation and whitespace so punctuation-
// only rewrites cannot mint a new checkpoint digest or a "new" evidence item.
func normalizeCheckpointText(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func checkpointDigest(cp acceptedCheckpoint) string {
	h := sha256.New()
	write := func(s string) {
		_, _ = io.WriteString(h, normalizeCheckpointText(s))
		_, _ = h.Write([]byte{0})
	}
	write(cp.Status)
	write(cp.Summary)
	for _, item := range cp.Evidence {
		write(item)
	}
	_, _ = h.Write([]byte{1})
	write(cp.NextStep)
	write(cp.BlockedReason)
	return hex.EncodeToString(h.Sum(nil))
}

func checkpointEvidenceSet(cp acceptedCheckpoint) map[string]struct{} {
	set := make(map[string]struct{}, len(cp.Evidence))
	for _, item := range cp.Evidence {
		set[normalizeCheckpointText(item)] = struct{}{}
	}
	return set
}

func checkpointHasNewEvidence(current acceptedCheckpoint, previous map[string]struct{}) bool {
	if previous == nil {
		return true
	}
	for _, item := range current.Evidence {
		if _, ok := previous[normalizeCheckpointText(item)]; !ok {
			return true
		}
	}
	return false
}

// checkpointStatSignature identifies a filesystem version without reading the
// file. Tick only reads when this signature changes.
func checkpointStatSignature(info fs.FileInfo) string {
	if info == nil {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", info.ModTime().UnixNano(), info.Size(), uint32(info.Mode()))
}

// readCheckpointFile returns the raw bytes and stat signature, or a rejection
// reason. It refuses symlinks and non-regular files before opening them, and
// reads at most MaxCheckpointBytes+1.
func readCheckpointFile(workDir string) ([]byte, string, string, error) {
	rel := progressguard.CheckpointRelPath
	if workDir == "" {
		info, err := os.Lstat(rel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, "", "", fs.ErrNotExist
			}
			return nil, "", "stat_failed", err
		}
		sig := checkpointStatSignature(info)
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, sig, "symlink", errors.New("checkpoint must not be a symlink")
		}
		if !info.Mode().IsRegular() {
			return nil, sig, "not_regular_file", errors.New("checkpoint must be a regular file")
		}
		if info.Size() > progressguard.MaxCheckpointBytes {
			return nil, sig, "too_large", errors.New("checkpoint exceeds size limit")
		}
		f, err := os.Open(rel)
		if err != nil {
			return nil, sig, "read_failed", err
		}
		defer f.Close()
		return readLimitedCheckpoint(f, sig)
	}

	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, "", "stat_failed", err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", "", fs.ErrNotExist
		}
		return nil, "", "stat_failed", err
	}
	sig := checkpointStatSignature(info)
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, sig, "symlink", errors.New("checkpoint must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return nil, sig, "not_regular_file", errors.New("checkpoint must be a regular file")
	}
	if info.Size() > progressguard.MaxCheckpointBytes {
		return nil, sig, "too_large", errors.New("checkpoint exceeds size limit")
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, sig, "read_failed", err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil {
		return nil, sig, "read_failed", err
	}
	if !openedInfo.Mode().IsRegular() {
		return nil, sig, "not_regular_file", errors.New("checkpoint must be a regular file")
	}
	if openedInfo.Size() > progressguard.MaxCheckpointBytes {
		return nil, sig, "too_large", errors.New("checkpoint exceeds size limit")
	}
	sig = checkpointStatSignature(openedInfo)
	return readLimitedCheckpoint(f, sig)
}

func readLimitedCheckpoint(f *os.File, sig string) ([]byte, string, string, error) {
	data, err := io.ReadAll(io.LimitReader(f, progressguard.MaxCheckpointBytes+1))
	if err != nil {
		return nil, sig, "read_failed", err
	}
	if len(data) > progressguard.MaxCheckpointBytes {
		return nil, sig, "too_large", errors.New("checkpoint exceeds size limit")
	}
	return data, sig, "", nil
}

// checkpointSummaryStatus describes the current checkpoint state for reminder
// facts without exposing its content.
func checkpointSummaryStatus(hasAccepted bool, acceptedStatus, invalidReason string) string {
	if invalidReason != "" {
		return "invalid (" + invalidReason + ")"
	}
	if hasAccepted {
		return "accepted (status=" + acceptedStatus + ")"
	}
	return "none"
}

// checkpointPathForWorkDir returns the absolute checkpoint path when a workdir
// is known. Unit tests without a workdir fall back to the relative path.
func checkpointPathForWorkDir(workDir string) string {
	if workDir == "" {
		return progressguard.CheckpointRelPath
	}
	return filepath.Join(workDir, progressguard.CheckpointRelPath)
}
