package collabimport

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RenderJSON renders the report with stable indentation for evidence files.
func RenderJSON(rep *Report) ([]byte, error) {
	if rep == nil {
		return nil, fmt.Errorf("report is nil")
	}
	return json.MarshalIndent(rep, "", "  ")
}

// RenderMarkdown renders a compact human-readable report for reviewers and QA.
func RenderMarkdown(rep *Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Authorized Sample Mapping, Import and Reverse Reconciliation Report\n\n")
	fmt.Fprintf(&b, "- Format: `%s`\n", rep.Format)
	fmt.Fprintf(&b, "- Status: `%s`\n", rep.Status)
	if rep.PauseReason != "" {
		fmt.Fprintf(&b, "- Pause reason: `%s`\n", rep.PauseReason)
	}
	if rep.BuildSHA != "" {
		fmt.Fprintf(&b, "- Build SHA: `%s`\n", rep.BuildSHA)
	}
	fmt.Fprintf(&b, "- Generated at: `%s`\n", rep.GeneratedAt)
	if rep.RunID != "" {
		fmt.Fprintf(&b, "- Run ID: `%s`\n", rep.RunID)
	}
	if rep.Source != "" {
		fmt.Fprintf(&b, "- Source / batch: `%s` / `%s`\n", rep.Source, rep.Batch)
	}
	if rep.ManifestSHA256 != "" {
		fmt.Fprintf(&b, "- Manifest SHA-256: `%s`\n", rep.ManifestSHA256)
	}
	if rep.SampleSHA256 != "" {
		fmt.Fprintf(&b, "- Sample SHA-256: `%s`\n", rep.SampleSHA256)
	}
	fmt.Fprintf(&b, "- Orphans: %d\n", rep.Orphans.Count)
	fmt.Fprintf(&b, "- Quarantined: %d\n", len(rep.Quarantined))
	fmt.Fprintf(&b, "- Cutover: state=`%s` writes_closed=%t queue_frozen=%t read_path=`%s`\n",
		rep.Cutover.State, rep.Cutover.WritesClosed, rep.Cutover.QueueFrozen, rep.Cutover.ReadPath)

	fmt.Fprintf(&b, "\n## Checks\n\n")
	fmt.Fprintf(&b, "| Check | Result |\n|---|---|\n")
	checkRows := []struct {
		name string
		ok   bool
	}{
		{"source_accounting", rep.Checks.SourceAccounting},
		{"authorized_set", rep.Checks.AuthorizedSet},
		{"no_privilege_escalation", rep.Checks.NoPrivilegeEscalation},
		{"orphan_zero", rep.Checks.OrphanZero},
		{"sample_download", rep.Checks.SampleDownload},
		{"rerun_zero_new", rep.Checks.RerunZeroNew},
		{"quarantine_zero", rep.Checks.QuarantineZero},
		{"tenant_preflight", rep.Checks.TenantPreflight},
		{"db_consistent", rep.Checks.DBConsistent},
	}
	for _, row := range checkRows {
		fmt.Fprintf(&b, "| %s | %s |\n", row.name, passLabel(row.ok))
	}
	fmt.Fprintf(&b, "| **passed** | **%s** |\n", passLabel(rep.Checks.Passed))

	fmt.Fprintf(&b, "\n## Counts\n\n")
	fmt.Fprintf(&b, "| Kind | Source | Authorized | Success | Existing | Created | Quarantined | Unauthorized | Excluded |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, c := range rep.Counts {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d | %d | %d | %d |\n",
			c.Kind, c.SourceTotal, c.AuthorizedTotal, c.Success, c.Existing, c.Created, c.Quarantined, c.UnauthorizedSkipped, c.Excluded)
	}
	t := rep.Totals
	fmt.Fprintf(&b, "| **total** | %d | %d | %d | %d | %d | %d | %d | %d |\n",
		t.SourceTotal, t.AuthorizedTotal, t.Success, t.Existing, t.Created, t.Quarantined, t.UnauthorizedSkipped, t.Excluded)

	if len(rep.BlockingIssues) > 0 {
		fmt.Fprintf(&b, "\n## Blocking Issues\n\n")
		for _, issue := range rep.BlockingIssues {
			fmt.Fprintf(&b, "- %s\n", issue)
		}
	}

	if len(rep.Quarantined) > 0 {
		fmt.Fprintf(&b, "\n## Quarantined Items\n\n")
		fmt.Fprintf(&b, "| Kind | Old ID | Reason | Field | Stage | Detail |\n|---|---|---|---|---|---|\n")
		for _, q := range rep.Quarantined {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
				q.Kind, q.OldID, q.Reason, q.Field, q.Stage, escapeTable(q.Detail))
		}
	}

	fmt.Fprintf(&b, "\n## Authorization Diff\n\n")
	fmt.Fprintf(&b, "- Expected grants: %d\n- Actual grants: %d\n- Diff: %d\n- Passed: %t\n",
		rep.Authorization.ExpectedGrants, rep.Authorization.ActualGrants, rep.Authorization.Diff, rep.Authorization.Passed)
	if len(rep.Authorization.Extra) > 0 {
		fmt.Fprintf(&b, "- Extra grants: %s\n", strings.Join(rep.Authorization.Extra, ", "))
	}
	if len(rep.Authorization.Missing) > 0 {
		fmt.Fprintf(&b, "- Missing grants: %s\n", strings.Join(rep.Authorization.Missing, ", "))
	}
	if len(rep.Authorization.MissingAuthorized) > 0 {
		fmt.Fprintf(&b, "- Authorized entries missing from sample: %s\n", strings.Join(rep.Authorization.MissingAuthorized, ", "))
	}
	for _, note := range rep.Authorization.Notes {
		fmt.Fprintf(&b, "- Note: %s\n", note)
	}

	if len(rep.Orphans.Items) > 0 {
		fmt.Fprintf(&b, "\n## Orphans\n\n")
		fmt.Fprintf(&b, "| Kind | Old ID | New ID | Reason |\n|---|---|---|---|\n")
		for _, o := range rep.Orphans.Items {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", o.Kind, o.OldID, o.NewID, escapeTable(o.Reason))
		}
	}

	fmt.Fprintf(&b, "\n## Sample Download Verification\n\n")
	fmt.Fprintf(&b, "- Checked: %d, passed: %d, failed: %d\n", rep.SampleDownload.Checked, rep.SampleDownload.Passed, rep.SampleDownload.Failed)
	if len(rep.SampleDownload.Items) > 0 {
		fmt.Fprintf(&b, "\n| File Old ID | Attachment | Filename | Size | SHA-256 | Passed | Reason |\n|---|---|---|---:|---|---|---|\n")
		for _, item := range rep.SampleDownload.Items {
			fmt.Fprintf(&b, "| %s | %s | %s | %d | `%s` | %t | %s |\n",
				item.FileOldID, item.AttachmentID, escapeTable(item.Filename), item.SizeBytes, item.SHA256, item.Passed, escapeTable(item.Reason))
		}
	}

	fmt.Fprintf(&b, "\n## Rerun\n\n")
	fmt.Fprintf(&b, "- Prior run found: %t\n- Created: %d\n- Existing: %d\n- New on rerun: %d\n- Passed: %t\n",
		rep.Rerun.PriorRunFound, rep.Rerun.Created, rep.Rerun.Existing, rep.Rerun.NewOnRerun, rep.Rerun.Passed)

	fmt.Fprintf(&b, "\n## Tenant Preflight\n\n")
	fmt.Fprintf(&b, "- Tenant ID: `%s`\n- Target IDs verified: %t\n- Verified users: %d\n- Pending conflicts: %d\n- Ready for tenant mode: %t\n",
		rep.TenantPreflight.TenantID, rep.TenantPreflight.TargetIDsVerified, rep.TenantPreflight.VerifiedUsers,
		rep.TenantPreflight.PendingConflicts, rep.TenantPreflight.ReadyForTenantMode)
	if len(rep.TenantPreflight.ConflictIDs) > 0 {
		fmt.Fprintf(&b, "- Conflict IDs: %s\n", strings.Join(rep.TenantPreflight.ConflictIDs, ", "))
	}
	for _, issue := range rep.TenantPreflight.Issues {
		fmt.Fprintf(&b, "- Issue: %s\n", issue)
	}

	fmt.Fprintf(&b, "\n## DB Window\n\n")
	if rep.DB.AppliedAt != "" {
		fmt.Fprintf(&b, "- Applied at: `%s`\n", rep.DB.AppliedAt)
	}
	if len(rep.DB.RowsByKind) > 0 {
		keys := make([]string, 0, len(rep.DB.RowsByKind))
		for k := range rep.DB.RowsByKind {
			keys = append(keys, k)
		}
		sortStrings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, rep.DB.RowsByKind[k]))
		}
		fmt.Fprintf(&b, "- Rows by kind: %s\n", strings.Join(parts, ", "))
	}
	if len(rep.DB.EventIDs) > 0 {
		fmt.Fprintf(&b, "- Event IDs: %s\n", strings.Join(rep.DB.EventIDs, ", "))
	}
	if len(rep.DB.ImportedIDs) > 0 {
		fmt.Fprintf(&b, "- Imported IDs: see JSON report (`db.imported_ids`)\n")
	}

	if len(rep.Excluded) > 0 || len(rep.UnauthorizedSkipped) > 0 {
		fmt.Fprintf(&b, "\n## Excluded / Unauthorized\n\n")
		for _, e := range rep.Excluded {
			fmt.Fprintf(&b, "- Excluded: `%s:%s`\n", e.Kind, e.OldID)
		}
		for _, u := range rep.UnauthorizedSkipped {
			fmt.Fprintf(&b, "- Unauthorized skipped: `%s:%s`\n", u.Kind, u.OldID)
		}
	}

	if len(rep.Notes) > 0 {
		fmt.Fprintf(&b, "\n## Notes\n\n")
		for _, note := range rep.Notes {
			fmt.Fprintf(&b, "- %s\n", note)
		}
	}
	return b.String()
}

func passLabel(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

func escapeTable(v string) string {
	v = strings.ReplaceAll(v, "|", "\\|")
	v = strings.ReplaceAll(v, "\n", " ")
	return v
}

func sortStrings(v []string) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// WriteReportFiles writes the JSON and Markdown reports into dir, creating the
// directory when needed. It returns the two written paths.
func WriteReportFiles(rep *Report, dir string) (jsonPath, mdPath string, err error) {
	if strings.TrimSpace(dir) == "" {
		return "", "", fmt.Errorf("report directory is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("create report directory: %w", err)
	}
	jsonData, err := RenderJSON(rep)
	if err != nil {
		return "", "", err
	}
	jsonPath = filepath.Join(dir, "import-report.json")
	if err := os.WriteFile(jsonPath, append(jsonData, '\n'), 0o644); err != nil {
		return "", "", fmt.Errorf("write JSON report: %w", err)
	}
	mdPath = filepath.Join(dir, "import-report.md")
	if err := os.WriteFile(mdPath, []byte(RenderMarkdown(rep)), 0o644); err != nil {
		return "", "", fmt.Errorf("write Markdown report: %w", err)
	}
	return jsonPath, mdPath, nil
}
