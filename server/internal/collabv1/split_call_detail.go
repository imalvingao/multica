package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// SplitCallAuditSource reads scheduler layer audit events for a batch. The
// in-batch call detail view uses it to expose rejection, status and discard
// reasons without returning provider content or credentials.
type SplitCallAuditSource interface {
	ListSplitCallAudits(ctx context.Context, tenantID, batchID string) ([]AuditRecord, *Error)
}

// SplitCallEvent is one whitelisted layer audit event shown inside a call
// detail. Only identifiers, status, reason codes, digests, usage and timing
// are exposed; bodies, titles, prompts, templates and credentials are never
// included.
type SplitCallEvent struct {
	Event          string    `json:"event"`
	Result         string    `json:"result"`
	Disposition    string    `json:"disposition,omitempty"`
	ReasonCode     string    `json:"reason_code,omitempty"`
	DiscardReason  string    `json:"discard_reason,omitempty"`
	NextStep       string    `json:"next_step,omitempty"`
	NodeCount      int       `json:"node_count,omitempty"`
	StatusClass    string    `json:"status_class,omitempty"`
	ProviderStatus int       `json:"provider_status,omitempty"`
	DurationMS     int64     `json:"duration_ms,omitempty"`
	InputTokens    int64     `json:"input_tokens,omitempty"`
	OutputTokens   int64     `json:"output_tokens,omitempty"`
	CostMicros     int64     `json:"cost_micros,omitempty"`
	UsageKnown     bool      `json:"usage_known"`
	InputDigest    string    `json:"input_digest,omitempty"`
	ResultDigest   string    `json:"result_digest,omitempty"`
	RetryAfterMS   int64     `json:"retry_after_ms,omitempty"`
	OccurredAt     time.Time `json:"occurred_at"`
}

// SplitCallDetail is the in-batch call detail pointed to by the run link.
type SplitCallDetail struct {
	BatchID         string           `json:"batch_id"`
	Step            string           `json:"step"`
	Attempt         int              `json:"attempt"`
	AttemptID       string           `json:"attempt_id"`
	CallID          string           `json:"call_id,omitempty"`
	Executor        string           `json:"executor"`
	Status          string           `json:"status"`
	ErrorCode       string           `json:"error_code,omitempty"`
	AgentID         string           `json:"agent_id,omitempty"`
	RunID           string           `json:"run_id,omitempty"`
	TaskID          string           `json:"task_id,omitempty"`
	ProfileID       string           `json:"profile_id,omitempty"`
	Model           string           `json:"model,omitempty"`
	TemplateDigest  string           `json:"template_digest,omitempty"`
	PolicyRev       int64            `json:"policy_rev,omitempty"`
	Generation      int64            `json:"generation,omitempty"`
	Deadline        *time.Time       `json:"deadline,omitempty"`
	LastEvent       string           `json:"last_event,omitempty"`
	LastEventAt     *time.Time       `json:"last_event_at,omitempty"`
	Disposition     string           `json:"disposition,omitempty"`
	ReasonCode      string           `json:"reason_code,omitempty"`
	RejectionReason string           `json:"rejection_reason,omitempty"`
	DiscardReason   string           `json:"discard_reason,omitempty"`
	StatusClass     string           `json:"status_class,omitempty"`
	ProviderStatus  int              `json:"provider_status,omitempty"`
	DurationMS      int64            `json:"duration_ms,omitempty"`
	InputTokens     int64            `json:"input_tokens,omitempty"`
	OutputTokens    int64            `json:"output_tokens,omitempty"`
	CostMicros      int64            `json:"cost_micros,omitempty"`
	UsageKnown      bool             `json:"usage_known"`
	InputDigest     string           `json:"input_digest,omitempty"`
	ResultDigest    string           `json:"result_digest,omitempty"`
	NextStep        string           `json:"next_step,omitempty"`
	NodeCount       int              `json:"node_count,omitempty"`
	RetryAfterMS    int64            `json:"retry_after_ms,omitempty"`
	Events          []SplitCallEvent `json:"events"`
}

// SplitCallList is the GET /split/batches/{batchID}/calls response payload.
type SplitCallList struct {
	BatchID string            `json:"batch_id"`
	Calls   []SplitCallDetail `json:"calls"`
}

// ListSplitCallAudits implements SplitCallAuditSource for in-memory tests.
func (s *MemoryAuditSink) ListSplitCallAudits(_ context.Context, tenantID, batchID string) ([]AuditRecord, *Error) {
	if s == nil {
		return []AuditRecord{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditRecord, 0)
	for _, rec := range s.records {
		if rec.TargetType != "split_batch" || rec.TargetID != batchID {
			continue
		}
		if tenantID != "" && rec.TenantID != tenantID {
			continue
		}
		if op, _ := rec.Metadata["operation"].(string); op != "split_layer" {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

// PGSplitCallAuditReader reads split layer audit rows from audit_event.
type PGSplitCallAuditReader struct {
	DB PGExecutor
}

func NewPGSplitCallAuditReader(db PGExecutor) *PGSplitCallAuditReader {
	return &PGSplitCallAuditReader{DB: db}
}

const splitCallAuditSelect = `SELECT occurred_at, tenant_id::text, workspace_id::text, COALESCE(project_id::text, ''),
	category, action, actor_type, COALESCE(actor_id::text, ''), target_type, COALESCE(target_id::text, ''),
	result, COALESCE(reason_code, ''), COALESCE(request_id, ''), COALESCE(ip, ''), metadata
	FROM audit_event
	WHERE tenant_id = $1::uuid AND target_id = $2::uuid AND category = $3 AND target_type = $4
		AND metadata->>'operation' = $5
	ORDER BY occurred_at ASC, id ASC
	LIMIT $6`

// ListSplitCallAudits returns the scheduler layer events for one batch in
// occurrence order. Invalid identifiers return no rows rather than a database
// cast error.
func (r *PGSplitCallAuditReader) ListSplitCallAudits(ctx context.Context, tenantID, batchID string) ([]AuditRecord, *Error) {
	if r == nil || r.DB == nil {
		return []AuditRecord{}, nil
	}
	if !ValidUUID(tenantID) || !ValidUUID(batchID) {
		return []AuditRecord{}, nil
	}
	rows, err := r.DB.Query(ctx, splitCallAuditSelect,
		tenantID, batchID, AuditCategoryCollab, "split_batch", "split_layer", 2000)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]AuditRecord, 0)
	for rows.Next() {
		var rec AuditRecord
		var rawMeta []byte
		if serr := rows.Scan(
			&rec.OccurredAt, &rec.TenantID, &rec.WorkspaceID, &rec.ProjectID,
			&rec.Category, &rec.Action, &rec.ActorType, &rec.ActorID, &rec.TargetType, &rec.TargetID,
			&rec.Result, &rec.ReasonCode, &rec.RequestID, &rec.IP, &rawMeta,
		); serr != nil {
			return nil, ErrInternal()
		}
		if rec.Result == "failure" {
			rec.Result = "failed"
		}
		if len(rawMeta) > 0 {
			if merr := json.Unmarshal(rawMeta, &rec.Metadata); merr != nil {
				rec.Metadata = nil
			}
		}
		out = append(out, rec)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

var (
	_ SplitCallAuditSource = (*MemoryAuditSink)(nil)
	_ SplitCallAuditSource = (*PGSplitCallAuditReader)(nil)
)

// ListBatchCalls returns every attempt of the batch with its call status,
// rejection reason, discard reason and whitelisted audit events.
func (s *SplitService) ListBatchCalls(ctx context.Context, ident Identity, batchID string) (*SplitCallList, *Error) {
	rec, audits, err := s.loadBatchCallSource(ctx, ident, batchID)
	if err != nil {
		return nil, err
	}
	calls := splitBuildCallDetails(rec, audits)
	return &SplitCallList{BatchID: rec.ID, Calls: calls}, nil
}

// GetBatchCall returns one attempt's call detail. callRef matches either the
// external call_id or the attempt_id (which also serves local attempts).
func (s *SplitService) GetBatchCall(ctx context.Context, ident Identity, batchID, callRef string) (*SplitCallDetail, *Error) {
	callRef = strings.TrimSpace(callRef)
	if callRef == "" {
		return nil, ErrNotFound()
	}
	rec, audits, err := s.loadBatchCallSource(ctx, ident, batchID)
	if err != nil {
		return nil, err
	}
	calls := splitBuildCallDetails(rec, audits)
	for i := range calls {
		if calls[i].CallID == callRef || calls[i].AttemptID == callRef {
			detail := calls[i]
			return &detail, nil
		}
	}
	return nil, ErrNotFound()
}

func (s *SplitService) loadBatchCallSource(ctx context.Context, ident Identity, batchID string) (SplitBatchRecord, []AuditRecord, *Error) {
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return SplitBatchRecord{}, nil, err
	}
	if err := s.guard.AuthorizeSourceRead(ctx, ident, &base, rec.Scope); err != nil {
		return SplitBatchRecord{}, nil, err
	}
	source := s.CallAudits
	if source == nil {
		if src, ok := s.Audit.(SplitCallAuditSource); ok {
			source = src
		}
	}
	if source == nil {
		return rec, []AuditRecord{}, nil
	}
	audits, aerr := source.ListSplitCallAudits(ctx, rec.Scope.TenantID, rec.ID)
	if aerr != nil {
		return SplitBatchRecord{}, nil, aerr
	}
	return rec, audits, nil
}

func splitBuildCallDetails(rec SplitBatchRecord, audits []AuditRecord) []SplitCallDetail {
	byAttempt := make(map[string][]AuditRecord, len(rec.Attempts))
	legacy := make(map[string][]AuditRecord)
	for _, audit := range audits {
		if audit.TargetType != "split_batch" || audit.TargetID != rec.ID {
			continue
		}
		if rec.Scope.TenantID != "" && audit.TenantID != "" && audit.TenantID != rec.Scope.TenantID {
			continue
		}
		if audit.Metadata == nil {
			continue
		}
		if op, _ := audit.Metadata["operation"].(string); op != "split_layer" {
			continue
		}
		attemptID := splitCallAuditString(audit.Metadata, "attempt_id")
		if attemptID != "" {
			byAttempt[attemptID] = append(byAttempt[attemptID], audit)
			continue
		}
		key := splitCallAuditString(audit.Metadata, "step") + "#" + itoa(splitCallAuditInt(audit.Metadata, "attempt"))
		legacy[key] = append(legacy[key], audit)
	}
	calls := make([]SplitCallDetail, 0, len(rec.Attempts))
	for _, attempt := range rec.Attempts {
		events := append([]AuditRecord{}, byAttempt[attempt.ID]...)
		if len(events) == 0 {
			key := attempt.Step + "#" + itoa(attempt.Attempt)
			events = append(events, legacy[key]...)
		}
		sort.SliceStable(events, func(i, j int) bool {
			if !events[i].OccurredAt.Equal(events[j].OccurredAt) {
				return events[i].OccurredAt.Before(events[j].OccurredAt)
			}
			return splitCallEventRank(events[i].Action) < splitCallEventRank(events[j].Action)
		})
		calls = append(calls, splitCallDetailFromAttempt(rec.ID, attempt, events))
	}
	return calls
}

func splitCallDetailFromAttempt(batchID string, attempt SplitAttemptRecord, audits []AuditRecord) SplitCallDetail {
	detail := SplitCallDetail{
		BatchID:        batchID,
		Step:           attempt.Step,
		Attempt:        attempt.Attempt,
		AttemptID:      attempt.ID,
		CallID:         attempt.CallID,
		Executor:       splitExecutorOrDefault(attempt.Executor),
		Status:         attempt.Status,
		ErrorCode:      attempt.ErrorCode,
		AgentID:        attempt.AgentID,
		RunID:          attempt.RunID,
		TaskID:         attempt.TaskID,
		ProfileID:      attempt.ProfileID,
		Model:          attempt.Model,
		TemplateDigest: attempt.TemplateDigest,
		PolicyRev:      attempt.PolicyRev,
		Generation:     attempt.Generation,
		Events:         make([]SplitCallEvent, 0, len(audits)),
	}
	if !attempt.Deadline.IsZero() {
		deadline := attempt.Deadline.UTC()
		detail.Deadline = &deadline
	}
	for _, audit := range audits {
		detail.Events = append(detail.Events, splitCallEventFromAudit(audit))
	}
	if len(audits) > 0 {
		last := audits[len(audits)-1]
		at := last.OccurredAt.UTC()
		detail.LastEvent = last.Action
		detail.LastEventAt = &at
		detail.Disposition = splitCallAuditString(last.Metadata, "disposition")
		detail.ReasonCode = splitCallAuditString(last.Metadata, "code")
		if detail.ReasonCode == "" {
			detail.ReasonCode = last.ReasonCode
		}
		detail.NextStep = splitCallAuditString(last.Metadata, "next_step")
		detail.NodeCount = splitCallAuditInt(last.Metadata, "node_count")
		detail.StatusClass = splitCallAuditString(last.Metadata, "status_class")
		detail.ProviderStatus = splitCallAuditInt(last.Metadata, "provider_status")
		detail.DurationMS = splitCallAuditInt64(last.Metadata, "duration_ms")
		detail.InputTokens = splitCallAuditInt64(last.Metadata, "input_tokens")
		detail.OutputTokens = splitCallAuditInt64(last.Metadata, "output_tokens")
		detail.CostMicros = splitCallAuditInt64(last.Metadata, "cost_micros")
		detail.UsageKnown = splitCallAuditBool(last.Metadata, "usage_known")
		detail.InputDigest = splitCallAuditString(last.Metadata, "input_digest")
		detail.ResultDigest = splitCallAuditString(last.Metadata, "result_digest")
		detail.RetryAfterMS = splitCallAuditInt64(last.Metadata, "retry_after_ms")
		switch {
		case strings.HasPrefix(detail.Disposition, "dropped_"):
			detail.DiscardReason = detail.Disposition
			detail.RejectionReason = detail.ReasonCode
		case last.Result == "denied" || last.Result == "failed" || detail.Disposition == SplitLayerDispositionFailed:
			detail.RejectionReason = detail.ReasonCode
		}
	}
	if detail.ReasonCode == "" {
		detail.ReasonCode = attempt.ErrorCode
	}
	if detail.RejectionReason == "" && detail.Status == SplitAttemptStatusFailed {
		detail.RejectionReason = attempt.ErrorCode
	}
	if detail.DiscardReason == "" {
		for i := len(detail.Events) - 1; i >= 0; i-- {
			if detail.Events[i].DiscardReason != "" {
				detail.DiscardReason = detail.Events[i].DiscardReason
				break
			}
		}
	}
	if detail.RejectionReason == "" {
		for i := len(detail.Events) - 1; i >= 0; i-- {
			event := detail.Events[i]
			if event.ReasonCode != "" && (event.Result == "denied" || event.Result == "failed") {
				detail.RejectionReason = event.ReasonCode
				break
			}
		}
	}
	return detail
}

// splitCallEventRank orders lifecycle events written in the same database
// transaction (and therefore sharing occurred_at), keeping dispatch/retry
// before the terminal outcome and a late duplicate drop after it.
func splitCallEventRank(action string) int {
	switch action {
	case SplitAuditLayerDispatched:
		return 10
	case SplitAuditLayerRetried:
		return 20
	case SplitAuditLayerSaved, SplitAuditLayerFailed, SplitAuditLayerTimeout:
		return 30
	case SplitAuditLayerDropped:
		return 40
	default:
		return 25
	}
}

func splitCallEventFromAudit(audit AuditRecord) SplitCallEvent {
	event := SplitCallEvent{
		Event:          audit.Action,
		Result:         audit.Result,
		Disposition:    splitCallAuditString(audit.Metadata, "disposition"),
		ReasonCode:     splitCallAuditString(audit.Metadata, "code"),
		NextStep:       splitCallAuditString(audit.Metadata, "next_step"),
		NodeCount:      splitCallAuditInt(audit.Metadata, "node_count"),
		StatusClass:    splitCallAuditString(audit.Metadata, "status_class"),
		ProviderStatus: splitCallAuditInt(audit.Metadata, "provider_status"),
		DurationMS:     splitCallAuditInt64(audit.Metadata, "duration_ms"),
		InputTokens:    splitCallAuditInt64(audit.Metadata, "input_tokens"),
		OutputTokens:   splitCallAuditInt64(audit.Metadata, "output_tokens"),
		CostMicros:     splitCallAuditInt64(audit.Metadata, "cost_micros"),
		UsageKnown:     splitCallAuditBool(audit.Metadata, "usage_known"),
		InputDigest:    splitCallAuditString(audit.Metadata, "input_digest"),
		ResultDigest:   splitCallAuditString(audit.Metadata, "result_digest"),
		RetryAfterMS:   splitCallAuditInt64(audit.Metadata, "retry_after_ms"),
		OccurredAt:     audit.OccurredAt.UTC(),
	}
	if event.ReasonCode == "" {
		event.ReasonCode = audit.ReasonCode
	}
	if strings.HasPrefix(event.Disposition, "dropped_") {
		event.DiscardReason = event.Disposition
	}
	return event
}

func splitCallAuditString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	if v, ok := meta[key].(string); ok {
		return v
	}
	return ""
}

func splitCallAuditInt(meta map[string]any, key string) int {
	return int(splitCallAuditInt64(meta, key))
}

func splitCallAuditInt64(meta map[string]any, key string) int64 {
	if meta == nil {
		return 0
	}
	switch v := meta[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
	}
	return 0
}

func splitCallAuditBool(meta map[string]any, key string) bool {
	if meta == nil {
		return false
	}
	v, _ := meta[key].(bool)
	return v
}

func (s *SplitService) handleListBatchCalls(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodGet, APIPrefix+"/split/batches/{batchID}/calls"))
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	resp, err := s.ListBatchCalls(r.Context(), id, batchID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, resp, nil)
}

func (s *SplitService) handleGetBatchCall(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodGet, APIPrefix+"/split/batches/{batchID}/calls/{callID}"))
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	callID := strings.TrimSpace(chi.URLParam(r, "callID"))
	resp, err := s.GetBatchCall(r.Context(), id, batchID, callID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, resp, nil)
}
