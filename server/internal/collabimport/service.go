package collabimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// RollbackOptions carries the mandatory safety assertion for a destructive
// rollback: only an isolated database or a verified backup may be rolled back.
type RollbackOptions struct {
	IsolatedDB     bool
	VerifiedBackup bool
}

// Service orchestrates plan, apply, reconcile, cutover, fallback and rollback
// against an isolated PostgreSQL database. Import state is persisted in
// collab.projection, mappings in collab.import_map, history in collab.event and
// audit in audit_event; upstream master tables are never modified.
type Service struct {
	Pool        *pgxpool.Pool
	Now         func() time.Time
	BuildSHA    string
	SampleLimit int
	Conflicts   ConflictChecker
}

// NewService builds a Service using the system clock and the default
// tenantmigrate conflict checker.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{Pool: pool}
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// storedState is the durable import/cutover state stored in collab.projection.
type storedState struct {
	Report         *Report       `json:"report,omitempty"`
	Cutover        CutoverReport `json:"cutover"`
	AppliedAt      string        `json:"applied_at,omitempty"`
	SampleSHA256   string        `json:"sample_sha256,omitempty"`
	ManifestSHA256 string        `json:"manifest_sha256,omitempty"`
	Runs           int           `json:"runs"`
	LastEventIDs   []string      `json:"last_event_ids,omitempty"`
	LastAction     string        `json:"last_action,omitempty"`
	UpdatedAt      string        `json:"updated_at,omitempty"`
}

func newStoredState() *storedState {
	return &storedState{Cutover: CutoverReport{State: CutoverOldRead, ReadPath: "old"}}
}

func (st *storedState) normalize() {
	if st.Cutover.State == "" {
		st.Cutover.State = CutoverOldRead
	}
	if st.Cutover.ReadPath == "" {
		st.Cutover.ReadPath = "old"
	}
	if st.Cutover.State == CutoverNewRead || st.Cutover.State == StatusSwitched {
		st.Cutover.State = CutoverNewRead
		st.Cutover.ReadPath = "new"
	}
}

func zeroCounts() []KindCount {
	out := make([]KindCount, 0, len(allKinds()))
	for _, kind := range allKinds() {
		out = append(out, KindCount{Kind: kind})
	}
	return out
}

func newBaseReport(s *Service, in *Inputs) *Report {
	now := s.now()
	rep := &Report{
		Format:              ReportFormat,
		GeneratedAt:         now.Format(time.RFC3339),
		BuildSHA:            s.BuildSHA,
		Counts:              zeroCounts(),
		Quarantined:         []QuarantineItem{},
		Excluded:            []ExcludedItem{},
		UnauthorizedSkipped: []ObjectRef{},
		Authorization: AuthDiff{
			Missing: []string{}, Extra: []string{}, Notes: []string{},
		},
		Orphans:        OrphanReport{Items: []OrphanItem{}},
		SampleDownload: SampleDownloadReport{Items: []SampleDownloadItem{}},
		Cutover:        CutoverReport{State: CutoverOldRead, ReadPath: "old"},
	}
	rep.Totals.Kind = "total"
	if in != nil {
		rep.ManifestSHA256 = in.ManifestSHA256
		rep.SampleSHA256 = in.SampleSHA256
		if in.Manifest != nil {
			m := in.Manifest
			rep.Source = m.Source
			rep.Batch = m.Batch
			rep.OperatorUserID = m.OperatorUserID
			if m.Target.TenantID != "" && m.Source != "" && m.Batch != "" {
				rep.RunID = RunID(m.Target.TenantID, m.Source, m.Batch)
			}
		}
	}
	return rep
}

// earlyReport returns a terminal report before any database work for missing
// authorized inputs (paused) or invalid input validation (blocked).
func (s *Service) earlyReport(in *Inputs) (*Report, bool) {
	if in == nil {
		in = &Inputs{Paused: true, PauseReason: PauseMissingSample, Blocking: []string{}}
	}
	rep := newBaseReport(s, in)
	if in.Paused {
		rep.Status = StatusPaused
		rep.PauseReason = in.PauseReason
		if rep.PauseReason == "" {
			rep.PauseReason = PauseMissingSample
		}
		rep.BlockingIssues = append(rep.BlockingIssues, in.Blocking...)
		rep.Notes = append(rep.Notes, "import paused before any write: authorized sample or authorization manifest is missing")
		return rep, true
	}
	if len(in.Blocking) > 0 {
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, in.Blocking...)
		rep.Notes = append(rep.Notes, "import blocked by input validation; no writes performed")
		return rep, true
	}
	if in.Manifest == nil || in.Sample == nil {
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "authorized manifest and sample must decode to objects")
		rep.Notes = append(rep.Notes, "import blocked by input validation; no writes performed")
		return rep, true
	}
	return rep, false
}

func (s *Service) blockedFromState(in *Inputs, st *storedState, issues []string) *Report {
	rep := newBaseReport(s, in)
	rep.Status = StatusBlocked
	if st != nil {
		st.normalize()
		rep.Cutover = st.Cutover
		rep.DB.AppliedAt = st.AppliedAt
	}
	rep.BlockingIssues = append(rep.BlockingIssues, issues...)
	rep.Notes = append(rep.Notes, "import blocked before writes")
	return rep
}

func lockImport(ctx context.Context, q Querier, tenantID, source string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "collab_import:"+tenantID+":"+source)
	if err != nil {
		return fmt.Errorf("acquire import lock: %w", err)
	}
	return nil
}

func loadState(ctx context.Context, q Querier, tenantID, runID string) (*storedState, error) {
	var data []byte
	err := q.QueryRow(ctx, `
		SELECT data FROM collab.projection
		WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid
	`, tenantID, StateProjectionName, runID).Scan(&data)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return newStoredState(), nil
		}
		return nil, fmt.Errorf("load import state: %w", err)
	}
	st := newStoredState()
	if len(data) > 0 {
		if err := json.Unmarshal(data, st); err != nil {
			return nil, fmt.Errorf("decode import state: %w", err)
		}
	}
	st.normalize()
	return st, nil
}

func saveState(ctx context.Context, q Querier, in *Inputs, st *storedState, now time.Time) error {
	st.normalize()
	st.UpdatedAt = now.UTC().Format(time.RFC3339Nano)
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encode import state: %w", err)
	}
	tenantID := in.Manifest.Target.TenantID
	runID := RunID(tenantID, in.Manifest.Source, in.Manifest.Batch)
	_, err = q.Exec(ctx, `
		INSERT INTO collab.projection (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, source, id_ref, last_seq, data
		) VALUES (
			$1::uuid, 'tenant', NULL, NULL, $1::uuid, 1,
			$2::uuid, $2::uuid, $3, $3, $4, $5::uuid, 0, $6::jsonb
		)
		ON CONFLICT (tenant_id, source, id_ref) DO UPDATE SET
			rev = collab.projection.rev + 1,
			updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at,
			data = EXCLUDED.data
	`, tenantID, in.Manifest.OperatorUserID, now.UTC(), StateProjectionName, runID, string(data))
	if err != nil {
		return fmt.Errorf("save import state: %w", err)
	}
	return nil
}

func loadImportMapSummary(ctx context.Context, q Querier, tenantID, source string) (map[string][]string, map[string]int, error) {
	rows, err := q.Query(ctx, `
		SELECT old_id, new_id::text
		  FROM collab.import_map
		 WHERE tenant_id = $1::uuid AND source = $2
		 ORDER BY old_id
	`, tenantID, source)
	if err != nil {
		return nil, nil, fmt.Errorf("load import_map summary: %w", err)
	}
	defer rows.Close()
	ids := map[string][]string{}
	counts := map[string]int{}
	for rows.Next() {
		var oldKey, newID string
		if err := rows.Scan(&oldKey, &newID); err != nil {
			return nil, nil, err
		}
		kind, _, ok := splitOldKey(oldKey)
		if !ok {
			kind = "unknown"
		}
		ids[kind] = append(ids[kind], newID)
		counts[kind]++
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for kind := range ids {
		sort.Strings(ids[kind])
	}
	return ids, counts, nil
}

func fillDBWindow(ctx context.Context, q Querier, in *Inputs, st *storedState, rep *Report) error {
	ids, counts, err := loadImportMapSummary(ctx, q, in.Manifest.Target.TenantID, in.Manifest.Source)
	if err != nil {
		return err
	}
	rep.DB.ImportedIDs = ids
	rep.DB.RowsByKind = counts
	if st != nil {
		rep.DB.AppliedAt = st.AppliedAt
	}
	return nil
}

func (s *Service) buildEngineReport(ctx context.Context, q Querier, in *Inputs, pre preflightResult, st *storedState, e *engine, apply, write bool) (*Report, error) {
	rep := newBaseReport(s, in)
	rep.TenantPreflight = pre.preflight
	if st != nil {
		st.normalize()
		rep.Cutover = st.Cutover
	}
	if e.quarantined != nil {
		rep.Quarantined = e.quarantined
	}
	if e.excluded != nil {
		rep.Excluded = e.excluded
	}
	if e.unauthorized != nil {
		rep.UnauthorizedSkipped = e.unauthorized
	}
	rep.Counts = e.sortedCounts()

	diff, err := authorizationDiff(ctx, q, e)
	if err != nil {
		return nil, err
	}
	if diff.Missing == nil {
		diff.Missing = []string{}
	}
	if diff.Extra == nil {
		diff.Extra = []string{}
	}
	if diff.Notes == nil {
		diff.Notes = []string{}
	}
	rep.Authorization = diff

	orphans, err := orphanReport(ctx, q, e)
	if err != nil {
		return nil, err
	}
	rep.Orphans = orphans

	download, err := sampleDownloadReport(ctx, q, e, s.SampleLimit)
	if err != nil {
		return nil, err
	}
	rep.SampleDownload = download

	totals := e.totals()
	prior := st != nil && st.AppliedAt != "" && st.SampleSHA256 == in.SampleSHA256
	rerun := RerunReport{
		PriorRunFound: prior,
		Created:       totals.Created,
		Existing:      totals.Existing,
	}
	if prior {
		rerun.NewOnRerun = totals.Created
	}
	rerun.Passed = !prior || totals.Created == 0
	if !apply {
		// Dry-run planning never writes objects, so a non-zero "created" count
		// only means "would create" and is not a rerun violation.
		rerun.NewOnRerun = 0
		rerun.Passed = true
	}
	rep.Rerun = rerun

	buildChecks(rep, in, e)
	if err := fillDBWindow(ctx, q, in, st, rep); err != nil {
		return nil, err
	}
	return rep, nil
}

func failedChecks(rep *Report) []string {
	issues := []string{}
	if !rep.Checks.SourceAccounting {
		issues = append(issues, "source_accounting failed: source_total must equal success+quarantined+unauthorized_skipped+excluded and authorized_total must equal success+quarantined")
	}
	if !rep.Checks.AuthorizedSet {
		issues = append(issues, fmt.Sprintf("authorized_set failed: %d authorized entry(ies) missing from sample or authorization diff failed", len(rep.Authorization.MissingAuthorized)))
	}
	if !rep.Checks.NoPrivilegeEscalation {
		issues = append(issues, fmt.Sprintf("no_privilege_escalation failed: %d extra grant(s) and %d missing grant(s) compared with authorized expected grants", len(rep.Authorization.Extra), len(rep.Authorization.Missing)))
	}
	if !rep.Checks.OrphanZero {
		issues = append(issues, fmt.Sprintf("orphan_zero failed: %d orphan(s)", rep.Orphans.Count))
	}
	if !rep.Checks.SampleDownload {
		issues = append(issues, fmt.Sprintf("sample_download failed: %d of %d sampled attachment(s) did not verify", rep.SampleDownload.Failed, rep.SampleDownload.Checked))
	}
	if !rep.Checks.RerunZeroNew {
		issues = append(issues, fmt.Sprintf("rerun_zero_new failed: rerun created %d new object(s)", rep.Rerun.NewOnRerun))
	}
	if !rep.Checks.QuarantineZero {
		issues = append(issues, fmt.Sprintf("quarantine_zero failed: %d item(s) are quarantined for administrator adjudication", len(rep.Quarantined)))
	}
	if !rep.Checks.TenantPreflight {
		issues = append(issues, fmt.Sprintf("tenant_preflight failed: %d pending tenantmigrate conflict(s) or target verification issue(s)", rep.TenantPreflight.PendingConflicts))
	}
	if !rep.Checks.DBConsistent {
		issues = append(issues, "db_consistent failed: authorized source objects are not present in the database (import or incremental apply required)")
	}
	return issues
}

func appendImportEvent(ctx context.Context, tx pgx.Tx, s *Service, in *Inputs, eventType string, rep *Report, now time.Time) (trace.EventEnvelope, error) {
	m := in.Manifest
	tenantID := m.Target.TenantID
	runID := RunID(tenantID, m.Source, m.Batch)
	payload := map[string]any{
		"action":          eventType,
		"source":          m.Source,
		"batch":           m.Batch,
		"status":          rep.Status,
		"cutover_state":   rep.Cutover.State,
		"read_path":       rep.Cutover.ReadPath,
		"writes_closed":   rep.Cutover.WritesClosed,
		"queue_frozen":    rep.Cutover.QueueFrozen,
		"checks_passed":   rep.Checks.Passed,
		"checks":          rep.Checks,
		"totals":          rep.Totals,
		"quarantined":     len(rep.Quarantined),
		"orphans":         rep.Orphans.Count,
		"sample_sha256":   in.SampleSHA256,
		"manifest_sha256": in.ManifestSHA256,
		"build_sha":       s.BuildSHA,
		"blocking_issues": rep.BlockingIssues,
		"rows_by_kind":    rep.DB.RowsByKind,
		"auth_diff":       rep.Authorization.Diff,
		"auth_extra":      len(rep.Authorization.Extra),
		"sample_checked":  rep.SampleDownload.Checked,
		"sample_failed":   rep.SampleDownload.Failed,
		"rerun_new":       rep.Rerun.NewOnRerun,
		"db_consistent":   rep.Checks.DBConsistent,
	}
	scope := collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: tenantID}
	store := trace.NewPGEventStore(s.Pool, s.Pool)
	return store.AppendTx(ctx, tx, trace.EventInput{
		TenantID:   tenantID,
		Scope:      scope,
		Source:     EventSource,
		EntityType: "collab_import_run",
		EntityID:   runID,
		StreamID:   "collab_import_run:" + runID,
		Type:       eventType,
		Actor:      trace.UserActor(m.OperatorUserID),
		OccurredAt: now.UTC(),
		Refs:       map[string]any{"tenant_id": tenantID},
		Payload:    payload,
	})
}

func recordImportAudit(ctx context.Context, q Querier, in *Inputs, action, result, reason string, rep *Report, now time.Time) error {
	m := in.Manifest
	tenantID := m.Target.TenantID
	runID := RunID(tenantID, m.Source, m.Batch)
	metadata := map[string]any{
		"source":          m.Source,
		"batch":           m.Batch,
		"status":          rep.Status,
		"cutover_state":   rep.Cutover.State,
		"checks_passed":   rep.Checks.Passed,
		"sample_sha256":   in.SampleSHA256,
		"manifest_sha256": in.ManifestSHA256,
		"build_sha":       buildSHAOf(rep),
		"quarantined":     len(rep.Quarantined),
		"orphans":         rep.Orphans.Count,
		"auth_diff":       rep.Authorization.Diff,
		"auth_extra":      len(rep.Authorization.Extra),
		"rows_by_kind":    rep.DB.RowsByKind,
		"blocking_issues": rep.BlockingIssues,
	}
	return audit.Record(ctx, q, audit.Event{
		OccurredAt: now.UTC(),
		TenantID:   tenantID,
		Category:   "collab_import",
		Action:     action,
		ActorType:  "user",
		ActorID:    m.OperatorUserID,
		TargetType: "collab_import_run",
		TargetID:   runID,
		Result:     result,
		ReasonCode: reason,
		Metadata:   metadata,
	})
}

func buildSHAOf(rep *Report) string {
	if rep == nil {
		return ""
	}
	return rep.BuildSHA
}

func (s *Service) bestEffortAuditFailure(ctx context.Context, in *Inputs, action string, cause error) {
	if s.Pool == nil || in == nil || in.Manifest == nil {
		return
	}
	now := s.now()
	rep := newBaseReport(s, in)
	rep.Status = StatusBlocked
	rep.BlockingIssues = append(rep.BlockingIssues, cause.Error())
	_ = recordImportAudit(ctx, s.Pool, in, action, audit.ResultFailure, "error", rep, now)
}

// Plan performs the read-only mapping preview and preflight without writing
// import rows, events, audit records or state.
func (s *Service) Plan(ctx context.Context, in *Inputs) (*Report, error) {
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for plan")
		return rep, nil
	}
	tenantID := in.Manifest.Target.TenantID
	runID := RunID(tenantID, in.Manifest.Source, in.Manifest.Batch)
	st, err := loadState(ctx, s.Pool, tenantID, runID)
	if err != nil {
		return nil, err
	}
	pre := runPreflight(ctx, s.Pool, s.Pool, in, s.Conflicts)
	if pre.blocking {
		rep := s.blockedFromState(in, st, pre.issues)
		rep.TenantPreflight = pre.preflight
		return rep, nil
	}
	now := s.now()
	e := newEngine(ctx, s.Pool, in, pre.target, now, false, false)
	if err := e.run(); err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypePlanned, err)
		return nil, err
	}
	rep, err := s.buildEngineReport(ctx, s.Pool, in, pre, st, e, false, false)
	if err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypePlanned, err)
		return nil, err
	}
	rep.Status = StatusPlanned
	rep.Notes = append(rep.Notes, "dry-run plan: no import rows, mappings, events, audit records or state were written")
	return rep, nil
}

// Apply executes the staged import inside one transaction: preflight,
// organization -> people/roles -> bindings -> requirements/history -> edges and
// files, then reverse reconciliation, event and audit in the same transaction.
func (s *Service) Apply(ctx context.Context, in *Inputs) (*Report, error) {
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for apply")
		return rep, nil
	}
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin apply transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if st.Cutover.WritesClosed || st.Cutover.State == CutoverNewRead || st.Cutover.State == StatusWritesClosed {
		issues := []string{"apply refused: writes are closed or the new read path is active; reconcile/fallback/rollback first"}
		return s.blockedFromState(in, st, issues), nil
	}

	pre := runPreflight(ctx, s.Pool, tx, in, s.Conflicts)
	if pre.blocking {
		rep := s.blockedFromState(in, st, pre.issues)
		rep.TenantPreflight = pre.preflight
		return rep, nil
	}

	e := newEngine(ctx, tx, in, pre.target, now, true, true)
	if err := e.run(); err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypeApplied, err)
		return nil, err
	}
	rep, err := s.buildEngineReport(ctx, tx, in, pre, st, e, true, true)
	if err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypeApplied, err)
		return nil, err
	}
	rep.Status = StatusApplied
	appliedAt := now.UTC().Format(time.RFC3339Nano)
	rep.DB.AppliedAt = appliedAt
	if !rep.Checks.Passed {
		rep.Notes = append(rep.Notes, "batch applied with failing checks: "+strings.Join(failedChecks(rep), "; "))
	}

	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeApplied, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append applied event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeApplied, audit.ResultSuccess, "", rep, now); err != nil {
		return nil, fmt.Errorf("record apply audit: %w", err)
	}

	st.AppliedAt = appliedAt
	st.SampleSHA256 = in.SampleSHA256
	st.ManifestSHA256 = in.ManifestSHA256
	st.Runs++
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusApplied
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit apply: %w", err)
	}
	return rep, nil
}

// Reconcile performs a read-only reverse reconciliation against the database,
// records an event and audit entry, and never changes the cutover state.
func (s *Service) Reconcile(ctx context.Context, in *Inputs) (*Report, error) {
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for reconcile")
		return rep, nil
	}
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reconcile transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	pre := runPreflight(ctx, s.Pool, tx, in, s.Conflicts)
	if pre.blocking {
		rep := s.blockedFromState(in, st, pre.issues)
		rep.TenantPreflight = pre.preflight
		return rep, nil
	}
	e := newEngine(ctx, tx, in, pre.target, now, true, false)
	if err := e.run(); err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypeReconciled, err)
		return nil, err
	}
	rep, err := s.buildEngineReport(ctx, tx, in, pre, st, e, true, false)
	if err != nil {
		s.bestEffortAuditFailure(ctx, in, EventTypeReconciled, err)
		return nil, err
	}
	rep.Cutover = st.Cutover
	rep.DB.AppliedAt = st.AppliedAt
	if rep.Checks.Passed {
		rep.Status = StatusReconciled
	} else {
		rep.Status = StatusReconcileFailed
		rep.BlockingIssues = append(rep.BlockingIssues, failedChecks(rep)...)
	}

	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeReconciled, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append reconcile event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	auditResult := audit.ResultSuccess
	reason := ""
	if !rep.Checks.Passed {
		auditResult = audit.ResultFailure
		reason = "reconcile_checks_failed"
	}
	if err := recordImportAudit(ctx, tx, in, EventTypeReconciled, auditResult, reason, rep, now); err != nil {
		return nil, fmt.Errorf("record reconcile audit: %w", err)
	}
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusReconciled
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit reconcile: %w", err)
	}
	return rep, nil
}

// Cutover implements the two-phase switch. closeWrites records the stop-write
// boundary while the old read path remains active. switchRead runs an
// incremental reconcile and either moves reads to the new path or fails over to
// the old read path with writes closed and the queue frozen.
func (s *Service) Cutover(ctx context.Context, in *Inputs, closeWrites, switchRead bool) (*Report, error) {
	if !closeWrites && !switchRead {
		return nil, errors.New("cutover requires closeWrites or switchRead")
	}
	if closeWrites && switchRead {
		return nil, errors.New("cutover accepts closeWrites or switchRead, not both")
	}
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for cutover")
		return rep, nil
	}
	if closeWrites {
		return s.cutoverCloseWrites(ctx, in)
	}
	return s.cutoverSwitch(ctx, in)
}

func (s *Service) cutoverCloseWrites(ctx context.Context, in *Inputs) (*Report, error) {
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin cutover transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if st.AppliedAt == "" {
		return s.blockedFromState(in, st, []string{"close writes refused: no applied import exists for this run"}), nil
	}
	if st.Cutover.State == CutoverNewRead || st.Cutover.State == StatusSwitched {
		return s.blockedFromState(in, st, []string{"close writes refused: new read path is already active"}), nil
	}
	if st.Cutover.WritesClosed {
		rep := newBaseReport(s, in)
		rep.Status = StatusWritesClosed
		rep.Cutover = st.Cutover
		rep.DB.AppliedAt = st.AppliedAt
		rep.Notes = append(rep.Notes, "writes are already closed; read path remains "+st.Cutover.ReadPath)
		return rep, nil
	}
	cutover := CutoverReport{
		State:        StatusWritesClosed,
		WritesClosed: true,
		QueueFrozen:  false,
		ReadPath:     "old",
	}
	rep := newBaseReport(s, in)
	rep.Status = StatusWritesClosed
	rep.Cutover = cutover
	rep.DB.AppliedAt = st.AppliedAt
	rep.Notes = append(rep.Notes, "writes closed at the import boundary; queue not frozen yet; read path remains old")
	if err := fillDBWindow(ctx, tx, in, st, rep); err != nil {
		return nil, err
	}
	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeCutover, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append cutover event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeCutover, audit.ResultSuccess, "writes_closed", rep, now); err != nil {
		return nil, fmt.Errorf("record cutover audit: %w", err)
	}
	st.Cutover = cutover
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusWritesClosed
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit cutover close: %w", err)
	}
	return rep, nil
}

func fallbackCutover() CutoverReport {
	return CutoverReport{
		State:              CutoverFallback,
		WritesClosed:       true,
		QueueFrozen:        true,
		ReadPath:           "old",
		NewWritesPreserved: true,
		ReplayRequired:     true,
	}
}

func (s *Service) cutoverSwitch(ctx context.Context, in *Inputs) (*Report, error) {
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin switch transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if st.AppliedAt == "" {
		return s.blockedFromState(in, st, []string{"switch refused: no applied import exists for this run"}), nil
	}
	if st.Cutover.State == CutoverNewRead || st.Cutover.State == StatusSwitched {
		return s.blockedFromState(in, st, []string{"switch refused: new read path is already active"}), nil
	}
	if !st.Cutover.WritesClosed {
		return s.blockedFromState(in, st, []string{"switch refused: close writes before switching the read path"}), nil
	}

	pre := runPreflight(ctx, s.Pool, tx, in, s.Conflicts)
	if pre.blocking {
		return s.failoverSwitch(ctx, tx, in, st, nil, pre.preflight, pre.issues, now)
	}

	sub, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin incremental savepoint: %w", err)
	}
	defer func() { _ = sub.Rollback(ctx) }()
	e := newEngine(ctx, sub, in, pre.target, now, true, true)
	if err := e.run(); err != nil {
		return nil, fmt.Errorf("incremental reconcile before switch: %w", err)
	}
	rep, err := s.buildEngineReport(ctx, sub, in, pre, st, e, true, true)
	if err != nil {
		return nil, fmt.Errorf("evaluate switch checks: %w", err)
	}
	rep.Cutover = st.Cutover
	if !rep.Checks.Passed {
		_ = sub.Rollback(ctx)
		return s.failoverSwitch(ctx, tx, in, st, rep, pre.preflight, failedChecks(rep), now)
	}
	if err := sub.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit incremental reconcile: %w", err)
	}

	cutover := CutoverReport{
		State:        CutoverNewRead,
		WritesClosed: false,
		QueueFrozen:  false,
		ReadPath:     "new",
	}
	rep.Status = StatusSwitched
	rep.Cutover = cutover
	rep.DB.AppliedAt = st.AppliedAt
	rep.Notes = append(rep.Notes, "incremental reconcile passed; writes reopened on the new read path")
	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeCutover, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append switch event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeCutover, audit.ResultSuccess, "switched_new_read", rep, now); err != nil {
		return nil, fmt.Errorf("record switch audit: %w", err)
	}
	st.Cutover = cutover
	st.SampleSHA256 = in.SampleSHA256
	st.ManifestSHA256 = in.ManifestSHA256
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusSwitched
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit switch: %w", err)
	}
	return rep, nil
}

// failoverSwitch records the failure path: writes stay closed, the queue is
// frozen, reads return to the old path and existing new writes plus audit are
// preserved for replay. It runs in the caller's transaction.
func (s *Service) failoverSwitch(ctx context.Context, tx pgx.Tx, in *Inputs, st *storedState, rep *Report, pre TenantPreflightReport, issues []string, now time.Time) (*Report, error) {
	cutover := fallbackCutover()
	if rep == nil {
		rep = newBaseReport(s, in)
	}
	rep.Status = StatusFallbackOldRead
	rep.Cutover = cutover
	rep.TenantPreflight = pre
	rep.DB.AppliedAt = st.AppliedAt
	rep.BlockingIssues = append(rep.BlockingIssues, issues...)
	rep.Notes = append(rep.Notes, "switch refused: writes remain closed, queue frozen, old read path restored; existing writes, events and audit preserved for replay")
	if err := fillDBWindow(ctx, tx, in, st, rep); err != nil {
		return nil, err
	}
	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeFallback, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append fallback event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeFallback, audit.ResultFailure, "cutover_checks_failed", rep, now); err != nil {
		return nil, fmt.Errorf("record fallback audit: %w", err)
	}
	st.Cutover = cutover
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusFallbackOldRead
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit fallback: %w", err)
	}
	return rep, nil
}

// Fallback forces the failure path immediately: writes closed, queue frozen,
// old read path active, new writes and audit preserved for replay.
func (s *Service) Fallback(ctx context.Context, in *Inputs) (*Report, error) {
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for fallback")
		return rep, nil
	}
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin fallback transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if st.AppliedAt == "" {
		return s.blockedFromState(in, st, []string{"fallback refused: no applied import exists for this run"}), nil
	}
	cutover := fallbackCutover()
	rep := newBaseReport(s, in)
	rep.Status = StatusFallbackOldRead
	rep.Cutover = cutover
	rep.DB.AppliedAt = st.AppliedAt
	rep.Notes = append(rep.Notes, "forced fallback: writes closed, queue frozen, old read path restored; new writes, events and audit preserved for replay")
	if err := fillDBWindow(ctx, tx, in, st, rep); err != nil {
		return nil, err
	}
	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeFallback, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append fallback event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeFallback, audit.ResultFailure, "forced_fallback", rep, now); err != nil {
		return nil, fmt.Errorf("record fallback audit: %w", err)
	}
	st.Cutover = cutover
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusFallbackOldRead
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit fallback: %w", err)
	}
	return rep, nil
}

var rollbackTables = []struct {
	kind  string
	table string
}{
	{KindFile, "attachment"},
	{KindEdge, "relation"},
	{KindChange, "change_req"},
	{KindReview, "review"},
	{KindNote, "note"},
	{KindBaseline, "baseline"},
	{KindRequirement, "requirement"},
	{KindBinding, "binding"},
	{KindMember, "org_member"},
	{KindTeam, "org"},
}

var newWriteTables = []string{
	"org", "org_member", "binding", "requirement", "note",
	"attachment", "review", "baseline", "change_req", "relation",
}

func detectNewWrites(ctx context.Context, q Querier, tenantID, appliedAt string) (int, map[string]int, error) {
	total := 0
	byTable := map[string]int{}
	for _, table := range newWriteTables {
		var count int
		err := q.QueryRow(ctx, fmt.Sprintf(`
			SELECT count(*) FROM collab.%s
			 WHERE tenant_id = $1::uuid
			   AND (created_at > $2::timestamptz OR updated_at > $2::timestamptz)
		`, table), tenantID, appliedAt).Scan(&count)
		if err != nil {
			return 0, nil, fmt.Errorf("detect new writes in %s: %w", table, err)
		}
		if count > 0 {
			byTable[table] = count
			total += count
		}
	}
	return total, byTable, nil
}

// Rollback removes imported rows in reverse dependency order only with an
// isolated database or verified backup assertion and only when no new writes
// happened after the import was applied. Upstream core tables, events and
// audit records are never deleted.
func (s *Service) Rollback(ctx context.Context, in *Inputs, opts RollbackOptions) (*Report, error) {
	if rep, done := s.earlyReport(in); done {
		return rep, nil
	}
	if s.Pool == nil {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "database pool is required for rollback")
		return rep, nil
	}
	if !opts.IsolatedDB && !opts.VerifiedBackup {
		rep := newBaseReport(s, in)
		rep.Status = StatusBlocked
		rep.BlockingIssues = append(rep.BlockingIssues, "rollback refused: requires an isolated database (--isolated-db) or a verified backup (--verified-backup)")
		rep.Notes = append(rep.Notes, "no rows deleted")
		return rep, nil
	}
	now := s.now()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rollback transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	m := in.Manifest
	tenantID := m.Target.TenantID
	if err := lockImport(ctx, tx, tenantID, m.Source); err != nil {
		return nil, err
	}
	runID := RunID(tenantID, m.Source, m.Batch)
	st, err := loadState(ctx, tx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	if st.AppliedAt == "" {
		return s.blockedFromState(in, st, []string{"rollback refused: no applied import exists for this run"}), nil
	}
	if st.Cutover.State == CutoverNewRead || st.Cutover.State == StatusSwitched {
		return s.blockedFromState(in, st, []string{"rollback refused: new read path is active; invoke fallback to restore the old read path first"}), nil
	}
	newWrites, byTable, err := detectNewWrites(ctx, tx, tenantID, st.AppliedAt)
	if err != nil {
		return nil, err
	}
	if newWrites > 0 {
		tables := make([]string, 0, len(byTable))
		for table, count := range byTable {
			tables = append(tables, fmt.Sprintf("%s=%d", table, count))
		}
		sort.Strings(tables)
		issues := []string{fmt.Sprintf("rollback refused: %d new write(s) after applied_at %s (%s); preserve writes, events and audit for replay", newWrites, st.AppliedAt, strings.Join(tables, ", "))}
		rep := s.blockedFromState(in, st, issues)
		rep.Notes = append(rep.Notes, "no rows deleted; existing writes preserved for replay")
		return rep, nil
	}

	ids, _, err := loadImportMapSummary(ctx, tx, tenantID, m.Source)
	if err != nil {
		return nil, err
	}
	deleted := map[string]int{}
	// Clear requirement.current_baseline references before removing baselines.
	baselineIDs := ids[KindBaseline]
	reqIDs := ids[KindRequirement]
	if len(baselineIDs) > 0 && len(reqIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE collab.requirement
			   SET current_baseline = NULL, updated_at = $3
			 WHERE tenant_id = $1::uuid
			   AND id::text = ANY($2::text[])
			   AND current_baseline IS NOT NULL
			   AND current_baseline::text = ANY($4::text[])
		`, tenantID, reqIDs, now.UTC(), baselineIDs); err != nil {
			return nil, fmt.Errorf("clear current_baseline before rollback: %w", err)
		}
	}
	for _, item := range rollbackTables {
		tableIDs := ids[item.kind]
		if len(tableIDs) == 0 {
			deleted[item.kind] = 0
			continue
		}
		tag, err := tx.Exec(ctx, fmt.Sprintf(`
			DELETE FROM collab.%s
			 WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])
		`, item.table), tenantID, tableIDs)
		if err != nil {
			return nil, fmt.Errorf("rollback delete %s: %w", item.table, err)
		}
		deleted[item.kind] = int(tag.RowsAffected())
	}
	tag, err := tx.Exec(ctx, `DELETE FROM collab.import_map WHERE tenant_id = $1::uuid AND source = $2`, tenantID, m.Source)
	if err != nil {
		return nil, fmt.Errorf("rollback delete import_map: %w", err)
	}
	deleted["import_map"] = int(tag.RowsAffected())

	cutover := CutoverReport{
		State:        CutoverRolledBack,
		WritesClosed: false,
		QueueFrozen:  false,
		ReadPath:     "old",
	}
	rep := newBaseReport(s, in)
	rep.Status = StatusRolledBack
	rep.Cutover = cutover
	rep.DB.AppliedAt = st.AppliedAt
	rep.DB.RowsByKind = deleted
	rep.DB.ImportedIDs = map[string][]string{}
	rep.Notes = append(rep.Notes,
		"rollback executed in reverse dependency order: file, edge, change, review, note, baseline, requirement, binding, member, team, import_map",
		"upstream core tables, collab.event and audit_event were not modified; imported rows deleted",
	)
	switch {
	case opts.IsolatedDB && opts.VerifiedBackup:
		rep.Notes = append(rep.Notes, "safety assertion: isolated database + verified backup")
	case opts.IsolatedDB:
		rep.Notes = append(rep.Notes, "safety assertion: isolated database")
	default:
		rep.Notes = append(rep.Notes, "safety assertion: verified backup")
	}
	ev, err := appendImportEvent(ctx, tx, s, in, EventTypeRolledBack, rep, now)
	if err != nil {
		return nil, fmt.Errorf("append rollback event: %w", err)
	}
	rep.DB.EventIDs = append(rep.DB.EventIDs, ev.EventID)
	if err := recordImportAudit(ctx, tx, in, EventTypeRolledBack, audit.ResultSuccess, "rolled_back", rep, now); err != nil {
		return nil, fmt.Errorf("record rollback audit: %w", err)
	}
	st.Cutover = cutover
	st.AppliedAt = ""
	st.SampleSHA256 = ""
	st.ManifestSHA256 = ""
	st.LastEventIDs = append(st.LastEventIDs, ev.EventID)
	st.LastAction = StatusRolledBack
	st.Report = rep
	if err := saveState(ctx, tx, in, st, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rollback: %w", err)
	}
	return rep, nil
}

// LoadState exposes the persisted import/cutover state for verification and
// diagnostics. It is read-only.
func (s *Service) LoadState(ctx context.Context, tenantID, source, batch string) (*Report, CutoverReport, error) {
	if s.Pool == nil {
		return nil, CutoverReport{}, errors.New("database pool is required")
	}
	runID := RunID(tenantID, source, batch)
	if _, err := uuid.Parse(runID); err != nil {
		return nil, CutoverReport{}, fmt.Errorf("invalid run id: %w", err)
	}
	st, err := loadState(ctx, s.Pool, tenantID, runID)
	if err != nil {
		return nil, CutoverReport{}, err
	}
	return st.Report, st.Cutover, nil
}
