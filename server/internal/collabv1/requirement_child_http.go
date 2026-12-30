package collabv1

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
)

// ---- note routes ----

type noteCreateRequest struct {
	Kind     string   `json:"kind,omitempty"`
	Body     string   `json:"body"`
	FileRef  *string  `json:"file_ref,omitempty"`
	FileRefs []string `json:"file_refs,omitempty"`
}

type notePatchRequest struct {
	Body     *string   `json:"body,omitempty"`
	FileRef  *string   `json:"file_ref,omitempty"`
	FileRefs *[]string `json:"file_refs,omitempty"`
}

func noteResourceMeta(rec NoteRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "note",
		Subtype: "note",
		Scope:   rec.Scope,
		Rev:     rec.Rev,
	}
}

func noteLoader(store NoteStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return noteResourceMeta(rec), nil
	}
}

func reviewResourceMeta(rec ReviewRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "review",
		Subtype: "review",
		Scope:   rec.Scope,
		Rev:     rec.Rev,
	}
}

func reviewLoader(store ReviewStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return reviewResourceMeta(rec), nil
	}
}

func attachmentResourceMeta(rec AttachmentRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "attachment",
		Subtype: "attachment",
		Scope:   rec.Scope,
		Rev:     rec.Rev,
	}
}

func attachmentLoader(store AttachmentStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetMeta(ctx, id)
		if err != nil {
			return nil, err
		}
		return attachmentResourceMeta(rec), nil
	}
}

func (s *RequirementService) auditChild(ctx context.Context, r *http.Request, ident Identity, action, targetType string, scope Scope, targetID string, metadata map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     ident.ActorID(),
		TargetType:  targetType,
		TargetID:    targetID,
		Result:      "success",
		RequestID:   TraceID(r),
		Metadata:    metadata,
	})
}

// canOnScope reports whether the caller has perm on scope, including the
// human-only restriction. It also requires requirement.read on the scope.
func (s *RequirementService) canOnScope(ctx context.Context, ident Identity, scope Scope, perm Permission) bool {
	if s == nil || s.authz == nil {
		return false
	}
	a := s.authz
	if !a.tenantModeEnabled() || ident.PlatformAdmin {
		return false
	}
	if scope.TenantID == "" || scope.Validate() != nil {
		return false
	}
	if ident.TenantID != "" && scope.TenantID != ident.TenantID {
		return false
	}
	access, err := a.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return false
	}
	if err := a.checkAccess(ident, scope, access, true); err != nil {
		return false
	}
	readable, allowErr := a.allowed(ctx, ident, access, scope, PermRequirementRead)
	if allowErr != nil || !readable {
		return false
	}
	spec, ok := LookupPermission(perm)
	if !ok || (spec.HumanOnly && !ident.IsHuman()) {
		return false
	}
	allowed, allowErr := a.allowed(ctx, ident, access, scope, perm)
	return allowErr == nil && allowed
}

func (s *RequirementService) authorizeRequirementRead(ctx context.Context, ident Identity, rec RequirementRecord) *Error {
	if s == nil || s.authz == nil {
		return nil
	}
	_, err := s.authz.AuthorizeObject(ctx, ident, PermRequirementRead, rec.Scope, requirementResourceMeta(rec))
	return err
}

func (s *RequirementService) noteAllowedActions(ctx context.Context, ident Identity, rec NoteRecord) []string {
	actions := []string{}
	if rec.Archived() || rec.Kind == NoteKindTransition {
		return actions
	}
	if s.canOnScope(ctx, ident, rec.Scope, PermNoteUpdate) {
		actions = append(actions, "update")
	}
	if s.canOnScope(ctx, ident, rec.Scope, PermNoteArchive) {
		actions = append(actions, "archive")
	}
	return actions
}

func (s *RequirementService) attachmentAllowedActions(ctx context.Context, ident Identity, rec AttachmentRecord) []string {
	actions := []string{}
	if s.canOnScope(ctx, ident, rec.Scope, PermAttachmentRead) {
		actions = append(actions, "download")
	}
	return actions
}

func (s *RequirementService) registerNoteRoutes(rt *Router, reqLoader ResourceLoader) {
	rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}/notes", reqLoader, nil, s.handleListNotes)
	rt.RegisterEndpoint(http.MethodPost, "/requirements/{id}/notes", reqLoader, func() any { return &noteCreateRequest{} }, s.handleCreateNote)
	nLoader := noteLoader(s.Notes)
	rt.RegisterEndpoint(http.MethodGet, "/notes/{id}", nLoader, nil, s.handleGetNote)
	rt.RegisterEndpoint(http.MethodPatch, "/notes/{id}", nLoader, nil, s.handlePatchNote)
	rt.RegisterEndpoint(http.MethodDelete, "/notes/{id}", nLoader, nil, s.handleArchiveNote)
}

func validateNoteKind(kind string) (string, *Error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return NoteKindComment, nil
	}
	switch kind {
	case NoteKindComment, NoteKindClarification:
		return kind, nil
	case NoteKindTransition:
		return "", ErrInvalidField("kind", "kind must be comment or clarification")
	default:
		return "", ErrInvalidField("kind", "kind must be comment or clarification")
	}
}

func validateNoteBody(raw string) (string, *Error) {
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", ErrInvalidField("body", "body is required")
	}
	if len(body) > maxNoteBodyBytes {
		return "", ErrInvalidField("body", "body must be at most 40000 characters")
	}
	return body, nil
}

func (s *RequirementService) validateNoteFileRefs(ctx context.Context, req RequirementRecord, refs []string) ([]string, *Error) {
	out := make([]string, 0, len(refs))
	for _, raw := range refs {
		ref := strings.TrimSpace(raw)
		if !ValidUUID(ref) || strings.ToLower(ref) != ref {
			return nil, ErrInvalidField("file_refs", "file reference must be a canonical UUID")
		}
		out = append(out, ref)
	}
	out = dedupeStrings(out)
	for _, ref := range out {
		att, err := s.Attachments.GetMeta(ctx, ref)
		if err != nil || att.Scope.TenantID != req.Scope.TenantID || att.RequirementID != req.ID {
			return nil, ErrInvalidField("file_refs", "referenced attachment does not belong to this requirement")
		}
	}
	return out, nil
}

func (s *RequirementService) handleCreateNote(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var body noteCreateRequest
	if err := DecodeBody(r, &body); err != nil {
		WriteError(w, r, err)
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if reqRec.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	kind, kerr := validateNoteKind(body.Kind)
	if kerr != nil {
		WriteError(w, r, kerr)
		return
	}
	text, berr := validateNoteBody(body.Body)
	if berr != nil {
		WriteError(w, r, berr)
		return
	}
	refs := append([]string{}, body.FileRefs...)
	if body.FileRef != nil {
		refs = append(refs, *body.FileRef)
	}
	validRefs, rerr := s.validateNoteFileRefs(r.Context(), reqRec, refs)
	if rerr != nil {
		WriteError(w, r, rerr)
		return
	}
	note, err := s.Notes.Create(r.Context(), NoteRecord{
		Scope:         reqRec.Scope,
		RequirementID: reqRec.ID,
		Kind:          kind,
		Body:          text,
		FileRefs:      validRefs,
	}, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditChild(r.Context(), r, ident, "note.create", "note", note.Scope, note.ID, map[string]any{
		"requirement_id": note.RequirementID,
		"kind":           note.Kind,
		"rev":            note.Rev,
		"file_ref_count": len(note.FileRefs),
	})
	WriteData(w, r, http.StatusCreated, note.View(), s.noteAllowedActions(r.Context(), ident, note))
}

func (s *RequirementService) handleListNotes(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	records, err := s.Notes.ListByRequirement(r.Context(), scope.TenantID, reqRec.ID, false)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type item struct {
		key  string
		view NoteView
	}
	all := make([]item, 0, len(records))
	for _, rec := range records {
		all = append(all, item{key: rec.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: rec.View()})
	}
	start := 0
	for start < len(all) {
		if page.AfterKey == "" {
			break
		}
		it := all[start]
		if it.key > page.AfterKey || (it.key == page.AfterKey && it.view.ID > page.AfterID) {
			break
		}
		start++
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(all) {
		nextCursor = EncodeCursor(r, all[end-1].key, all[end-1].view.ID)
	} else {
		end = len(all)
	}
	views := make([]NoteView, 0, end-start)
	for _, it := range all[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

func (s *RequirementService) loadNoteWithRequirement(ctx context.Context, ident Identity, noteID string) (NoteRecord, RequirementRecord, *Error) {
	note, err := s.Notes.GetByID(ctx, noteID)
	if err != nil {
		return NoteRecord{}, RequirementRecord{}, err
	}
	reqRec, err := s.Requirements.GetByID(ctx, note.RequirementID)
	if err != nil {
		return NoteRecord{}, RequirementRecord{}, err
	}
	if authErr := s.authorizeRequirementRead(ctx, ident, reqRec); authErr != nil {
		return NoteRecord{}, RequirementRecord{}, authErr
	}
	return note, reqRec, nil
}

func (s *RequirementService) handleGetNote(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	note, reqRec, err := s.loadNoteWithRequirement(r.Context(), ident, meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	actions := s.noteAllowedActions(r.Context(), ident, note)
	if reqRec.Archived() {
		actions = []string{}
	}
	WriteData(w, r, http.StatusOK, note.View(), actions)
}

func (s *RequirementService) handlePatchNote(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var body notePatchRequest
	if err := DecodeBody(r, &body); err != nil {
		WriteError(w, r, err)
		return
	}
	if body.Body == nil && body.FileRef == nil && body.FileRefs == nil {
		WriteError(w, r, ErrInvalidField("", "at least one of body, file_ref or file_refs must be provided"))
		return
	}
	if body.FileRef != nil && body.FileRefs != nil {
		WriteError(w, r, ErrInvalidField("file_refs", "file_ref and file_refs cannot be combined"))
		return
	}
	note, reqRec, err := s.loadNoteWithRequirement(r.Context(), ident, meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if note.Archived() {
		WriteError(w, r, ErrInvalidEdge("note is archived and cannot be modified"))
		return
	}
	if note.Kind == NoteKindTransition {
		WriteError(w, r, ErrInvalidEdge("transition note is immutable and cannot be modified"))
		return
	}
	if reqRec.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	newBody := note.Body
	if body.Body != nil {
		text, berr := validateNoteBody(*body.Body)
		if berr != nil {
			WriteError(w, r, berr)
			return
		}
		newBody = text
	}
	newRefs := note.FileRefs
	if body.FileRefs != nil {
		refs, rerr := s.validateNoteFileRefs(r.Context(), reqRec, *body.FileRefs)
		if rerr != nil {
			WriteError(w, r, rerr)
			return
		}
		newRefs = refs
	} else if body.FileRef != nil {
		refs, rerr := s.validateNoteFileRefs(r.Context(), reqRec, []string{*body.FileRef})
		if rerr != nil {
			WriteError(w, r, rerr)
			return
		}
		newRefs = refs
	}
	updated, err := s.Notes.Update(r.Context(), scope.TenantID, note.ID, meta.Rev, newBody, newRefs, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditChild(r.Context(), r, ident, "note.update", "note", updated.Scope, updated.ID, map[string]any{
		"requirement_id": updated.RequirementID,
		"kind":           updated.Kind,
		"rev":            updated.Rev,
		"file_ref_count": len(updated.FileRefs),
	})
	WriteData(w, r, http.StatusOK, updated.View(), s.noteAllowedActions(r.Context(), ident, updated))
}

func (s *RequirementService) handleArchiveNote(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	note, reqRec, err := s.loadNoteWithRequirement(r.Context(), ident, meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if note.Archived() {
		WriteError(w, r, ErrInvalidEdge("note is already archived"))
		return
	}
	if note.Kind == NoteKindTransition {
		WriteError(w, r, ErrInvalidEdge("transition note is immutable and cannot be modified"))
		return
	}
	if reqRec.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	archived, err := s.Notes.Archive(r.Context(), scope.TenantID, note.ID, meta.Rev, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditChild(r.Context(), r, ident, "note.archive", "note", archived.Scope, archived.ID, map[string]any{
		"requirement_id": archived.RequirementID,
		"kind":           archived.Kind,
		"rev":            archived.Rev,
	})
	WriteData(w, r, http.StatusOK, archived.View(), s.noteAllowedActions(r.Context(), ident, archived))
}

// ---- review routes ----

type reviewCreateRequest struct {
	Result  string `json:"result"`
	Opinion string `json:"opinion"`
}

func (s *RequirementService) registerReviewRoutes(rt *Router, reqLoader ResourceLoader) {
	rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}/reviews", reqLoader, nil, s.handleListReviews)
	rt.RegisterEndpoint(http.MethodPost, "/requirements/{id}/reviews", reqLoader, func() any { return &reviewCreateRequest{} }, s.handleCreateReview)
	rLoader := reviewLoader(s.Reviews)
	rt.RegisterEndpoint(http.MethodGet, "/reviews/{id}", rLoader, nil, s.handleGetReview)
}

func validateReviewRequest(result, opinion string) (string, string, *Error) {
	result = strings.TrimSpace(result)
	switch result {
	case ReviewResultPassed, ReviewResultReturned, ReviewResultRejected:
	default:
		return "", "", ErrInvalidField("result", "result must be passed, returned or rejected")
	}
	opinion = strings.TrimSpace(opinion)
	if opinion == "" {
		return "", "", ErrInvalidField("opinion", "opinion is required")
	}
	if len(opinion) > maxReviewOpinionBytes {
		return "", "", ErrInvalidField("opinion", "opinion must be at most 4000 characters")
	}
	return result, opinion, nil
}

func (s *RequirementService) handleCreateReview(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var body reviewCreateRequest
	if err := DecodeBody(r, &body); err != nil {
		WriteError(w, r, err)
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if reqRec.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	result, opinion, verr := validateReviewRequest(body.Result, body.Opinion)
	if verr != nil {
		WriteError(w, r, verr)
		return
	}
	reviewerType := "user"
	if ident.IsAgent() {
		reviewerType = "agent"
	}
	review, err := s.Reviews.Create(r.Context(), ReviewRecord{
		Scope:         reqRec.Scope,
		RequirementID: reqRec.ID,
		Result:        result,
		Opinion:       opinion,
		ReviewerID:    ident.ActorID(),
		ReviewerType:  reviewerType,
	}, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditChild(r.Context(), r, ident, "review.create", "review", review.Scope, review.ID, map[string]any{
		"requirement_id": review.RequirementID,
		"result":         review.Result,
		"reviewer_type":  review.ReviewerType,
		"rev":            review.Rev,
	})
	WriteData(w, r, http.StatusCreated, review.View(), []string{})
}

func (s *RequirementService) handleListReviews(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	records, err := s.Reviews.ListByRequirement(r.Context(), scope.TenantID, reqRec.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type item struct {
		key  string
		view ReviewView
	}
	all := make([]item, 0, len(records))
	for _, rec := range records {
		all = append(all, item{key: rec.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: rec.View()})
	}
	start := 0
	for start < len(all) {
		if page.AfterKey == "" {
			break
		}
		it := all[start]
		if it.key > page.AfterKey || (it.key == page.AfterKey && it.view.ID > page.AfterID) {
			break
		}
		start++
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(all) {
		nextCursor = EncodeCursor(r, all[end-1].key, all[end-1].view.ID)
	} else {
		end = len(all)
	}
	views := make([]ReviewView, 0, end-start)
	for _, it := range all[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

func (s *RequirementService) handleGetReview(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	review, err := s.Reviews.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), review.RequirementID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	WriteData(w, r, http.StatusOK, review.View(), []string{})
}

// ---- attachment routes ----

// attachmentUploadRequest carries the scope of a multipart attachment upload so
// the guard can authorize the request before the handler parses the file.
type attachmentUploadRequest struct {
	Scope *Scope `json:"scope"`
	// RawBody is only populated by the multipart parser in the guard.
	RawBody []byte `json:"-"`
}

func (r *attachmentUploadRequest) RequestScope() *Scope { return r.Scope }

func isMultipartAttachmentRequest(method, path, contentType string) bool {
	if method != http.MethodPost || path != "/attachments" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.EqualFold(mediaType, "multipart/form-data")
}

// parseAttachmentUploadScope reads the scope fields from a multipart upload
// request body without consuming the raw body, so the guard can authorize the
// upload before the handler reads the file.
func parseAttachmentUploadScope(rawBody []byte, contentType string, r *http.Request, id Identity) (*attachmentUploadRequest, *Error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") || params["boundary"] == "" {
		return nil, ErrInvalidField("scope", "multipart upload requires a multipart/form-data boundary")
	}
	reader := multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])
	fields := map[string]string{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, ErrInvalidField("scope", "malformed multipart body")
		}
		name := part.FormName()
		if name == "file" || part.FileName() != "" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		switch name {
		case "scope_kind", "tenant_id", "workspace_id", "project_id":
			data, readErr := io.ReadAll(io.LimitReader(part, 4096))
			if readErr != nil || len(data) >= 4096 {
				_ = part.Close()
				return nil, ErrInvalidField(name, "form field is too large")
			}
			fields[name] = strings.TrimSpace(string(data))
		}
		_, _ = io.Copy(io.Discard, part)
		_ = part.Close()
	}
	kind := ScopeKind(fields["scope_kind"])
	if kind == "" {
		kind = ScopeKindTenant
	}
	tenant := fields["tenant_id"]
	if tenant == "" {
		tenant = strings.TrimSpace(r.Header.Get(HeaderTenantID))
	}
	if tenant == "" {
		tenant = id.TenantID
	}
	scope := Scope{
		Kind:        kind,
		TenantID:    tenant,
		WorkspaceID: fields["workspace_id"],
		ProjectID:   fields["project_id"],
	}
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	return &attachmentUploadRequest{Scope: &scope, RawBody: rawBody}, nil
}

func (s *RequirementService) registerAttachmentRoutes(rt *Router, reqLoader ResourceLoader) {
	rt.RegisterEndpoint(http.MethodGet, "/attachments", nil, nil, s.handleListAttachments)
	rt.RegisterEndpoint(http.MethodPost, "/attachments", nil, func() any { return &attachmentUploadRequest{} }, s.handleUploadAttachment)
	aLoader := attachmentLoader(s.Attachments)
	rt.RegisterEndpoint(http.MethodGet, "/attachments/{id}", aLoader, nil, s.handleGetAttachment)
	rt.RegisterEndpoint(http.MethodGet, "/attachments/{id}/download", aLoader, nil, s.handleDownloadAttachment)
}

func normalizeMediaType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if mediaType, _, err := mime.ParseMediaType(raw); err == nil {
		return strings.ToLower(strings.TrimSpace(mediaType))
	}
	if i := strings.Index(raw, ";"); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	return strings.ToLower(raw)
}

func looksLikeSVG(content []byte) bool {
	head := content
	if len(head) > 4096 {
		head = head[:4096]
	}
	lower := strings.ToLower(string(head))
	lower = strings.TrimPrefix(lower, "\ufeff")
	trimmed := strings.TrimSpace(lower)
	trimmed = strings.TrimPrefix(trimmed, "<?xml")
	trimmed = strings.TrimSpace(trimmed)
	if strings.HasPrefix(trimmed, "<svg") || strings.Contains(trimmed, "<!doctype svg") {
		return true
	}
	if strings.Contains(trimmed, "<svg") {
		return true
	}
	return false
}

func isWebP(content []byte) bool {
	return len(content) >= 12 && string(content[0:4]) == "RIFF" && string(content[8:12]) == "WEBP"
}

// verifyAttachmentContent rejects SVG uploads and verifies that the declared
// content type matches the sniffed content type.
func verifyAttachmentContent(filename, declaredRaw string, content []byte) (string, *Error) {
	lowerName := strings.ToLower(filename)
	if strings.HasSuffix(lowerName, ".svg") || strings.HasSuffix(lowerName, ".svgz") {
		return "", ErrInvalidField("file", "SVG files are not allowed")
	}
	if looksLikeSVG(content) {
		return "", ErrInvalidField("file", "SVG content is not allowed")
	}
	declared := normalizeMediaType(declaredRaw)
	if strings.Contains(declared, "svg") {
		return "", ErrInvalidField("file", "SVG content is not allowed")
	}
	detected := normalizeMediaType(http.DetectContentType(content))
	if declared == "" {
		declared = detected
	}
	if declared == "" {
		declared = "application/octet-stream"
	}
	if len(declared) > 200 {
		return "", ErrInvalidField("file", "content type is too long")
	}
	switch {
	case strings.HasPrefix(declared, "image/"):
		if declared == "image/webp" && isWebP(content) {
			return declared, nil
		}
		if detected != declared {
			return "", ErrInvalidField("file", "file content does not match the declared content type")
		}
	case declared == "application/pdf":
		if detected != "application/pdf" {
			return "", ErrInvalidField("file", "file content does not match the declared content type")
		}
	case declared == "application/json" || strings.HasSuffix(declared, "+json"):
		if !json.Valid(content) {
			return "", ErrInvalidField("file", "file content is not valid JSON")
		}
	case strings.HasPrefix(declared, "text/"):
		if !(strings.HasPrefix(detected, "text/") || detected == "application/json") {
			return "", ErrInvalidField("file", "file content does not match the declared content type")
		}
	case declared == "application/octet-stream":
		// Explicit generic binary uploads are accepted; SVG is rejected above.
	default:
		if strings.HasPrefix(detected, "image/") || detected == "application/pdf" || detected == "text/html" {
			return "", ErrInvalidField("file", "file content does not match the declared content type")
		}
	}
	return declared, nil
}

func cleanAttachmentFilename(raw string) (string, *Error) {
	name := strings.ReplaceAll(raw, "\\", "/")
	name = filepath.Base(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" || strings.ContainsRune(name, '\x00') {
		return "", ErrInvalidField("file", "filename is required")
	}
	if len(name) > 255 {
		return "", ErrInvalidField("file", "filename must be at most 255 characters")
	}
	return name, nil
}

func (s *RequirementService) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	rawBody, ok := bodyFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInvalidField("file", "request body is required"))
		return
	}
	contentType := r.Header.Get("Content-Type")
	mediaType, params, mediaErr := mime.ParseMediaType(contentType)
	if mediaErr != nil || !strings.EqualFold(mediaType, "multipart/form-data") || params["boundary"] == "" {
		WriteError(w, r, ErrInvalidField("file", "attachment upload must use multipart/form-data"))
		return
	}
	reader := multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])
	fields := map[string]string{}
	seenFields := map[string]bool{}
	var fileContent []byte
	var fileFilename, fileDeclaredType string
	fileSeen := false
	for {
		part, perr := reader.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			WriteError(w, r, ErrInvalidField("file", "malformed multipart body"))
			return
		}
		name := part.FormName()
		if name == "file" {
			if fileSeen {
				_ = part.Close()
				WriteError(w, r, ErrInvalidField("file", "exactly one file part is required"))
				return
			}
			fileSeen = true
			data, readErr := io.ReadAll(io.LimitReader(part, MaxAttachmentBytes+1))
			_ = part.Close()
			if readErr != nil {
				WriteError(w, r, ErrInvalidField("file", "file could not be read"))
				return
			}
			if len(data) > MaxAttachmentBytes {
				WriteError(w, r, ErrInvalidField("file", "file must be at most 50 MB"))
				return
			}
			if len(data) == 0 {
				WriteError(w, r, ErrInvalidField("file", "file must not be empty"))
				return
			}
			fileContent = data
			fileFilename = part.FileName()
			fileDeclaredType = part.Header.Get("Content-Type")
			continue
		}
		switch name {
		case "scope_kind", "tenant_id", "workspace_id", "project_id", "requirement_id", "note_id":
		default:
			_ = part.Close()
			if name == "" {
				WriteError(w, r, ErrInvalidField("", "unknown multipart field"))
			} else {
				WriteError(w, r, ErrInvalidField(name, "unknown multipart field"))
			}
			return
		}
		if seenFields[name] {
			_ = part.Close()
			WriteError(w, r, ErrInvalidField(name, "duplicate multipart field"))
			return
		}
		seenFields[name] = true
		data, readErr := io.ReadAll(io.LimitReader(part, 4096))
		_ = part.Close()
		if readErr != nil || len(data) >= 4096 {
			WriteError(w, r, ErrInvalidField(name, "form field is too large"))
			return
		}
		fields[name] = strings.TrimSpace(string(data))
	}
	if !fileSeen {
		WriteError(w, r, ErrInvalidField("file", "file is required"))
		return
	}
	reqID := fields["requirement_id"]
	if !ValidUUID(reqID) || strings.ToLower(reqID) != reqID {
		WriteError(w, r, ErrInvalidField("requirement_id", "requirement_id must be a canonical UUID"))
		return
	}
	noteID := fields["note_id"]
	if noteID != "" && (!ValidUUID(noteID) || strings.ToLower(noteID) != noteID) {
		WriteError(w, r, ErrInvalidField("note_id", "note_id must be a canonical UUID"))
		return
	}
	reqRec, err := s.Requirements.GetByID(r.Context(), reqID)
	if err != nil {
		if err.Code != CodeInternal {
			auditAssociationDenied(r.Context(), s.authz, s.Audit, ident, PermAttachmentCreate, scope, Scope{}, &ResourceMeta{Kind: "attachment", Subtype: "attachment", Scope: scope}, err, map[string]any{"relation": "requirement"})
		}
		WriteError(w, r, err)
		return
	}
	if assocErr := ValidateAssociationScopes(scope, reqRec.Scope); assocErr != nil {
		auditAssociationDenied(r.Context(), s.authz, s.Audit, ident, PermAttachmentCreate, scope, reqRec.Scope, &ResourceMeta{Kind: "attachment", Subtype: "attachment", Scope: scope}, assocErr, map[string]any{"relation": "requirement"})
		WriteError(w, r, assocErr)
		return
	}
	if reqRec.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if authErr := s.authorizeRequirementRead(r.Context(), ident, reqRec); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	if noteID != "" {
		note, noteErr := s.Notes.GetByID(r.Context(), noteID)
		if noteErr != nil || note.RequirementID != reqRec.ID || note.Scope.TenantID != reqRec.Scope.TenantID {
			WriteError(w, r, ErrInvalidField("note_id", "note does not belong to this requirement"))
			return
		}
		if note.Archived() {
			WriteError(w, r, ErrInvalidEdge("note is archived and cannot receive attachments"))
			return
		}
	}
	filename, ferr := cleanAttachmentFilename(fileFilename)
	if ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	storedType, verr := verifyAttachmentContent(filename, fileDeclaredType, fileContent)
	if verr != nil {
		WriteError(w, r, verr)
		return
	}
	digest := sha256.Sum256(fileContent)
	shaHex := hex.EncodeToString(digest[:])
	created, err := s.Attachments.Create(r.Context(), AttachmentRecord{
		Scope:         reqRec.Scope,
		RequirementID: reqRec.ID,
		NoteID:        noteID,
		Filename:      filename,
		ContentType:   storedType,
		SizeBytes:     int64(len(fileContent)),
		SHA256:        shaHex,
		Content:       fileContent,
	}, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	meta := map[string]any{
		"requirement_id": created.RequirementID,
		"size_bytes":     created.SizeBytes,
		"content_type":   created.ContentType,
		"sha256":         created.SHA256,
		"rev":            created.Rev,
	}
	if created.NoteID != "" {
		meta["note_id"] = created.NoteID
	}
	s.auditChild(r.Context(), r, ident, "attachment.create", "attachment", created.Scope, created.ID, meta)
	WriteData(w, r, http.StatusCreated, created.View(), s.attachmentAllowedActions(r.Context(), ident, created))
}

func (s *RequirementService) authorizeAttachmentRead(ctx context.Context, ident Identity, att AttachmentRecord) (RequirementRecord, *Error) {
	reqRec, err := s.Requirements.GetByID(ctx, att.RequirementID)
	if err != nil {
		return RequirementRecord{}, err
	}
	if s.authz != nil {
		if _, authErr := s.authz.AuthorizeObject(ctx, ident, PermAttachmentRead, att.Scope, attachmentResourceMeta(att)); authErr != nil {
			return RequirementRecord{}, authErr
		}
		if authErr := s.authorizeRequirementRead(ctx, ident, reqRec); authErr != nil {
			return RequirementRecord{}, authErr
		}
	}
	return reqRec, nil
}

func (s *RequirementService) handleGetAttachment(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	att, err := s.Attachments.GetMeta(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if _, authErr := s.authorizeAttachmentRead(r.Context(), ident, att); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	WriteData(w, r, http.StatusOK, att.View(), s.attachmentAllowedActions(r.Context(), ident, att))
}

func (s *RequirementService) handleDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	att, err := s.Attachments.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if _, authErr := s.authorizeAttachmentRead(r.Context(), ident, att); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	contentType := att.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": att.Filename})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(att.Content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(att.Content)
	s.auditChild(r.Context(), r, ident, "attachment.download", "attachment", att.Scope, att.ID, map[string]any{
		"requirement_id": att.RequirementID,
		"size_bytes":     att.SizeBytes,
		"sha256":         att.SHA256,
		"rev":            att.Rev,
	})
}

func (s *RequirementService) handleListAttachments(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	filter := AttachmentFilter{}
	if raw := strings.TrimSpace(q.Get("requirement_id")); raw != "" {
		if !ValidUUID(raw) || strings.ToLower(raw) != raw {
			WriteError(w, r, ErrInvalidField("requirement_id", "requirement_id must be a canonical UUID"))
			return
		}
		filter.RequirementID = raw
	}
	if raw := strings.TrimSpace(q.Get("note_id")); raw != "" {
		if !ValidUUID(raw) || strings.ToLower(raw) != raw {
			WriteError(w, r, ErrInvalidField("note_id", "note_id must be a canonical UUID"))
			return
		}
		filter.NoteID = raw
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Attachments.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	reqCache := map[string]RequirementRecord{}
	reqAllowed := map[string]bool{}
	type item struct {
		key  string
		view AttachmentView
	}
	all := make([]item, 0, len(records))
	for _, att := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermAttachmentRead, att.Scope, attachmentResourceMeta(att)); authErr != nil {
				continue
			}
			allowed, seen := reqAllowed[att.RequirementID]
			if !seen {
				reqRec, getErr := s.Requirements.GetByID(r.Context(), att.RequirementID)
				if getErr == nil {
					reqCache[att.RequirementID] = reqRec
					allowed = s.authorizeRequirementRead(r.Context(), ident, reqRec) == nil
				}
				reqAllowed[att.RequirementID] = allowed
			}
			if !allowed {
				continue
			}
		}
		all = append(all, item{key: att.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: att.View()})
	}
	start := 0
	for start < len(all) && page.AfterKey != "" {
		it := all[start]
		if it.key > page.AfterKey || (it.key == page.AfterKey && it.view.ID >= page.AfterID) {
			start++
			continue
		}
		break
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(all) {
		nextCursor = EncodeCursor(r, all[end-1].key, all[end-1].view.ID)
	} else {
		end = len(all)
	}
	views := make([]AttachmentView, 0, end-start)
	for _, it := range all[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}
