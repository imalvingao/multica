package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// GetTemplatePolicy returns the latest split policy for a template, or the
// documented default configuration at rev 1 when the template has none yet.
func (s *SplitService) GetTemplatePolicy(ctx context.Context, ident Identity, templateID string, requested Scope) (*SplitPolicy, *Error) {
	if s == nil || s.Templates == nil || s.Policies == nil {
		return nil, ErrInternal()
	}
	tpl, err := s.loadTemplateForPolicy(ctx, ident, templateID, requested, PermTemplateRead)
	if err != nil {
		return nil, err
	}
	rev, cfg, perr := s.Policies.LatestPolicy(ctx, tpl.Scope.TenantID, tpl.ID)
	if perr != nil {
		return nil, perr
	}
	if rev < 1 {
		rev = SplitDefaultPolicyRev
	}
	return &SplitPolicy{Rev: rev, Config: splitResolvePolicy(cfg)}, nil
}

// PutTemplatePolicy validates and saves the next policy revision for a
// template. Publishing validates source coverage, custom slug coverage and the
// target enum; enabling (or changing mappings while enabled) triggers a full
// recompute of the template's two-hop projections.
func (s *SplitService) PutTemplatePolicy(ctx context.Context, ident Identity, templateID string, expectedRev int64, cfg SplitPolicyConfig, requested Scope) (*SplitPolicy, *Error) {
	if s == nil || s.Templates == nil || s.Policies == nil {
		return nil, ErrInternal()
	}
	tpl, err := s.loadTemplateForPolicy(ctx, ident, templateID, requested, PermTemplateUpdate)
	if err != nil {
		return nil, err
	}
	writer, ok := s.Policies.(SplitPolicyStore)
	if !ok {
		return nil, ErrInternal()
	}
	cfg = splitResolvePolicy(cfg)
	if verr := validateSplitPolicyConfigForTemplate(cfg, &tpl); verr != nil {
		s.auditPolicy(ctx, ident, tpl, "split.policy.rejected", map[string]any{"reason": verr.Code})
		return nil, verr
	}
	now := splitNow(s.Now)
	saved, serr := writer.SavePolicy(ctx, tpl.Scope, tpl.ID, expectedRev, cfg, ident.ActorID(), now)
	if serr != nil {
		s.auditPolicy(ctx, ident, tpl, "split.policy.rejected", map[string]any{"reason": serr.Code})
		return nil, serr
	}
	s.auditPolicy(ctx, ident, tpl, "split.policy.updated", map[string]any{"rev": saved.Rev, "enabled": cfg.Enabled})
	if cfg.Enabled && s.StateSync != nil {
		if rerr := s.StateSync.RecomputeTemplate(ctx, tpl.Scope.TenantID, tpl.ID, ident.ActorID(), now); rerr != nil {
			return nil, rerr
		}
	}
	return &saved, nil
}

func (s *SplitService) loadTemplateForPolicy(ctx context.Context, ident Identity, templateID string, requested Scope, perm Permission) (TemplateRecord, *Error) {
	templateID = strings.TrimSpace(templateID)
	if !ValidUUID(templateID) {
		return TemplateRecord{}, ErrInvalidField("template_id", "template_id must be a UUID")
	}
	tpl, err := s.Templates.GetByID(ctx, templateID)
	if err != nil {
		return TemplateRecord{}, err
	}
	scope := requested
	if scope.Kind == "" && scope.TenantID == "" && scope.WorkspaceID == "" && scope.ProjectID == "" {
		scope = tpl.Scope
	}
	meta := &ResourceMeta{ID: tpl.ID, Kind: "template", Subtype: "template", Scope: tpl.Scope, State: tpl.State, Rev: tpl.Rev}
	if s.authz != nil {
		if _, aerr := s.authz.AuthorizeObject(ctx, ident, perm, scope, meta); aerr != nil {
			return TemplateRecord{}, aerr
		}
	}
	return tpl, nil
}

func (s *SplitService) auditPolicy(ctx context.Context, ident Identity, tpl TemplateRecord, action string, extras map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	metadata := map[string]any{
		"template_id": tpl.ID,
		"scope_kind":  string(tpl.Scope.Kind),
	}
	for k, v := range extras {
		metadata[k] = v
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  splitNow(s.Now),
		TenantID:    tpl.Scope.TenantID,
		WorkspaceID: tpl.Scope.WorkspaceID,
		ProjectID:   tpl.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     ident.ActorID(),
		TargetType:  "template",
		TargetID:    tpl.ID,
		Result:      "success",
		Metadata:    metadata,
	})
}

func (s *SplitService) handleGetSplitPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	templateID := strings.TrimSpace(chi.URLParam(r, "templateID"))
	r = r.WithContext(withRoute(r.Context(), http.MethodGet, APIPrefix+"/templates/{templateID}/split-policy"))
	requested, ok := splitPolicyRequestedScope(w, r)
	if !ok {
		return
	}
	policy, err := s.GetTemplatePolicy(r.Context(), id, templateID, requested)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, policy, nil)
}

func (s *SplitService) handlePutSplitPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	templateID := strings.TrimSpace(chi.URLParam(r, "templateID"))
	r = r.WithContext(withRoute(r.Context(), http.MethodPut, APIPrefix+"/templates/{templateID}/split-policy"))
	expectedRev, err := ParseIfMatch(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	raw, rerr := readSplitRawBody(r)
	if rerr != nil {
		WriteError(w, r, rerr)
		return
	}
	var cfg SplitPolicyConfig
	trimmed := bytes.TrimSpace(raw)
	var envelope struct {
		Config *SplitPolicyConfig `json:"config"`
	}
	if jerr := json.Unmarshal(trimmed, &envelope); jerr == nil && envelope.Config != nil {
		cfg = *envelope.Config
	} else if derr := DecodeStrict(trimmed, &cfg); derr != nil {
		WriteError(w, r, derr)
		return
	}
	requested, ok := splitPolicyRequestedScope(w, r)
	if !ok {
		return
	}
	policy, perr := s.PutTemplatePolicy(r.Context(), id, templateID, expectedRev, cfg, requested)
	if perr != nil {
		WriteError(w, r, perr)
		return
	}
	WriteData(w, r, http.StatusOK, policy, nil)
}

func splitPolicyRequestedScope(w http.ResponseWriter, r *http.Request) (Scope, bool) {
	q := r.URL.Query()
	if q.Get("scope_kind") != "" || q.Get("tenant_id") != "" || q.Get("workspace_id") != "" || q.Get("project_id") != "" {
		requested, ok := queryRequestedScope(r)
		if !ok {
			WriteError(w, r, ErrInvalidField("scope", "requested scope is invalid"))
			return Scope{}, false
		}
		return requested, true
	}
	return Scope{}, true
}

func readSplitRawBody(r *http.Request) ([]byte, *Error) {
	if r == nil || r.Body == nil {
		return nil, ErrInvalidField("", "request body is required")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, ErrInvalidField("", "request body could not be read")
	}
	if len(data) > MaxBodyBytes {
		return nil, ErrInvalidField("", "request body too large")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, ErrInvalidField("", "request body is required")
	}
	return data, nil
}

var _ = context.Background
var _ = time.Now
