package collabv1

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func requireStoreError(t *testing.T, err *Error, status int, code, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error status=%d code=%s, got nil", status, code)
	}
	if err.Status != status || err.Code != code {
		t.Fatalf("error = status %d code %q message %q, want status %d code %q", err.Status, err.Code, err.Message, status, code)
	}
	if field != "" && err.Field != field {
		t.Fatalf("error field = %q, want %q", err.Field, field)
	}
}

func TestRequirementPostgresStoreIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	reqStore := NewPGRequirementStore(pool)
	noteStore := NewPGNoteStore(pool)
	attStore := NewPGAttachmentStore(pool)
	revStore := NewPGReviewStore(pool)

	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	actor := pgActor(100)
	actor2 := pgActor(101)
	templateID := pgActor(200)
	lockID := pgActor(201)
	otherLockID := pgActor(202)

	tenant := pgTemplateScope(ScopeKindTenant, 1, 0, 0)
	otherTenant := pgTemplateScope(ScopeKindTenant, 2, 0, 0)
	ws := pgTemplateScope(ScopeKindWorkspace, 1, 10, 0)
	proj := pgTemplateScope(ScopeKindProject, 1, 10, 20)
	proj2 := pgTemplateScope(ScopeKindProject, 1, 10, 21)

	newReq := func(scope Scope, title string) RequirementRecord {
		return RequirementRecord{
			Scope:           scope,
			Type:            "workflow",
			TemplateID:      templateID,
			TemplateVersion: 1,
			TemplateRev:     2,
			Title:           title,
			Owner:           actor,
			Priority:        "p1",
			Values:          map[string]any{"goal": "Ship requirement registry", "estimate": float64(5)},
			Roles:           []RequirementRole{{Role: "owner", Users: []string{actor, actor}}},
			State:           "draft",
		}
	}

	// Requirement CRUD, template pinning, title uniqueness, and optimistic rev.
	created, err := reqStore.Create(ctx, newReq(proj, "Requirement Alpha"), actor, now)
	if err != nil {
		t.Fatalf("create requirement: %+v", err)
	}
	if !ValidUUID(created.ID) || created.Rev != 1 || created.State != "draft" {
		t.Fatalf("created requirement = %+v", created)
	}
	if created.TemplateID != templateID || created.TemplateVersion != 1 || created.TemplateRev != 2 {
		t.Errorf("created template pin = %s/%d/%d", created.TemplateID, created.TemplateVersion, created.TemplateRev)
	}
	if created.CreatedBy != actor || created.UpdatedBy != actor || !created.CreatedAt.Equal(now) || !created.UpdatedAt.Equal(now) {
		t.Errorf("created metadata = %+v", created)
	}
	if created.Values["goal"] != "Ship requirement registry" || created.Values["estimate"] != float64(5) {
		t.Errorf("created values = %#v", created.Values)
	}
	if len(created.Roles) != 1 || len(created.Roles[0].Users) != 1 || created.Roles[0].Users[0] != actor {
		t.Errorf("created roles = %#v", created.Roles)
	}

	_, err = reqStore.Create(ctx, newReq(proj, "  requirement alpha  "), actor, now.Add(time.Second))
	requireStoreError(t, err, http.StatusBadRequest, CodeInvalidField, "title")

	createdProj2, err := reqStore.Create(ctx, newReq(proj2, "Requirement Alpha"), actor, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("create same title in other project: %+v", err)
	}
	if !ValidUUID(createdProj2.ID) || createdProj2.Scope != proj2 {
		t.Fatalf("same title other project = %+v", createdProj2)
	}
	wsReq, err := reqStore.Create(ctx, newReq(ws, "Workspace requirement"), actor, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("create workspace requirement: %+v", err)
	}
	tenantReq, err := reqStore.Create(ctx, newReq(tenant, "Tenant requirement"), actor, now.Add(4*time.Second))
	if err != nil {
		t.Fatalf("create tenant requirement: %+v", err)
	}
	if tenantReq.Scope.Kind != ScopeKindTenant || tenantReq.Scope.ProjectID != "" {
		t.Fatalf("tenant requirement scope = %+v", tenantReq.Scope)
	}
	otherReq, err := reqStore.Create(ctx, newReq(otherTenant, "Requirement Alpha"), actor, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("create other tenant requirement: %+v", err)
	}

	if _, err = reqStore.GetByID(ctx, pgActor(999)); err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("get unknown requirement = %+v", err)
	}
	if _, err = reqStore.GetByID(ctx, "not-a-uuid"); err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("get malformed requirement = %+v", err)
	}

	// Stale revision is rejected.
	stale := created
	stale.Title = "Stale update"
	_, err = reqStore.Update(ctx, tenant.TenantID, created.ID, 99, stale, actor2, now.Add(6*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeRevConflict, "")

	// Renaming to a title already active in the same scope is rejected.
	dupInProj, err := reqStore.Create(ctx, newReq(proj, "Second Proj Title"), actor, now.Add(6*time.Second))
	if err != nil {
		t.Fatalf("create duplicate-probe requirement: %+v", err)
	}
	conflictUpdate := created
	conflictUpdate.Title = "  second proj title  "
	_, err = reqStore.Update(ctx, tenant.TenantID, created.ID, 1, conflictUpdate, actor2, now.Add(7*time.Second))
	requireStoreError(t, err, http.StatusBadRequest, CodeInvalidField, "title")
	archivedPlaceholder, err := reqStore.Archive(ctx, tenant.TenantID, dupInProj.ID, 1, actor, now.Add(7*time.Second))
	if err != nil {
		t.Fatalf("archive duplicate-probe requirement: %+v", err)
	}
	_ = archivedPlaceholder

	mutable := created
	mutable.Title = "Requirement Alpha v2"
	mutable.Owner = actor2
	mutable.Priority = "p2"
	mutable.Values = map[string]any{"goal": "Updated goal", "estimate": float64(8)}
	mutable.Roles = []RequirementRole{{Role: "owner", Users: []string{actor2}}}
	mutable.State = "reviewing"
	updated, err := reqStore.Update(ctx, tenant.TenantID, created.ID, 1, mutable, actor2, now.Add(8*time.Second))
	if err != nil {
		t.Fatalf("update requirement: %+v", err)
	}
	if updated.Rev != 2 || updated.Title != "Requirement Alpha v2" || updated.Owner != actor2 ||
		updated.Priority != "p2" || updated.State != "reviewing" || updated.TemplateID != templateID ||
		updated.TemplateVersion != 1 || updated.TemplateRev != 2 {
		t.Errorf("updated requirement = %+v", updated)
	}
	if updated.Values["goal"] != "Updated goal" || updated.Values["estimate"] != float64(8) {
		t.Errorf("updated values = %#v", updated.Values)
	}
	if updated.CreatedBy != actor || updated.UpdatedBy != actor2 || !updated.UpdatedAt.Equal(now.Add(8*time.Second)) {
		t.Errorf("updated metadata = %+v", updated)
	}

	_, err = reqStore.Update(ctx, otherTenant.TenantID, created.ID, 2, mutable, actor2, now.Add(9*time.Second))
	if err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant update = %+v, want 404", err)
	}

	// List scopes, filters, ordering, and handover lock visibility.
	projectRows, err := reqStore.List(ctx, tenant.TenantID, proj, RequirementFilter{})
	if err != nil {
		t.Fatalf("list project requirements: %+v", err)
	}
	if len(projectRows) != 1 || projectRows[0].ID != created.ID {
		t.Fatalf("project list = %+v", projectRows)
	}
	wsRows, err := reqStore.List(ctx, tenant.TenantID, ws, RequirementFilter{})
	if err != nil || len(wsRows) != 3 || wsRows[0].ID != created.ID || wsRows[1].ID != wsReq.ID || wsRows[2].ID != createdProj2.ID {
		t.Fatalf("workspace list = %+v, err=%+v", wsRows, err)
	}
	tenantRows, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{})
	if err != nil || len(tenantRows) != 4 {
		t.Fatalf("tenant list count = %d, err=%+v", len(tenantRows), err)
	}
	filtered, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{State: "reviewing", Owner: actor2, Priority: "p2", Type: "workflow"})
	if err != nil || len(filtered) != 1 || filtered[0].ID != created.ID {
		t.Fatalf("filtered list = %+v, err=%+v", filtered, err)
	}
	none, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{State: "closed"})
	if err != nil || len(none) != 0 {
		t.Fatalf("state miss list = %+v, err=%+v", none, err)
	}

	// Handover lock blocks updates and archive until released.
	locked, err := reqStore.AcquireHandoverLock(ctx, tenant.TenantID, created.ID, lockID, actor, now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("acquire lock: %+v", err)
	}
	if locked.HandoverLockID != lockID || locked.Rev != 3 {
		t.Fatalf("locked requirement = %+v", locked)
	}
	_, err = reqStore.AcquireHandoverLock(ctx, tenant.TenantID, created.ID, otherLockID, actor, now.Add(11*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeHandoverLocked, "")
	_, err = reqStore.Update(ctx, tenant.TenantID, created.ID, 3, mutable, actor, now.Add(11*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeHandoverLocked, "")
	_, err = reqStore.Archive(ctx, tenant.TenantID, created.ID, 3, actor, now.Add(11*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeHandoverLocked, "")
	pending := true
	lockedRows, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{HandoverPending: &pending})
	if err != nil || len(lockedRows) != 1 || lockedRows[0].ID != created.ID {
		t.Fatalf("handover pending list = %+v, err=%+v", lockedRows, err)
	}
	notPending := false
	unlockedRows, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{HandoverPending: &notPending})
	if err != nil || len(unlockedRows) != 3 {
		t.Fatalf("handover not-pending list = %+v, err=%+v", unlockedRows, err)
	}
	_, err = reqStore.ReleaseHandoverLock(ctx, tenant.TenantID, created.ID, otherLockID, actor, now.Add(12*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeHandoverLocked, "")
	released, err := reqStore.ReleaseHandoverLock(ctx, tenant.TenantID, created.ID, lockID, actor, now.Add(12*time.Second))
	if err != nil || released.HandoverLockID != "" || released.Rev != 4 {
		t.Fatalf("released requirement = %+v, err=%+v", released, err)
	}

	// Archive is optimistic, soft, and frees the title for reuse.
	_, err = reqStore.Archive(ctx, tenant.TenantID, created.ID, 3, actor, now.Add(13*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeRevConflict, "")
	archived, err := reqStore.Archive(ctx, tenant.TenantID, created.ID, 4, actor, now.Add(13*time.Second))
	if err != nil || archived.ArchivedAt == nil || archived.ArchivedBy != actor || archived.Rev != 5 {
		t.Fatalf("archived requirement = %+v, err=%+v", archived, err)
	}
	_, err = reqStore.Update(ctx, tenant.TenantID, created.ID, 5, mutable, actor, now.Add(14*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = reqStore.Archive(ctx, tenant.TenantID, created.ID, 5, actor, now.Add(14*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	activeRows, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{})
	if err != nil || len(activeRows) != 3 {
		t.Fatalf("active list after archive = %+v, err=%+v", activeRows, err)
	}
	allRows, err := reqStore.List(ctx, tenant.TenantID, tenant, RequirementFilter{IncludeArchived: true})
	if err != nil || len(allRows) != 5 {
		t.Fatalf("all list after archive = %+v, err=%+v", allRows, err)
	}
	recreated, err := reqStore.Create(ctx, newReq(proj, "Requirement Alpha v2"), actor, now.Add(15*time.Second))
	if err != nil {
		t.Fatalf("recreate archived title: %+v", err)
	}
	if recreated.ID == created.ID || recreated.Rev != 1 {
		t.Fatalf("recreated = %+v", recreated)
	}

	// Notes: CRUD, revision checks, archive, ordering, and tenant isolation.
	noteProjScope := recreated.Scope
	note1, err := noteStore.Create(ctx, NoteRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		Body:          "First integration note",
	}, actor, now.Add(20*time.Second))
	if err != nil || note1.Kind != NoteKindComment || note1.Rev != 1 || len(note1.FileRefs) != 0 {
		t.Fatalf("created note = %+v, err=%+v", note1, err)
	}
	attSeed1, err := attStore.Create(ctx, AttachmentRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		Filename:      "spec.txt",
		ContentType:   "text/plain; charset=utf-8",
		Content:       []byte("spec content"),
		SizeBytes:     int64(len("spec content")),
		SHA256:        sha256HexForTest([]byte("spec content")),
	}, actor, now.Add(21*time.Second))
	if err != nil {
		t.Fatalf("create attachment seed: %+v", err)
	}
	note2, err := noteStore.Create(ctx, NoteRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		Kind:          NoteKindClarification,
		Body:          "Second note with refs",
		FileRefs:      []string{attSeed1.ID, attSeed1.ID},
	}, actor2, now.Add(22*time.Second))
	if err != nil || note2.Kind != NoteKindClarification || len(note2.FileRefs) != 1 || note2.FileRefs[0] != attSeed1.ID {
		t.Fatalf("created note2 = %+v, err=%+v", note2, err)
	}
	notes, err := noteStore.ListByRequirement(ctx, tenant.TenantID, recreated.ID, false)
	if err != nil || len(notes) != 2 || notes[0].ID != note1.ID || notes[1].ID != note2.ID {
		t.Fatalf("notes list = %+v, err=%+v", notes, err)
	}
	if foreignNotes, err := noteStore.ListByRequirement(ctx, otherTenant.TenantID, recreated.ID, false); err != nil || len(foreignNotes) != 0 {
		t.Fatalf("foreign tenant notes = %+v, err=%+v", foreignNotes, err)
	}
	_, err = noteStore.Update(ctx, tenant.TenantID, note1.ID, 2, "stale", nil, actor, now.Add(23*time.Second))
	requireStoreError(t, err, http.StatusConflict, CodeRevConflict, "")
	updatedNote, err := noteStore.Update(ctx, tenant.TenantID, note1.ID, 1, "Updated note body", []string{attSeed1.ID}, actor2, now.Add(24*time.Second))
	if err != nil || updatedNote.Rev != 2 || updatedNote.Body != "Updated note body" || updatedNote.UpdatedBy != actor2 || len(updatedNote.FileRefs) != 1 {
		t.Fatalf("updated note = %+v, err=%+v", updatedNote, err)
	}
	_, err = noteStore.Archive(ctx, otherTenant.TenantID, note1.ID, 2, actor2, now.Add(25*time.Second))
	if err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant archive note = %+v", err)
	}
	archivedNote, err := noteStore.Archive(ctx, tenant.TenantID, note1.ID, 2, actor2, now.Add(25*time.Second))
	if err != nil || archivedNote.ArchivedAt == nil || archivedNote.Rev != 3 {
		t.Fatalf("archived note = %+v, err=%+v", archivedNote, err)
	}
	_, err = noteStore.Update(ctx, tenant.TenantID, note1.ID, 3, "After archive", nil, actor2, now.Add(26*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = noteStore.Archive(ctx, tenant.TenantID, note1.ID, 3, actor2, now.Add(26*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	activeNotes, err := noteStore.ListByRequirement(ctx, tenant.TenantID, recreated.ID, false)
	if err != nil || len(activeNotes) != 1 || activeNotes[0].ID != note2.ID {
		t.Fatalf("active notes = %+v, err=%+v", activeNotes, err)
	}
	allNotes, err := noteStore.ListByRequirement(ctx, tenant.TenantID, recreated.ID, true)
	if err != nil || len(allNotes) != 2 {
		t.Fatalf("all notes = %+v, err=%+v", allNotes, err)
	}

	// Attachments: bytea roundtrip, metadata listing, scope coverage, filters.
	att2, err := attStore.Create(ctx, AttachmentRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		NoteID:        note2.ID,
		Filename:      "diagram.bin",
		ContentType:   "application/octet-stream",
		Content:       []byte{0x00, 0x01, 0xfe, 0xff},
		SizeBytes:     4,
		SHA256:        sha256HexForTest([]byte{0x00, 0x01, 0xfe, 0xff}),
	}, actor, now.Add(27*time.Second))
	if err != nil || att2.Rev != 1 {
		t.Fatalf("created attachment2 = %+v, err=%+v", att2, err)
	}
	full, err := attStore.GetByID(ctx, att2.ID)
	if err != nil || !bytes.Equal(full.Content, []byte{0x00, 0x01, 0xfe, 0xff}) || full.SHA256 != att2.SHA256 {
		t.Fatalf("get attachment content = %+v, err=%+v", full, err)
	}
	meta, err := attStore.GetMeta(ctx, att2.ID)
	if err != nil || meta.Content != nil || meta.Filename != "diagram.bin" || meta.NoteID != note2.ID {
		t.Fatalf("get attachment metadata = %+v, err=%+v", meta, err)
	}
	if _, err := attStore.GetByID(ctx, pgActor(998)); err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("get unknown attachment = %+v", err)
	}
	attRows, err := attStore.List(ctx, tenant.TenantID, ws, AttachmentFilter{})
	if err != nil || len(attRows) != 2 || attRows[0].ID != att2.ID || attRows[1].ID != attSeed1.ID {
		t.Fatalf("attachment workspace list = %+v, err=%+v", attRows, err)
	}
	for _, rec := range attRows {
		if rec.Content != nil {
			t.Errorf("attachment list leaked content for %s", rec.ID)
		}
	}
	attFiltered, err := attStore.List(ctx, tenant.TenantID, proj, AttachmentFilter{RequirementID: recreated.ID, NoteID: note2.ID})
	if err != nil || len(attFiltered) != 1 || attFiltered[0].ID != att2.ID {
		t.Fatalf("attachment filtered list = %+v, err=%+v", attFiltered, err)
	}
	if foreignAtt, err := attStore.List(ctx, otherTenant.TenantID, proj, AttachmentFilter{}); err != nil || len(foreignAtt) != 0 {
		t.Fatalf("foreign tenant attachments = %+v, err=%+v", foreignAtt, err)
	}

	// Reviews: immutable append-only records in insertion order.
	review1, err := revStore.Create(ctx, ReviewRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		Result:        ReviewResultPassed,
		Opinion:       "Baseline confirmed",
		ReviewerID:    actor,
		ReviewerType:  "user",
	}, actor, now.Add(30*time.Second))
	if err != nil || review1.Rev != 1 || review1.ReviewerType != "user" {
		t.Fatalf("created review1 = %+v, err=%+v", review1, err)
	}
	review2, err := revStore.Create(ctx, ReviewRecord{
		Scope:         noteProjScope,
		RequirementID: recreated.ID,
		Result:        ReviewResultReturned,
		Opinion:       "Needs clarification",
		ReviewerID:    actor2,
		ReviewerType:  "agent",
	}, actor2, now.Add(31*time.Second))
	if err != nil || review2.ReviewerType != "agent" {
		t.Fatalf("created review2 = %+v, err=%+v", review2, err)
	}
	reviews, err := revStore.ListByRequirement(ctx, tenant.TenantID, recreated.ID)
	if err != nil || len(reviews) != 2 || reviews[0].ID != review1.ID || reviews[1].ID != review2.ID {
		t.Fatalf("reviews list = %+v, err=%+v", reviews, err)
	}
	if foreignReviews, err := revStore.ListByRequirement(ctx, otherTenant.TenantID, recreated.ID); err != nil || len(foreignReviews) != 0 {
		t.Fatalf("foreign tenant reviews = %+v, err=%+v", foreignReviews, err)
	}
	if _, err := revStore.GetByID(ctx, pgActor(997)); err == nil || err.Status != http.StatusNotFound {
		t.Fatalf("get unknown review = %+v", err)
	}

	// Archiving the parent blocks every child write at the store boundary.
	if _, err := reqStore.Archive(ctx, tenant.TenantID, recreated.ID, recreated.Rev, actor, now.Add(32*time.Second)); err != nil {
		t.Fatalf("archive parent requirement: %+v", err)
	}
	_, err = noteStore.Update(ctx, tenant.TenantID, note2.ID, note2.Rev, "after parent archive", nil, actor, now.Add(33*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = noteStore.Archive(ctx, tenant.TenantID, note2.ID, note2.Rev, actor, now.Add(33*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = noteStore.Create(ctx, NoteRecord{
		Scope: noteProjScope, RequirementID: recreated.ID, Body: "after parent archive",
	}, actor, now.Add(34*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = attStore.Create(ctx, AttachmentRecord{
		Scope: noteProjScope, RequirementID: recreated.ID, Filename: "late.txt",
		ContentType: "text/plain; charset=utf-8", Content: []byte("late"), SizeBytes: 4,
		SHA256: sha256HexForTest([]byte("late")),
	}, actor, now.Add(34*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, err = revStore.Create(ctx, ReviewRecord{
		Scope: noteProjScope, RequirementID: recreated.ID, Result: ReviewResultPassed,
		Opinion: "late review", ReviewerID: actor, ReviewerType: "user",
	}, actor, now.Add(34*time.Second))
	requireStoreError(t, err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	note2After, err := noteStore.GetByID(ctx, note2.ID)
	if err != nil || note2After.Rev != note2.Rev || note2After.Body != note2.Body || note2After.Archived() || len(note2After.FileRefs) != len(note2.FileRefs) {
		t.Fatalf("note2 after rejected parent-archive writes = %+v, err=%+v", note2After, err)
	}

	// Database constraints guard direct writes and row counts match fixtures.
	var (
		reqCount  int
		noteCount int
		attCount  int
		revCount  int
	)
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid),
		(SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid),
		(SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid),
		(SELECT count(*) FROM collab.review WHERE tenant_id = $1::uuid)`, tenant.TenantID).Scan(&reqCount, &noteCount, &attCount, &revCount); err != nil {
		t.Fatalf("count persisted rows: %v", err)
	}
	if reqCount != 6 || noteCount != 2 || attCount != 2 || revCount != 2 {
		t.Errorf("persisted counts = req:%d note:%d att:%d rev:%d", reqCount, noteCount, attCount, revCount)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.note (tenant_id, scope_kind, workspace_id, project_id, scope_key, created_by, updated_by, requirement_id, kind, body)
		VALUES ($1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, $4::uuid, $4::uuid, $5::uuid, 'chat', 'bad', $6::uuid)`,
		tenant.TenantID, noteProjScope.WorkspaceID, noteProjScope.ProjectID, actor, recreated.ID, noteProjScope.TenantID); err == nil {
		t.Error("expected note kind constraint rejection")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.requirement (tenant_id, scope_kind, workspace_id, project_id, scope_key, created_by, updated_by, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, 'tenant', NULL, NULL, $1::uuid, $2::uuid, $2::uuid, 'workflow', $3::uuid, 1, 1, '   ', 'draft')`,
		tenant.TenantID, actor, templateID); err == nil {
		t.Error("expected requirement blank title constraint rejection")
	}
	_ = otherReq
}

func sha256HexForTest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// newPGReqHarness builds the full requirement HTTP stack over PostgreSQL
// stores while keeping identity resolution and policy checks deterministic.
func newPGReqHarness(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (*reqHarness, *PGTemplateStore, TemplateRecord) {
	t.Helper()
	base := newTemplateHarness(t)
	templates := NewPGTemplateStore(pool)
	reqStore := NewPGRequirementStore(pool)
	noteStore := NewPGNoteStore(pool)
	handoverSvc := RegisterHandoverRoutes(base.rt, HandoverDeps{
		Handovers:    NewPGHandoverStore(pool),
		Requirements: reqStore,
		Templates:    templates,
		Notes:        noteStore,
	})
	svc := RegisterRequirementRoutes(base.rt, RequirementDeps{
		Requirements: reqStore,
		Templates:    templates,
		Notes:        noteStore,
		Attachments:  NewPGAttachmentStore(pool),
		Reviews:      NewPGReviewStore(pool),
		Handover:     handoverSvc,
	})
	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: base.proj1Scope(), Type: "workflow", Name: "PG workflow"}
	rec.ApplyTemplateConfig(requirementWorkflowConfig())
	created, err := templates.Create(ctx, rec, base.adminA, seedTime)
	if err != nil {
		t.Fatalf("seed PG template create: %+v", err)
	}
	active, err := templates.UpdateState(ctx, base.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, base.adminA, seedTime.Add(time.Second))
	if err != nil {
		t.Fatalf("seed PG template activate: %+v", err)
	}
	clock := seedTime.Add(10 * time.Minute)
	tick := 0
	clockFn := func() time.Time {
		tick++
		return clock.Add(time.Duration(tick) * time.Second)
	}
	svc.Now = clockFn
	handoverSvc.Now = clockFn
	return &reqHarness{templateHarness: base, reqSvc: svc, handoverSvc: handoverSvc}, templates, active
}

func TestRequirementPostgresHTTPIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h, _, active := newPGReqHarness(t, pool, ctx)

	// Create requirement through HTTP and confirm it persists to PostgreSQL.
	createdBody := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    "PG requirement lifecycle",
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "Ship persisted flow"},
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
	})
	reqID := createdBody["id"].(string)
	if !ValidUUID(reqID) || createdBody["template_id"] != active.ID || createdBody["template_version"] != float64(active.Version) || createdBody["template_rev"] != float64(active.Rev) || createdBody["rev"] != float64(1) {
		t.Fatalf("created requirement = %#v", createdBody)
	}
	guestRead := h.getRequirement(t, h.guestA, reqID)
	if requirementData(t, guestRead)["title"] != "PG requirement lifecycle" {
		t.Fatalf("guest read = %#v", guestRead)
	}

	// Ordinary transitions cannot enter the baseline_confirmed state.
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "baselined", "comment": "Attempt direct baseline"}), "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if afterBaseline := requirementData(t, h.getRequirement(t, h.memberA, reqID)); afterBaseline["state"] != "draft" || afterBaseline["rev"] != float64(1) {
		t.Fatalf("baseline reject mutated requirement = %#v", afterBaseline)
	}

	// Draft -> reviewing requires owner and goal and persists values.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "reviewing", "values": map[string]any{"goal": "Ship persisted flow", "scope": "Server"}}), "1")
	transitioned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if transitioned["state"] != "reviewing" || transitioned["rev"] != float64(2) {
		t.Fatalf("transitioned = %#v", transitioned)
	}

	// Add comment and clarification notes; requirement rev is unchanged.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"  Ready for review  "}`, "2")
	note1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	note1ID := note1["id"].(string)
	if note1["kind"] != NoteKindComment || note1["body"] != "Ready for review" {
		t.Fatalf("note1 = %#v", note1)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.leadA, `{"kind":"clarification","body":"Clarify scope boundary"}`, "2")
	note2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	note2ID := note2["id"].(string)

	// Upload an attachment linked to the clarification note and read it back.
	uploadContent := []byte("attachment payload from integration test\n")
	rec = h.uploadAttachment(t, h.memberA, uploadFields(h.proj1Scope(), reqID, note2ID), "notes/evidence.txt", "text/plain", uploadContent)
	uploadedBody := decodeSuccess(t, rec, http.StatusCreated)
	uploaded := requirementData(t, uploadedBody)
	attID := uploaded["id"].(string)
	uploadSHA := sha256HexForTest(uploadContent)
	if uploaded["filename"] != "evidence.txt" || uploaded["size_bytes"] != float64(len(uploadContent)) || uploaded["sha256"] != uploadSHA || uploaded["note_id"] != note2ID {
		t.Fatalf("uploaded attachment = %#v", uploaded)
	}
	if got := strings.Join(templateActions(t, uploadedBody), ","); got != "download" {
		t.Errorf("upload actions = %q", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+attID+"/download", h.guestA, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), uploadContent) {
		t.Errorf("downloaded content = %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("download content-type = %q", ct)
	}

	// Attach the uploaded file to a note via file_refs and persist the update.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note2ID, h.leadA, jsonBody(map[string]any{"file_refs": []string{attID}}), "1")
	patchedNote := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patchedNote["rev"] != float64(2) || len(patchedNote["file_refs"].([]any)) != 1 {
		t.Fatalf("patched note = %#v", patchedNote)
	}

	// Reviews are append-only; requirement rev still 2.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.leadA, `{"result":"passed","opinion":"Baseline confirmed"}`, "2")
	review := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	reviewID := review["id"].(string)
	if review["result"] != ReviewResultPassed || review["reviewer_id"] != h.leadA || review["reviewer_type"] != "user" {
		t.Fatalf("review = %#v", review)
	}

	// reviewing -> approved requires scope and a comment.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "approved", "comment": "Approved with scope", "values": map[string]any{"scope": "Server and API"}}), "2")
	approved := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if approved["state"] != "approved" || approved["rev"] != float64(3) {
		t.Fatalf("approved = %#v", approved)
	}

	// Transition notes are immutable trace records at HTTP and store boundaries.
	approvedNotes := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, "", nil), http.StatusOK))
	transitionNoteID := ""
	for _, n := range approvedNotes {
		if n["kind"] == NoteKindTransition {
			transitionNoteID, _ = n["id"].(string)
		}
	}
	if !ValidUUID(transitionNoteID) {
		t.Fatalf("missing transition note in %#v", approvedNotes)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+transitionNoteID, h.memberA, `{"body":"Rewrite transition"}`, "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+transitionNoteID, h.adminA, "", "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	pgNotes := NewPGNoteStore(pool)
	_, noteErr := pgNotes.Update(ctx, h.tenantA, transitionNoteID, 1, "direct rewrite", nil, h.memberA, time.Now().UTC())
	requireStoreError(t, noteErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, noteErr = pgNotes.Archive(ctx, h.tenantA, transitionNoteID, 1, h.adminA, time.Now().UTC())
	requireStoreError(t, noteErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	transitionNoteGet := requirementData(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/notes/"+transitionNoteID, h.memberA, "", nil), http.StatusOK))
	if transitionNoteGet["body"] != "Approved with scope" || transitionNoteGet["rev"] != float64(1) || transitionNoteGet["archived"] != false {
		t.Errorf("transition note after rejected writes = %#v", transitionNoteGet)
	}

	// approved -> closed is handover-gated: creates a pending handover and locks
	// the requirement without advancing its state; revoking releases the lock.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "closed", "comment": "Attempt handover early", "receivers": []any{map[string]any{"kind": "user", "id": h.memberA}}}), "3")
	locked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	handoverID, _ := locked["handover_id"].(string)
	if locked["state"] != "approved" || locked["rev"] != float64(4) || locked["handover_locked"] != true || !ValidUUID(handoverID) {
		t.Fatalf("requirement after handover create = %#v", locked)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/handovers/"+handoverID+"/decide", h.memberA,
		jsonBody(map[string]any{"action": "revoke", "reason": "release for lifecycle test"}), writeHeaders(h.nextKey("pg-handover-revoke"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	stillApproved := h.getRequirement(t, h.memberA, reqID)
	released := requirementData(t, stillApproved)
	if released["state"] != "approved" || released["handover_locked"] != false || released["rev"] != float64(5) {
		t.Fatalf("requirement after handover revoke = %#v", released)
	}

	// List endpoints return persisted rows and filters.
	allList := h.listRequirements(t, h.memberA, h.proj1Scope(), "")
	if items := listItems(t, allList); len(items) != 1 || items[0]["id"] != reqID || items[0]["state"] != "approved" {
		t.Fatalf("all list = %#v", allList)
	}
	approvedList := h.listRequirements(t, h.memberA, h.proj1Scope(), "state=approved")
	if items := listItems(t, approvedList); len(items) != 1 {
		t.Fatalf("approved list = %#v", approvedList)
	}
	notesList := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes", h.guestA, "", nil), http.StatusOK)
	notes := listItems(t, notesList)
	// Comment, clarification, and transition notes for approved.
	if len(notes) != 3 || notes[0]["id"] != note1ID || notes[1]["id"] != note2ID || notes[2]["kind"] != NoteKindTransition {
		t.Fatalf("notes list = %#v", notes)
	}
	reviewsList := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/reviews", h.guestA, "", nil), http.StatusOK)
	if items := listItems(t, reviewsList); len(items) != 1 || items[0]["id"] != reviewID {
		t.Fatalf("reviews list = %#v", reviewsList)
	}

	// Archive requirement through HTTP; lists exclude it and notes become immutable.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", "5")
	archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archived["archived"] != true || archived["rev"] != float64(6) {
		t.Fatalf("archived = %#v", archived)
	}
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", "6")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if items := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "")); len(items) != 0 {
		t.Fatalf("list after archive = %#v", items)
	}

	// Existing unarchived notes on an archived requirement reject PATCH/DELETE,
	// and the PostgreSQL note store enforces the parent-archive guard directly.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"body":"After parent archive"}`, "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+note2ID, h.adminA, "", "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	directNotes := NewPGNoteStore(pool)
	_, noteErr = directNotes.Update(ctx, h.tenantA, note2ID, 2, "direct after archive", nil, h.memberA, time.Now().UTC())
	requireStoreError(t, noteErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, noteErr = directNotes.Archive(ctx, h.tenantA, note2ID, 2, h.adminA, time.Now().UTC())
	requireStoreError(t, noteErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	notesAfterArchive := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, "", nil), http.StatusOK))
	if len(notesAfterArchive) != 3 || notesAfterArchive[0]["id"] != note1ID || notesAfterArchive[0]["body"] != "Ready for review" || notesAfterArchive[0]["rev"] != float64(1) {
		t.Errorf("notes after archived parent writes = %#v", notesAfterArchive)
	}
	if notesAfterArchive[1]["id"] != note2ID || notesAfterArchive[1]["body"] != "Clarify scope boundary" || notesAfterArchive[1]["rev"] != float64(2) || len(notesAfterArchive[1]["file_refs"].([]any)) != 1 {
		t.Errorf("note2 after archived parent writes = %#v", notesAfterArchive[1])
	}

	// Direct PostgreSQL snapshots confirm persisted state and desensitized fields.
	var (
		dbState, dbTitle, dbOwner, dbPriority, valuesJSON, rolesJSON string
		dbRev                                                        int64
		dbArchivedAt                                                 *time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT state, rev, title, COALESCE(owner::text, ''), COALESCE(priority, ''), values_json::text, roles_json::text, archived_at
		FROM collab.requirement WHERE id = $1::uuid AND tenant_id = $2::uuid`, reqID, h.tenantA).
		Scan(&dbState, &dbRev, &dbTitle, &dbOwner, &dbPriority, &valuesJSON, &rolesJSON, &dbArchivedAt); err != nil {
		t.Fatalf("query persisted requirement: %v", err)
	}
	if dbState != "approved" || dbRev != 6 || dbTitle != "PG requirement lifecycle" || dbOwner != h.memberA || dbPriority != "p1" || dbArchivedAt == nil {
		t.Errorf("persisted requirement row = state:%s rev:%d title:%q owner:%s priority:%s archived:%v", dbState, dbRev, dbTitle, dbOwner, dbPriority, dbArchivedAt)
	}
	if !strings.Contains(valuesJSON, "Ship persisted flow") || !strings.Contains(valuesJSON, "Server and API") {
		t.Errorf("persisted values_json = %s", valuesJSON)
	}
	if !strings.Contains(rolesJSON, `"owner"`) || !strings.Contains(rolesJSON, h.memberA) {
		t.Errorf("persisted roles_json = %s", rolesJSON)
	}
	var (
		dbNoteCount   int
		dbAttCount    int
		dbReviewCount int
		dbAttFilename string
		dbAttSHA      string
		dbAttSize     int64
		dbAttLen      int
		dbReviewRes   string
		dbReviewOp    string
		dbReviewer    string
	)
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM collab.note WHERE requirement_id = $1::uuid AND tenant_id = $2::uuid),
		(SELECT count(*) FROM collab.attachment WHERE requirement_id = $1::uuid AND tenant_id = $2::uuid),
		(SELECT count(*) FROM collab.review WHERE requirement_id = $1::uuid AND tenant_id = $2::uuid)`, reqID, h.tenantA).
		Scan(&dbNoteCount, &dbAttCount, &dbReviewCount); err != nil {
		t.Fatalf("query persisted child counts: %v", err)
	}
	if dbNoteCount != 3 || dbAttCount != 1 || dbReviewCount != 1 {
		t.Errorf("persisted child counts = note:%d att:%d review:%d", dbNoteCount, dbAttCount, dbReviewCount)
	}
	if err := pool.QueryRow(ctx, `SELECT filename, sha256, size_bytes, octet_length(content)
		FROM collab.attachment WHERE id = $1::uuid AND tenant_id = $2::uuid`, attID, h.tenantA).
		Scan(&dbAttFilename, &dbAttSHA, &dbAttSize, &dbAttLen); err != nil {
		t.Fatalf("query persisted attachment: %v", err)
	}
	if dbAttFilename != "evidence.txt" || dbAttSHA != uploadSHA || dbAttSize != int64(len(uploadContent)) || dbAttLen != len(uploadContent) {
		t.Errorf("persisted attachment = filename:%s sha:%s size:%d contentLen:%d", dbAttFilename, dbAttSHA, dbAttSize, dbAttLen)
	}
	var dbReviewType string
	if err := pool.QueryRow(ctx, `SELECT result, opinion, reviewer_id::text, reviewer_type
		FROM collab.review WHERE id = $1::uuid AND tenant_id = $2::uuid`, reviewID, h.tenantA).
		Scan(&dbReviewRes, &dbReviewOp, &dbReviewer, &dbReviewType); err != nil {
		t.Fatalf("query persisted review: %v", err)
	}
	if dbReviewRes != ReviewResultPassed || dbReviewOp != "Baseline confirmed" || dbReviewer != h.leadA || dbReviewType != "user" {
		t.Errorf("persisted review = result:%s opinion:%q reviewer:%s type:%s", dbReviewRes, dbReviewOp, dbReviewer, dbReviewType)
	}

	// Audit sink records desensitized events for the HTTP lifecycle.
	events := h.audit.Records()
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Action] = true
		for k, v := range ev.Metadata {
			key := strings.ToLower(k)
			if key == "content" || key == "body" || key == "filename" || key == "file_refs" || key == "file" {
				t.Errorf("audit event %s contains sensitive metadata key %q", ev.Action, k)
			}
			if s, ok := v.(string); ok && s == "attachment payload from integration test\n" {
				t.Errorf("audit event %s leaked attachment content", ev.Action)
			}
		}
	}
	for _, action := range []string{"requirement.create", "requirement.transition", "note.create", "note.update", "attachment.create", "attachment.download", "review.create", "requirement.archive"} {
		if !seen[action] {
			t.Errorf("audit sink missing action %q; saw %v", action, seen)
		}
	}

}

func TestRequirementPostgresTransitionAtomicityIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h, _, _ := newPGReqHarness(t, pool, ctx)

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    "PG atomic transition",
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "before"},
	})
	reqID := created["id"].(string)

	if _, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION collab.test_fail_transition_note() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'injected transition note failure';
END $$`); err != nil {
		t.Fatalf("create failure trigger function: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_fail_transition_note ON collab.note`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS collab.test_fail_transition_note()`)
	})
	if _, err := pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail_transition_note ON collab.note`); err != nil {
		t.Fatalf("drop stale failure trigger: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TRIGGER test_fail_transition_note
		BEFORE INSERT ON collab.note
		FOR EACH ROW WHEN (NEW.requirement_id = '`+reqID+`'::uuid)
		EXECUTE FUNCTION collab.test_fail_transition_note()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	body := jsonBody(map[string]any{
		"to":      "reviewing",
		"comment": "  Atomic PG comment  ",
		"values":  map[string]any{"owner": h.memberA, "goal": "after", "scope": "Server"},
	})
	key := h.nextKey("pg-transition-atomic")
	doTransition := func(ifMatch string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, body, writeHeaders(key, ifMatch))
	}
	transitionAuditCount := func() int {
		n := 0
		for _, a := range h.audit.Records() {
			if a.Action == "requirement.transition" && a.TargetID == reqID {
				n++
			}
		}
		return n
	}
	noteCount := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, reqID).Scan(&n); err != nil {
			t.Fatalf("count notes: %v", err)
		}
		return n
	}
	requirementSnapshot := func() (string, int64, string) {
		var state, valuesJSON string
		var rev int64
		if err := pool.QueryRow(ctx, `SELECT state, rev, values_json::text FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&state, &rev, &valuesJSON); err != nil {
			t.Fatalf("query requirement snapshot: %v", err)
		}
		return state, rev, valuesJSON
	}

	// Inject a note insert failure: the transaction must roll back the
	// requirement update, note insert, and success audit, and release the key.
	failed := doTransition("1")
	assertError(t, failed, http.StatusInternalServerError, CodeInternal)
	state, rev, valuesJSON := requirementSnapshot()
	if state != "draft" || rev != 1 || !strings.Contains(valuesJSON, `"before"`) || strings.Contains(valuesJSON, `"after"`) {
		t.Errorf("requirement after injected failure = state:%s rev:%d values:%s", state, rev, valuesJSON)
	}
	if got := noteCount(); got != 0 {
		t.Errorf("notes after injected failure = %d, want 0", got)
	}
	if got := transitionAuditCount(); got != 0 {
		t.Errorf("transition audits after injected failure = %d, want 0", got)
	}

	if _, err := pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail_transition_note ON collab.note`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	// Retrying the same key now succeeds exactly once.
	retriedRec := doTransition("1")
	retriedBody := decodeSuccess(t, retriedRec, http.StatusOK)
	if retriedRec.Header().Get(HeaderReplayed) == "true" {
		t.Errorf("retry after injected failure unexpectedly replayed")
	}
	retried := requirementData(t, retriedBody)
	if retried["state"] != "reviewing" || retried["rev"] != float64(2) {
		t.Errorf("retried transition = %#v", retried)
	}
	state, rev, valuesJSON = requirementSnapshot()
	if state != "reviewing" || rev != 2 || !strings.Contains(valuesJSON, `"after"`) {
		t.Errorf("requirement after retry = state:%s rev:%d values:%s", state, rev, valuesJSON)
	}
	if got := noteCount(); got != 1 {
		t.Errorf("notes after retry = %d, want 1", got)
	}
	var noteKind, noteBody string
	if err := pool.QueryRow(ctx, `SELECT kind, body FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, reqID).Scan(&noteKind, &noteBody); err != nil {
		t.Fatalf("query transition note: %v", err)
	}
	if noteKind != NoteKindTransition || noteBody != "Atomic PG comment" {
		t.Errorf("transition note = kind:%s body:%q", noteKind, noteBody)
	}
	if got := transitionAuditCount(); got != 1 {
		t.Errorf("transition audits after retry = %d, want 1", got)
	}

	// Replaying the successful key must not create another rev, note, or audit.
	replayRec := doTransition("1")
	replayBody := decodeSuccess(t, replayRec, http.StatusOK)
	if replayRec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("replay header = %q, want true", replayRec.Header().Get(HeaderReplayed))
	}
	replayed := requirementData(t, replayBody)
	if replayed["state"] != "reviewing" || replayed["rev"] != float64(2) {
		t.Errorf("replayed transition = %#v", replayed)
	}
	state, rev, _ = requirementSnapshot()
	if state != "reviewing" || rev != 2 {
		t.Errorf("requirement after replay = state:%s rev:%d", state, rev)
	}
	if got := noteCount(); got != 1 {
		t.Errorf("notes after replay = %d, want 1", got)
	}
	if got := transitionAuditCount(); got != 1 {
		t.Errorf("transition audits after replay = %d, want 1", got)
	}
}

func TestRequirementPostgresRolesFieldPatchIsolationIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h, templates, _ := newPGReqHarness(t, pool, ctx)

	seedTime := time.Date(2026, 12, 27, 9, 5, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: h.proj1Scope(), Type: "roles_field", Name: "PG roles field template"}
	rec.ApplyTemplateConfig(requirementRolesFieldConfig())
	created, err := templates.Create(ctx, rec, h.adminA, seedTime)
	if err != nil {
		t.Fatalf("create PG roles field template: %+v", err)
	}
	active, err := templates.UpdateState(ctx, h.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, seedTime.Add(time.Second))
	if err != nil || active.State != TemplateVersionActive {
		t.Fatalf("activate PG roles field template: active=%+v err=%+v", active, err)
	}

	verifyRolesFieldPatchIsolation(t, h, "roles_field", "PG custom roles field item")
}

func TestRequirementPostgresArchiveRaceSerializesChildWrites(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h, _, _ := newPGReqHarness(t, pool, ctx)
	notes := NewPGNoteStore(pool)

	cases := []struct {
		name       string
		needsNote  bool
		childWrite func(reqID, noteID string) (NoteRecord, *Error)
	}{
		{
			name: "create_note",
			childWrite: func(reqID, _ string) (NoteRecord, *Error) {
				return notes.Create(ctx, NoteRecord{
					Scope:         h.proj1Scope(),
					RequirementID: reqID,
					Kind:          NoteKindComment,
					Body:          "child write during archive",
				}, h.memberA, time.Now().UTC())
			},
		},
		{
			name:      "update_note",
			needsNote: true,
			childWrite: func(_, noteID string) (NoteRecord, *Error) {
				return notes.Update(ctx, h.tenantA, noteID, 1, "updated during archive", nil, h.memberA, time.Now().UTC())
			},
		},
		{
			name:      "archive_note",
			needsNote: true,
			childWrite: func(_, noteID string) (NoteRecord, *Error) {
				return notes.Archive(ctx, h.tenantA, noteID, 1, h.adminA, time.Now().UTC())
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			created := h.createRequirement(t, h.memberA, map[string]any{
				"scope": h.proj1Scope(),
				"type":  "workflow",
				"title": "PG archive race " + tc.name,
			})
			reqID := created["id"].(string)
			noteID := ""
			if tc.needsNote {
				note, noteErr := notes.Create(ctx, NoteRecord{
					Scope:         h.proj1Scope(),
					RequirementID: reqID,
					Kind:          NoteKindComment,
					Body:          "before archive race",
				}, h.memberA, time.Now().UTC())
				if noteErr != nil {
					t.Fatalf("create race note: %+v", noteErr)
				}
				noteID = note.ID
			}

			// Hold the requirement row lock in an uncommitted archive transaction,
			// then start a child write. The child write must wait for the archive
			// transaction and then observe the archived parent instead of racing
			// past the guard.
			archiveTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin archive transaction: %v", err)
			}
			defer func() { _ = archiveTx.Rollback(ctx) }()
			var archivePID int32
			if err := archiveTx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&archivePID); err != nil {
				t.Fatalf("read archive backend pid: %v", err)
			}
			if _, err := archiveTx.Exec(ctx, `UPDATE collab.requirement SET archived_at = now(), archived_by = $3::uuid WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID, h.adminA); err != nil {
				t.Fatalf("archive requirement in transaction: %v", err)
			}

			type childResult struct {
				rec NoteRecord
				err *Error
			}
			resultCh := make(chan childResult, 1)
			started := make(chan struct{})
			go func() {
				close(started)
				rec, childErr := tc.childWrite(reqID, noteID)
				resultCh <- childResult{rec: rec, err: childErr}
			}()
			<-started

			for blocked := false; !blocked; {
				select {
				case res := <-resultCh:
					t.Fatalf("child write completed before parent archive committed: rec=%+v err=%+v", res.rec, res.err)
				default:
				}
				var waiting bool
				if err := pool.QueryRow(ctx, `SELECT EXISTS (
					SELECT 1 FROM pg_stat_activity AS a
					WHERE a.datname = current_database() AND $1::int = ANY(pg_blocking_pids(a.pid))
				)`, archivePID).Scan(&waiting); err != nil {
					t.Fatalf("check blocked child write: %v", err)
				}
				if !waiting {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				blocked = true
			}
			if err := archiveTx.Commit(ctx); err != nil {
				t.Fatalf("commit archive transaction: %v", err)
			}
			res := <-resultCh
			requireStoreError(t, res.err, http.StatusUnprocessableEntity, CodeInvalidEdge, "")

			gotNotes, listErr := notes.ListByRequirement(ctx, h.tenantA, reqID, true)
			if listErr != nil {
				t.Fatalf("list notes after race: %+v", listErr)
			}
			if tc.needsNote {
				if len(gotNotes) != 1 || gotNotes[0].ID != noteID || gotNotes[0].Body != "before archive race" || gotNotes[0].Rev != 1 || gotNotes[0].Archived() {
					t.Errorf("note after lost race = %+v", gotNotes)
				}
			} else if len(gotNotes) != 0 {
				t.Errorf("notes created during archive race = %+v", gotNotes)
			}
		})
	}
}
