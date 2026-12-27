package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgHandoverHarness wires the requirement and handover HTTP stacks onto
// PostgreSQL stores while keeping identity, policy and idempotency harness
// behavior deterministic.
type pgHandoverHarness struct {
	*reqHarness
	pgHandover  *PGHandoverStore
	pgReq       *PGRequirementStore
	pgNotes     *PGNoteStore
	pgTemplates *PGTemplateStore
	active      TemplateRecord

	nowBase time.Time
	nowTick int
}

func (h *pgHandoverHarness) now() time.Time {
	h.nowTick++
	return h.nowBase.Add(time.Duration(h.nowTick) * time.Second)
}

func (h *pgHandoverHarness) advance(d time.Duration) {
	h.nowBase = h.nowBase.Add(d)
}

func newPGHandoverHarness(t *testing.T, pool *pgxpool.Pool, ctx context.Context) *pgHandoverHarness {
	t.Helper()
	h := &pgHandoverHarness{
		reqHarness:  &reqHarness{templateHarness: newTemplateHarness(t)},
		pgTemplates: NewPGTemplateStore(pool),
		pgReq:       NewPGRequirementStoreWithTx(pool, pool),
		pgNotes:     NewPGNoteStore(pool),
		pgHandover:  NewPGHandoverStoreWithTx(pool, pool),
		nowBase:     time.Date(2026, 12, 27, 9, 10, 0, 0, time.UTC),
	}
	h.handoverSvc = RegisterHandoverRoutes(h.rt, HandoverDeps{
		Handovers:    h.pgHandover,
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Notes:        h.pgNotes,
	})
	h.reqSvc = RegisterRequirementRoutes(h.rt, RequirementDeps{
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Notes:        h.pgNotes,
		Attachments:  NewPGAttachmentStore(pool),
		Reviews:      NewPGReviewStore(pool),
		Handover:     h.handoverSvc,
	})
	h.reqSvc.Now = h.now
	h.handoverSvc.Now = h.now

	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: h.proj1Scope(), Type: "workflow", Name: "PG handover workflow"}
	rec.ApplyTemplateConfig(requirementWorkflowConfig())
	created, err := h.pgTemplates.Create(ctx, rec, h.adminA, seedTime)
	if err != nil {
		t.Fatalf("seed PG handover template create: %+v", err)
	}
	active, err := h.pgTemplates.UpdateState(ctx, h.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, seedTime.Add(time.Second))
	if err != nil {
		t.Fatalf("seed PG handover template activate: %+v", err)
	}
	h.active = active
	return h
}

func pgEventRows(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, requirementID string) []HandoverEvent {
	t.Helper()
	store := NewPGHandoverStore(pool)
	events, err := store.ListEvents(ctx, tenantID, "requirement:"+requirementID)
	if err != nil {
		t.Fatalf("list persisted handover events: %+v", err)
	}
	return events
}

func pgNoticeCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, userID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND user_id = $2::uuid`, tenantID, userID).Scan(&count); err != nil {
		t.Fatalf("count notices: %v", err)
	}
	return count
}

func pgOutboxCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, eventID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = 'webhook' AND status = 'pending'`, tenantID, eventID).Scan(&count); err != nil {
		t.Fatalf("count outbox rows: %v", err)
	}
	return count
}

func requirePGError(t *testing.T, err *Error, status int, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error status=%d code=%s, got nil", status, code)
	}
	if err.Status != status || err.Code != code {
		t.Fatalf("error = status %d code %q message %q, want status %d code %q", err.Status, err.Code, err.Message, status, code)
	}
}

func TestHandoverPostgresHTTPIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGHandoverHarness(t, pool, ctx)
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}
	id, rev := h.createApprovedRequirement(t, h.memberA, "PG handover lifecycle", roles)

	// approved -> closed is handover-gated: it creates and persists the handover,
	// locks the requirement, and leaves state/title untouched until all accept.
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"closed","comment":"hand off via PG","receivers":[{"kind":"user","id":"`+h.memberA+`"},{"kind":"user","id":"`+h.leadA+`"}],"values":{"title":"Closed via PG handover"}}`, rev)
	locked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	hid, _ := locked["handover_id"].(string)
	if !ValidUUID(hid) || locked["state"] != "approved" || locked["handover_locked"] != true || locked["rev"] != float64(4) {
		t.Fatalf("locked requirement response = %#v", locked)
	}
	if locked["title"] != "PG handover lifecycle" {
		t.Fatalf("candidate title applied before acceptance: %#v", locked["title"])
	}

	var (
		dbState, dbTitle, dbLock string
		dbRev                    int64
	)
	if err := pool.QueryRow(ctx, `SELECT state, rev, title, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id).Scan(&dbState, &dbRev, &dbTitle, &dbLock); err != nil {
		t.Fatalf("query locked requirement row: %v", err)
	}
	if dbState != "approved" || dbRev != 4 || dbTitle != "PG handover lifecycle" || dbLock != hid {
		t.Errorf("persisted locked requirement = state:%s rev:%d title:%q lock:%s", dbState, dbRev, dbTitle, dbLock)
	}
	var (
		dbHStatus, dbFrom, dbTo, dbCandidate, dbComment string
		dbHRev                                          int64
	)
	if err := pool.QueryRow(ctx, `SELECT status, rev, from_state, to_state, candidate_json::text, comment FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&dbHStatus, &dbHRev, &dbFrom, &dbTo, &dbCandidate, &dbComment); err != nil {
		t.Fatalf("query handover row: %v", err)
	}
	if dbHStatus != HandoverStatusPending || dbHRev != 1 || dbFrom != "approved" || dbTo != "closed" || dbComment != "hand off via PG" {
		t.Errorf("persisted handover = status:%s rev:%d from:%s to:%s comment:%q", dbHStatus, dbHRev, dbFrom, dbTo, dbComment)
	}
	if !strings.Contains(dbCandidate, "Closed via PG handover") || !strings.Contains(dbCandidate, h.memberA) {
		t.Errorf("persisted candidate_json = %s", dbCandidate)
	}
	var recipientRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND decision = 'pending'`, h.tenantA, hid).Scan(&recipientRows); err != nil {
		t.Fatalf("count pending recipients: %v", err)
	}
	if recipientRows != 2 {
		t.Errorf("pending recipient rows = %d, want 2", recipientRows)
	}

	// In-flight lock blocks direct edits, transitions and archive; a second
	// handover on the same subject is rejected at the HTTP and store boundaries.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Locked edit"}`, "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"reviewing"}`, "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "4")
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	dup := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "duplicate")
	assertError(t, dup, http.StatusConflict, CodeHandoverLocked)

	// List views read persisted rows.
	if items := handoverList(t, h.reqHarness, h.leadA, h.proj1Scope(), "view=pending"); len(items) != 1 || items[0]["id"] != hid {
		t.Errorf("PG pending handover list = %#v", items)
	}
	if items := handoverList(t, h.reqHarness, h.leadA, h.proj1Scope(), "view=initiated"); len(items) != 0 {
		t.Errorf("PG receiver initiated list = %#v", items)
	}
	if items := handoverList(t, h.reqHarness, h.memberA, h.proj1Scope(), "view=initiated"); len(items) != 1 || items[0]["id"] != hid {
		t.Errorf("PG initiator initiated list = %#v", items)
	}

	// First accept persists partially_accepted and keeps the requirement locked.
	rec = h.decideHandover(t, h.memberA, hid, "accept", "looks good", "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != HandoverStatusPartiallyAccepted || partial["action"] != HandoverActionAccept || partial["rev"] != float64(2) {
		t.Fatalf("partial accept response = %#v", partial)
	}
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&dbHStatus, &dbHRev); err != nil {
		t.Fatalf("query handover after partial: %v", err)
	}
	if dbHStatus != HandoverStatusPartiallyAccepted || dbHRev != 2 {
		t.Errorf("handover after partial = status:%s rev:%d", dbHStatus, dbHRev)
	}
	var memDecision, memReason string
	var memDecidedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT decision, reason, decided_at FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND kind = 'user' AND id_ref = $3::uuid`, h.tenantA, hid, h.memberA).Scan(&memDecision, &memReason, &memDecidedAt); err != nil {
		t.Fatalf("query accepted recipient: %v", err)
	}
	if memDecision != HandoverRecipientAccepted || memReason != "looks good" || memDecidedAt == nil {
		t.Errorf("persisted accepted recipient = decision:%s reason:%q decided_at:%v", memDecision, memReason, memDecidedAt)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after partial: %v", err)
	}
	if dbState != "approved" || dbRev != 4 || dbLock != hid {
		t.Errorf("requirement after partial = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}

	// Last accept atomically closes the requirement, applies candidate fields,
	// writes the transition note, and persists terminal handover state.
	rec = h.decideHandover(t, h.leadA, hid, "accept", "received", "2")
	accepted := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if accepted["status"] != HandoverStatusAccepted || accepted["action"] != HandoverActionAccept || accepted["rev"] != float64(3) {
		t.Fatalf("accepted response = %#v", accepted)
	}
	if remaining, _ := accepted["remaining_receivers"].([]any); len(remaining) != 0 {
		t.Errorf("accepted remaining receivers = %#v", remaining)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev, title, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id).Scan(&dbState, &dbRev, &dbTitle, &dbLock); err != nil {
		t.Fatalf("query requirement after acceptance: %v", err)
	}
	if dbState != "closed" || dbRev != 5 || dbTitle != "Closed via PG handover" || dbLock != "" {
		t.Errorf("requirement after acceptance = state:%s rev:%d title:%q lock:%s", dbState, dbRev, dbTitle, dbLock)
	}
	var acceptedAt, closedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT status, rev, accepted_at, closed_at FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&dbHStatus, &dbHRev, &acceptedAt, &closedAt); err != nil {
		t.Fatalf("query accepted handover: %v", err)
	}
	if dbHStatus != HandoverStatusAccepted || dbHRev != 3 || acceptedAt == nil || closedAt == nil {
		t.Errorf("accepted handover = status:%s rev:%d accepted_at:%v closed_at:%v", dbHStatus, dbHRev, acceptedAt, closedAt)
	}
	var noteKind, noteBody string
	var noteCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid AND kind = $3::text`, h.tenantA, id, NoteKindTransition).Scan(&noteCount); err != nil {
		t.Fatalf("count transition notes: %v", err)
	}
	if noteCount != 2 {
		t.Errorf("transition note count = %d, want 2", noteCount)
	}
	if err := pool.QueryRow(ctx, `SELECT kind, body FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid AND kind = $3::text ORDER BY created_at DESC, id DESC LIMIT 1`, h.tenantA, id, NoteKindTransition).Scan(&noteKind, &noteBody); err != nil {
		t.Fatalf("query transition note: %v", err)
	}
	if noteKind != NoteKindTransition || noteBody != "hand off via PG" {
		t.Errorf("transition note = kind:%s body:%q", noteKind, noteBody)
	}

	// Persisted events, outbox rows, notices, and audit records cover every step.
	events := pgEventRows(t, pool, ctx, h.tenantA, id)
	if len(events) != 3 {
		t.Fatalf("persisted events = %d, want 3: %#v", len(events), events)
	}
	wantTypes := []string{"handover.created", "handover.partially_accepted", "handover.accepted"}
	for i, want := range wantTypes {
		if events[i].Type != want || events[i].Seq != int64(i+1) {
			t.Errorf("event[%d] = type:%s seq:%d, want %s seq %d", i, events[i].Type, events[i].Seq, want, i+1)
		}
		if events[i].Stream != "requirement:"+id || events[i].Source != "demand" || events[i].Scope.TenantID != h.tenantA {
			t.Errorf("event[%d] envelope = %#v", i, events[i])
		}
		if got := pgOutboxCount(t, pool, ctx, h.tenantA, events[i].ID); got != 1 {
			t.Errorf("outbox rows for event %s = %d, want 1", events[i].ID, got)
		}
	}
	acceptedEvent := events[2]
	if acceptedEvent.Payload["status"] != HandoverStatusAccepted || acceptedEvent.Payload["source_version"] != float64(5) {
		t.Errorf("accepted event payload = %#v", acceptedEvent.Payload)
	}
	receivers, _ := acceptedEvent.Payload["receivers"].([]any)
	if len(receivers) != 2 {
		t.Errorf("accepted event receivers = %#v", acceptedEvent.Payload["receivers"])
	}
	if proof, present := acceptedEvent.Payload["proof"]; !present || proof != nil {
		t.Errorf("accepted event proof = %#v present=%v", proof, present)
	}
	if got := pgNoticeCount(t, pool, ctx, h.tenantA, h.memberA); got != 3 {
		t.Errorf("memberA notices = %d, want 3", got)
	}
	if got := pgNoticeCount(t, pool, ctx, h.tenantA, h.leadA); got != 2 {
		t.Errorf("leadA notices = %d, want 2", got)
	}

	var createAudits, acceptAudits int
	var lastAcceptMeta map[string]any
	for _, a := range h.audit.Records() {
		if a.TargetType != "handover" || a.TargetID != hid {
			continue
		}
		switch a.Action {
		case "handover.create":
			createAudits++
		case "handover.accept":
			acceptAudits++
			lastAcceptMeta = a.Metadata
		}
	}
	if createAudits != 1 || acceptAudits != 2 {
		t.Errorf("handover audits = create:%d accept:%d", createAudits, acceptAudits)
	}
	if lastAcceptMeta["status"] != HandoverStatusAccepted || lastAcceptMeta["subject_id"] != id ||
		lastAcceptMeta["source_state"] != "approved" || lastAcceptMeta["to_state"] != "closed" ||
		lastAcceptMeta["scope_kind"] != "project" || lastAcceptMeta["handover_id"] != hid {
		t.Errorf("last accept audit metadata = %#v", lastAcceptMeta)
	}

	// Terminal detail remains readable and lists expose the closed status.
	detailBody := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/handovers/"+hid, h.memberA, "", nil), http.StatusOK)
	detail := requirementData(t, detailBody)
	if detail["status"] != HandoverStatusAccepted || detail["rev"] != float64(3) {
		t.Errorf("accepted detail = %#v", detail)
	}
	if items := handoverList(t, h.reqHarness, h.leadA, h.proj1Scope(), "view=pending"); len(items) != 0 {
		t.Errorf("pending list after acceptance = %#v", items)
	}
	if items := handoverList(t, h.reqHarness, h.memberA, h.proj1Scope(), "view=initiated&status=accepted"); len(items) != 1 || items[0]["id"] != hid {
		t.Errorf("initiated accepted list = %#v", items)
	}
}

func TestHandoverPostgresRejectRevokeRemindIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGHandoverHarness(t, pool, ctx)
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}

	// Reject preserves the source state, invalidates pending recipients, keeps
	// accepted decisions, and allows a fresh handover after lock release.
	id1, _ := h.createApprovedRequirement(t, h.memberA, "PG reject cycle", roles)
	rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id1, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "reject cycle")
	hid1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid1, "accept", "ok", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.decideHandover(t, h.leadA, hid1, "reject", "missing evidence", "2")
	rejected := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rejected["status"] != HandoverStatusRejected || rejected["close_reason"] != "missing evidence" || rejected["rev"] != float64(3) {
		t.Fatalf("rejected response = %#v", rejected)
	}
	var (
		dbState, dbLock string
		dbRev           int64
	)
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id1).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after reject: %v", err)
	}
	if dbState != "approved" || dbRev != 5 || dbLock != "" {
		t.Errorf("requirement after reject = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}
	var (
		dbHStatus, dbCloseReason string
		acceptedAt               *time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT status, close_reason, accepted_at FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid1).Scan(&dbHStatus, &dbCloseReason, &acceptedAt); err != nil {
		t.Fatalf("query rejected handover: %v", err)
	}
	if dbHStatus != HandoverStatusRejected || dbCloseReason != "missing evidence" || acceptedAt != nil {
		t.Errorf("rejected handover = status:%s reason:%q accepted_at:%v", dbHStatus, dbCloseReason, acceptedAt)
	}
	var (
		memberDecision, leadDecision string
		leadDecidedAt                *time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT decision FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND id_ref = $3::uuid`, h.tenantA, hid1, h.memberA).Scan(&memberDecision); err != nil {
		t.Fatalf("query accepted recipient after reject: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT decision, reason, decided_at FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND id_ref = $3::uuid`, h.tenantA, hid1, h.leadA).Scan(&leadDecision, &dbCloseReason, &leadDecidedAt); err != nil {
		t.Fatalf("query rejecting recipient: %v", err)
	}
	if memberDecision != HandoverRecipientAccepted || leadDecision != HandoverRecipientRejected || dbCloseReason != "missing evidence" || leadDecidedAt == nil {
		t.Errorf("recipient decisions after reject = member:%s lead:%s reason:%q decided:%v", memberDecision, leadDecision, dbCloseReason, leadDecidedAt)
	}
	// Pending invalidation is exercised through the revoke path below; reject
	// event and outbox rows are persisted.
	events1 := pgEventRows(t, pool, ctx, h.tenantA, id1)
	if len(events1) != 3 || events1[2].Type != "handover.rejected" || events1[2].Seq != 3 {
		t.Fatalf("reject events = %#v", events1)
	}
	if got := pgOutboxCount(t, pool, ctx, h.tenantA, events1[2].ID); got != 1 {
		t.Errorf("reject outbox count = %d, want 1", got)
	}
	// A fresh handover can be created and accepted end-to-end after rejection.
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id1, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "second attempt")
	hid1b := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid1b, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.decideHandover(t, h.leadA, hid1b, "accept", "", "2")
	decodeSuccess(t, rec, http.StatusOK)
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id1).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after re-handover: %v", err)
	}
	if dbState != "closed" || dbLock != "" || dbRev != 7 {
		t.Errorf("requirement after re-handover = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}

	// Revoke preserves accepted decisions, invalidates pending ones, releases the
	// lock, and leaves the requirement in its source state.
	id2, _ := h.createApprovedRequirement(t, h.memberA, "PG revoke cycle", roles)
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id2, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "revoke cycle")
	hid2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid2, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.decideHandover(t, h.memberA, hid2, "revoke", "scope changed", "2")
	revoked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if revoked["status"] != HandoverStatusRevoked || revoked["close_reason"] != "scope changed" || revoked["rev"] != float64(3) {
		t.Fatalf("revoked response = %#v", revoked)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id2).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after revoke: %v", err)
	}
	if dbState != "approved" || dbRev != 5 || dbLock != "" {
		t.Errorf("requirement after revoke = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}
	if err := pool.QueryRow(ctx, `SELECT decision FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND id_ref = $3::uuid`, h.tenantA, hid2, h.memberA).Scan(&memberDecision); err != nil {
		t.Fatalf("query accepted recipient after revoke: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT decision, decided_at FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND id_ref = $3::uuid`, h.tenantA, hid2, h.leadA).Scan(&leadDecision, &leadDecidedAt); err != nil {
		t.Fatalf("query invalidated recipient: %v", err)
	}
	if memberDecision != HandoverRecipientAccepted || leadDecision != HandoverRecipientInvalidated || leadDecidedAt != nil {
		t.Errorf("recipient decisions after revoke = member:%s lead:%s decided:%v", memberDecision, leadDecision, leadDecidedAt)
	}
	events2 := pgEventRows(t, pool, ctx, h.tenantA, id2)
	if len(events2) != 3 || events2[2].Type != "handover.revoked" || events2[2].Seq != 3 {
		t.Fatalf("revoke events = %#v", events2)
	}
	if got := pgOutboxCount(t, pool, ctx, h.tenantA, events2[2].ID); got != 1 {
		t.Errorf("revoke outbox count = %d, want 1", got)
	}

	// Remind is initiator-only, rate-limited, notifies pending users, and keeps
	// the handover active and the requirement locked.
	id3, _ := h.createApprovedRequirement(t, h.memberA, "PG remind cycle", roles)
	rec = h.createHandoverViaHTTP(t, h.adminA, h.proj1Scope(), id3, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "remind cycle")
	hid3 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	noticesBefore := pgNoticeCount(t, pool, ctx, h.tenantA, h.memberA) + pgNoticeCount(t, pool, ctx, h.tenantA, h.leadA)
	var notesBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, id3).Scan(&notesBefore); err != nil {
		t.Fatalf("count notes before remind: %v", err)
	}
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "", "1")
	reminded := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reminded["status"] != HandoverStatusPending || reminded["rev"] != float64(2) || reminded["remind_count"] != float64(1) {
		t.Fatalf("first remind response = %#v", reminded)
	}
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "", "2")
	assertError(t, rec, http.StatusTooManyRequests, CodeRateLimit)
	h.advance(2 * HandoverRemindCooldown)
	rec = h.decideHandover(t, h.adminA, hid3, "remind", "", "2")
	reminded = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reminded["status"] != HandoverStatusPending || reminded["rev"] != float64(3) || reminded["remind_count"] != float64(2) {
		t.Fatalf("second remind response = %#v", reminded)
	}
	var (
		remindCount  int
		lastReminded *time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT status, remind_count, last_reminded_at FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid3).Scan(&dbHStatus, &remindCount, &lastReminded); err != nil {
		t.Fatalf("query reminded handover: %v", err)
	}
	if dbHStatus != HandoverStatusPending || remindCount != 2 || lastReminded == nil {
		t.Errorf("reminded handover = status:%s count:%d last:%v", dbHStatus, remindCount, lastReminded)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id3).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after remind: %v", err)
	}
	if dbState != "approved" || dbRev != 4 || dbLock != hid3 {
		t.Errorf("requirement after remind = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}
	events3 := pgEventRows(t, pool, ctx, h.tenantA, id3)
	if len(events3) != 3 || events3[1].Type != "handover.reminded" || events3[2].Type != "handover.reminded" {
		t.Fatalf("remind events = %#v", events3)
	}
	if events3[1].Payload["remind_count"] != float64(1) || events3[2].Payload["remind_count"] != float64(2) {
		t.Errorf("remind event payloads = %#v / %#v", events3[1].Payload, events3[2].Payload)
	}
	if got, want := pgNoticeCount(t, pool, ctx, h.tenantA, h.memberA)+pgNoticeCount(t, pool, ctx, h.tenantA, h.leadA), noticesBefore+4; got != want {
		t.Errorf("notices after two reminds = %d, want %d", got, want)
	}
	var remindAudits int
	for _, a := range h.audit.Records() {
		if a.Action == "handover.remind" && a.TargetID == hid3 {
			remindAudits++
		}
	}
	if remindAudits != 2 {
		t.Errorf("remind audits = %d, want 2", remindAudits)
	}
	var noteCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, id3).Scan(&noteCount); err != nil {
		t.Fatalf("count notes after remind: %v", err)
	}
	if noteCount != notesBefore {
		t.Errorf("notes after remind = %d, want %d", noteCount, notesBefore)
	}
}

func TestHandoverPostgresConcurrencyIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGHandoverHarness(t, pool, ctx)
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}

	// Two concurrent creates on the same subject and revision: exactly one wins
	// the requirement lock and persists; the other is rejected as locked.
	id, _ := h.createApprovedRequirement(t, h.memberA, "PG concurrent create", roles)
	current, getErr := h.pgReq.GetByID(ctx, id)
	if getErr != nil {
		t.Fatalf("load requirement for concurrent create: %+v", getErr)
	}
	newCreate := func() HandoverRecord {
		return HandoverRecord{
			Scope:       current.Scope,
			SubjectKind: "requirement",
			SubjectID:   current.ID,
			FromState:   current.State,
			ToState:     "closed",
			Comment:     "concurrent create",
			Candidate: HandoverCandidate{
				Title: current.Title, Owner: current.Owner, Priority: current.Priority, Values: cloneValues(current.Values),
			},
			SubjectRev: current.Rev,
			Recipients: []HandoverRecipientRecord{{Kind: "user", IDRef: h.memberA}},
		}
	}
	type createOutcome struct {
		res HandoverCreateResult
		err *Error
	}
	createStart := make(chan struct{})
	createResults := make(chan createOutcome, 2)
	var createWG sync.WaitGroup
	for i := 0; i < 2; i++ {
		createWG.Add(1)
		go func() {
			defer createWG.Done()
			<-createStart
			res, err := h.pgHandover.Create(ctx, newCreate(), "user", h.memberA, time.Now().UTC())
			createResults <- createOutcome{res: res, err: err}
		}()
	}
	close(createStart)
	createWG.Wait()
	close(createResults)
	var winner HandoverCreateResult
	createSuccess, createLocked := 0, 0
	for out := range createResults {
		if out.err == nil {
			createSuccess++
			winner = out.res
			continue
		}
		if out.err.Status == http.StatusConflict && (out.err.Code == CodeHandoverLocked || out.err.Code == CodeRevConflict) {
			createLocked++
			continue
		}
		t.Fatalf("unexpected concurrent create error: %+v", out.err)
	}
	if createSuccess != 1 || createLocked != 1 {
		t.Fatalf("concurrent create outcomes = success:%d locked:%d", createSuccess, createLocked)
	}
	var hCount, rCount, eCount, oCount int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM collab.handover WHERE tenant_id = $1::uuid AND subject_id = $2::uuid),
		(SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $3::uuid),
		(SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $4::text),
		(SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid)`,
		h.tenantA, id, winner.Record.ID, "requirement:"+id).Scan(&hCount, &rCount, &eCount, &oCount); err != nil {
		t.Fatalf("count concurrent create rows: %v", err)
	}
	if hCount != 1 || rCount != 1 || eCount != 1 || oCount != 1 {
		t.Errorf("concurrent create rows = handover:%d recipient:%d event:%d outbox:%d", hCount, rCount, eCount, oCount)
	}
	var dbLock string
	var dbRev int64
	if err := pool.QueryRow(ctx, `SELECT rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id).Scan(&dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after concurrent create: %v", err)
	}
	if dbLock != winner.Record.ID || dbRev != current.Rev+1 {
		t.Errorf("requirement after concurrent create = rev:%d lock:%s winner:%s", dbRev, dbLock, winner.Record.ID)
	}

	// Final acceptance is atomic: an injected note failure rolls back the
	// requirement update, handover transition, recipient decision, and event.
	id2, _ := h.createApprovedRequirement(t, h.memberA, "PG atomic final accept", roles)
	rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id2, "closed",
		[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "atomic final accept")
	hid2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.decideHandover(t, h.memberA, hid2, "accept", "", "1")
	decodeSuccess(t, rec, http.StatusOK)

	var notesBase int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, id2).Scan(&notesBase); err != nil {
		t.Fatalf("count notes before failed final accept: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION collab.test_fail_handover_note() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'injected handover note failure';
END $$`); err != nil {
		t.Fatalf("create handover failure trigger function: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_fail_handover_note ON collab.note`)
		_, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS collab.test_fail_handover_note()`)
	})
	if _, err := pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail_handover_note ON collab.note`); err != nil {
		t.Fatalf("drop stale handover failure trigger: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TRIGGER test_fail_handover_note
		BEFORE INSERT ON collab.note
		FOR EACH ROW WHEN (NEW.requirement_id = '`+id2+`'::uuid)
		EXECUTE FUNCTION collab.test_fail_handover_note()`); err != nil {
		t.Fatalf("create handover failure trigger: %v", err)
	}
	rec = h.decideHandover(t, h.leadA, hid2, "accept", "", "2")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	var (
		dbState, dbHStatus string
		dbHRev             int64
	)
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id2).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after failed final accept: %v", err)
	}
	if dbState != "approved" || dbRev != 4 || dbLock != hid2 {
		t.Errorf("requirement after failed final accept = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid2).Scan(&dbHStatus, &dbHRev); err != nil {
		t.Fatalf("query handover after failed final accept: %v", err)
	}
	if dbHStatus != HandoverStatusPartiallyAccepted || dbHRev != 2 {
		t.Errorf("handover after failed final accept = status:%s rev:%d", dbHStatus, dbHRev)
	}
	var leadDecision string
	if err := pool.QueryRow(ctx, `SELECT decision FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND id_ref = $3::uuid`, h.tenantA, hid2, h.leadA).Scan(&leadDecision); err != nil {
		t.Fatalf("query lead recipient after failed final accept: %v", err)
	}
	if leadDecision != HandoverRecipientPending {
		t.Errorf("lead recipient after failed final accept = %s", leadDecision)
	}
	if events := pgEventRows(t, pool, ctx, h.tenantA, id2); len(events) != 2 {
		t.Errorf("events after failed final accept = %d, want 2", len(events))
	}
	var noteCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, id2).Scan(&noteCount); err != nil {
		t.Fatalf("count notes after failed final accept: %v", err)
	}
	if noteCount != notesBase {
		t.Errorf("notes after failed final accept = %d, want %d", noteCount, notesBase)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail_handover_note ON collab.note`); err != nil {
		t.Fatalf("drop handover failure trigger: %v", err)
	}
	rec = h.decideHandover(t, h.leadA, hid2, "accept", "", "2")
	accepted := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if accepted["status"] != HandoverStatusAccepted || accepted["rev"] != float64(3) {
		t.Fatalf("retried final accept = %#v", accepted)
	}
	if events := pgEventRows(t, pool, ctx, h.tenantA, id2); len(events) != 3 {
		t.Errorf("events after retried final accept = %d, want 3", len(events))
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, id2).Scan(&noteCount); err != nil {
		t.Fatalf("count notes after retried final accept: %v", err)
	}
	if noteCount != notesBase+1 {
		t.Errorf("notes after retried final accept = %d, want %d", noteCount, notesBase+1)
	}

	// Concurrent last accept vs revoke at the same expected revision: row locking
	// lets exactly one commit and the loser gets a revision conflict.
	for round := 0; round < 3; round++ {
		title := "PG accept vs revoke " + string(rune('A'+round))
		rid, _ := h.createApprovedRequirement(t, h.memberA, title, roles)
		rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), rid, "closed",
			[]Receiver{{Kind: "user", ID: h.memberA}, {Kind: "user", ID: h.leadA}}, "accept vs revoke")
		hid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
		rec = h.decideHandover(t, h.memberA, hid, "accept", "", "1")
		decodeSuccess(t, rec, http.StatusOK)
		var roundNotesBase int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, rid).Scan(&roundNotesBase); err != nil {
			t.Fatalf("round %d count baseline notes: %v", round, err)
		}

		now := h.now()
		type decideOutcome struct {
			action string
			res    HandoverDecisionResult
			err    *Error
		}
		start := make(chan struct{})
		outcomes := make(chan decideOutcome, 2)
		var wg sync.WaitGroup
		inputs := []HandoverDecisionInput{
			{TenantID: h.tenantA, HandoverID: hid, ExpectedRev: 2, Action: HandoverActionAccept, ActorKind: "user", ActorID: h.leadA, Now: now},
			{TenantID: h.tenantA, HandoverID: hid, ExpectedRev: 2, Action: HandoverActionRevoke, ActorKind: "user", ActorID: h.memberA, Reason: "concurrent revoke", Now: now},
		}
		for _, in := range inputs {
			wg.Add(1)
			go func(input HandoverDecisionInput) {
				defer wg.Done()
				<-start
				res, err := h.pgHandover.Decide(ctx, input)
				outcomes <- decideOutcome{action: input.Action, res: res, err: err}
			}(in)
		}
		close(start)
		wg.Wait()
		close(outcomes)
		var winnerAction string
		successes, conflicts := 0, 0
		for out := range outcomes {
			if out.err == nil {
				successes++
				winnerAction = out.action
				continue
			}
			if out.err.Status == http.StatusConflict && out.err.Code == CodeRevConflict {
				conflicts++
				continue
			}
			t.Fatalf("round %d unexpected decide error for %s: %+v", round, out.action, out.err)
		}
		if successes != 1 || conflicts != 1 {
			t.Fatalf("round %d outcomes = success:%d conflict:%d", round, successes, conflicts)
		}
		if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&dbHStatus, &dbHRev); err != nil {
			t.Fatalf("round %d query handover: %v", round, err)
		}
		if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, rid).Scan(&dbState, &dbRev, &dbLock); err != nil {
			t.Fatalf("round %d query requirement: %v", round, err)
		}
		if events := pgEventRows(t, pool, ctx, h.tenantA, rid); len(events) != 3 {
			t.Errorf("round %d events = %d, want 3", round, len(events))
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id IN (SELECT id FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text)`, h.tenantA, "requirement:"+rid).Scan(&oCount); err != nil {
			t.Fatalf("round %d count outbox: %v", round, err)
		}
		if oCount != 3 {
			t.Errorf("round %d outbox rows = %d, want 3", round, oCount)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, h.tenantA, rid).Scan(&noteCount); err != nil {
			t.Fatalf("round %d count notes: %v", round, err)
		}
		switch winnerAction {
		case HandoverActionAccept:
			if dbHStatus != HandoverStatusAccepted || dbHRev != 3 || dbState != "closed" || dbRev != 5 || dbLock != "" || noteCount != roundNotesBase+1 {
				t.Errorf("round %d accept winner = handover:%s/%d requirement:%s/%d lock:%q notes:%d", round, dbHStatus, dbHRev, dbState, dbRev, dbLock, noteCount)
			}
		case HandoverActionRevoke:
			if dbHStatus != HandoverStatusRevoked || dbHRev != 3 || dbState != "approved" || dbRev != 5 || dbLock != "" || noteCount != roundNotesBase {
				t.Errorf("round %d revoke winner = handover:%s/%d requirement:%s/%d lock:%q notes:%d", round, dbHStatus, dbHRev, dbState, dbRev, dbLock, noteCount)
			}
		default:
			t.Fatalf("round %d unknown winner action %q", round, winnerAction)
		}
	}
}

func seedPGActiveHandoverTemplate(t *testing.T, ctx context.Context, h *pgHandoverHarness, scope Scope, typ, name string, cfg TemplateConfig, base time.Time) TemplateRecord {
	t.Helper()
	rec := TemplateRecord{Scope: scope, Type: typ, Name: name}
	rec.ApplyTemplateConfig(cfg)
	created, err := h.pgTemplates.Create(ctx, rec, h.adminA, base)
	if err != nil {
		t.Fatalf("seed PG template create: %+v", err)
	}
	active, err := h.pgTemplates.UpdateState(ctx, h.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, base.Add(time.Second))
	if err != nil {
		t.Fatalf("seed PG template activate: %+v", err)
	}
	return active
}

func TestHandoverPostgresIdentityKindIsolationIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGHandoverHarness(t, pool, ctx)
	roles := []any{map[string]any{"role": "owner", "users": []string{h.memberA, h.leadA}}}

	pgHandoverRows := func(t *testing.T, subjectID string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.handover WHERE tenant_id = $1::uuid AND subject_id = $2::uuid`, h.tenantA, subjectID).Scan(&n); err != nil {
			t.Fatalf("count handover rows: %v", err)
		}
		return n
	}
	pgTenantCount := func(t *testing.T, query string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("count query %q: %v", query, err)
		}
		return n
	}

	// Receiver scope with a role restriction rejects an agent that shares a
	// user's UUID on both entry points, without persisting any business effect.
	id1, rev1 := h.createApprovedRequirement(t, h.memberA, "PG role scope isolation", roles)
	rec := h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id1, "closed",
		[]Receiver{{Kind: "agent", ID: h.memberA}}, "role spoof")
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
		t.Fatalf("PG role restriction agent error = %+v", e)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id1+"/transition", h.memberA,
		jsonBody(map[string]any{
			"to": "closed", "comment": "role spoof transition",
			"receivers": []Receiver{{Kind: "agent", ID: h.memberA}},
		}), rev1)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "agent receiver") {
		t.Fatalf("PG transition role restriction agent error = %+v", e)
	}
	if n := pgHandoverRows(t, id1); n != 0 {
		t.Fatalf("handover rows after rejected receivers = %d", n)
	}
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid`, h.tenantA); n != 0 {
		t.Fatalf("recipient rows after rejected receivers = %d", n)
	}
	if events := pgEventRows(t, pool, ctx, h.tenantA, id1); len(events) != 0 {
		t.Fatalf("events after rejected receivers = %#v", events)
	}
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA); n != 0 {
		t.Fatalf("outbox rows after rejected receivers = %d", n)
	}
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid`, h.tenantA); n != 0 {
		t.Fatalf("notice rows after rejected receivers = %d", n)
	}
	if n := handoverAuditCount(h.audit.Records()); n != 0 {
		t.Fatalf("handover audits after rejected receivers = %d", n)
	}
	var dbState, dbLock string
	var dbRev int64
	if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id1).Scan(&dbState, &dbRev, &dbLock); err != nil {
		t.Fatalf("query requirement after rejected receivers: %v", err)
	}
	if dbState != "approved" || dbLock != "" || dbRev != 3 {
		t.Errorf("requirement after rejected receivers = state:%s rev:%d lock:%s", dbState, dbRev, dbLock)
	}

	// Legal user receiver via POST succeeds and persists.
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), id1, "closed",
		[]Receiver{{Kind: "user", ID: h.leadA}}, "legal user")
	hid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND kind = 'user' AND id_ref = $3::uuid`, h.tenantA, hid, h.leadA); n != 1 {
		t.Fatalf("legal user recipient rows = %d, want 1", n)
	}

	// A same-UUID agent must not act as the user initiator on any path.
	agentPrincipal := h.addAgentPrincipalForUser(t, h.memberA, h.memberA, testUUID(t, 920))
	var (
		hStatus, hClose, reqState, reqLock string
		hRev, hRemindCount                 int
		lastReminded                       *time.Time
	)
	readState := func() (string, int, int, *time.Time, string, string, int64, string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT status, rev, remind_count, last_reminded_at, COALESCE(close_reason, '') FROM collab.handover WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, hid).Scan(&hStatus, &hRev, &hRemindCount, &lastReminded, &hClose); err != nil {
			t.Fatalf("query handover state: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT state, rev, COALESCE(handover_lock_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id1).Scan(&reqState, &dbRev, &reqLock); err != nil {
			t.Fatalf("query requirement state: %v", err)
		}
		return hStatus, hRev, hRemindCount, lastReminded, hClose, reqState, dbRev, reqLock
	}
	eventsBefore := len(pgEventRows(t, pool, ctx, h.tenantA, id1))
	outboxBefore := pgTenantCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA)
	noticesBefore := pgTenantCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid`, h.tenantA)
	auditsBefore := handoverAuditCount(h.audit.Records())
	s0, s1, s2, s3, s4, s5, s6, s7 := readState()

	rec = h.doAsPrincipal(http.MethodGet, APIPrefix+"/handovers?"+h.scopeQuery(h.proj1Scope())+"&view=initiated", "", nil, agentPrincipal)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 0 {
		t.Fatalf("PG agent initiated list = %#v", items)
	}
	if items := handoverList(t, h.reqHarness, h.memberA, h.proj1Scope(), "view=initiated"); len(items) != 1 || items[0]["id"] != hid {
		t.Fatalf("PG user initiated list = %#v", items)
	}
	rec = h.doAsPrincipal(http.MethodGet, APIPrefix+"/handovers/"+hid, "", nil, agentPrincipal)
	detail := decodeSuccess(t, rec, http.StatusOK)
	if actions := handoverActionList(t, detail); hasString(actions, "remind") || hasString(actions, "revoke") {
		t.Fatalf("PG agent allowed_actions = %v", actions)
	}
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide",
		jsonBody(map[string]any{"action": "remind"}), writeHeaders(h.nextKey("pg-spoof-remind"), "1"), agentPrincipal)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide",
		jsonBody(map[string]any{"action": "revoke", "reason": "spoofed"}), writeHeaders(h.nextKey("pg-spoof-revoke"), "1"), agentPrincipal)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	a0, a1, a2, a3, a4, a5, a6, a7 := readState()
	if fmtState(s0, s1, s2, s3, s4) != fmtState(a0, a1, a2, a3, a4) || a5 != s5 || a6 != s6 || a7 != s7 {
		t.Fatalf("PG state changed after spoofed actions: before=%v after=%v",
			[]any{s0, s1, s2, s3, s4, s5, s6, s7}, []any{a0, a1, a2, a3, a4, a5, a6, a7})
	}
	if got := len(pgEventRows(t, pool, ctx, h.tenantA, id1)); got != eventsBefore {
		t.Fatalf("PG events after spoofed actions = %d, want %d", got, eventsBefore)
	}
	if got := pgTenantCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA); got != outboxBefore {
		t.Fatalf("PG outbox after spoofed actions = %d, want %d", got, outboxBefore)
	}
	if got := pgTenantCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid`, h.tenantA); got != noticesBefore {
		t.Fatalf("PG notices after spoofed actions = %d, want %d", got, noticesBefore)
	}
	if got := handoverAuditCount(h.audit.Records()); got != auditsBefore {
		t.Fatalf("PG handover audits after spoofed actions = %d, want %d", got, auditsBefore)
	}

	// The same-type user initiator retains initiated view and actions.
	rec = h.do(http.MethodGet, APIPrefix+"/handovers/"+hid, h.memberA, "", nil)
	userDetail := decodeSuccess(t, rec, http.StatusOK)
	if actions := handoverActionList(t, userDetail); !hasString(actions, "remind") || !hasString(actions, "revoke") {
		t.Fatalf("PG user allowed_actions = %v", actions)
	}
	rec = h.decideHandover(t, h.memberA, hid, "remind", "", "1")
	reminded := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reminded["status"] != HandoverStatusPending || reminded["remind_count"] != float64(1) || reminded["rev"] != float64(2) {
		t.Fatalf("PG user remind response = %#v", reminded)
	}
	rec = h.decideHandover(t, h.memberA, hid, "revoke", "no longer needed", "2")
	revoked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if revoked["status"] != HandoverStatusRevoked || revoked["rev"] != float64(3) {
		t.Fatalf("PG user revoke response = %#v", revoked)
	}
	f0, f1, f2, f3, f4, f5, f6, f7 := readState()
	if f0 != HandoverStatusRevoked || f5 != "approved" || f7 != "" {
		t.Errorf("PG final state = %v", []any{f0, f1, f2, f3, f4, f5, f6, f7})
	}
	events := pgEventRows(t, pool, ctx, h.tenantA, id1)
	if len(events) != 3 || events[0].Type != "handover.created" || events[1].Type != "handover.reminded" || events[2].Type != "handover.revoked" {
		t.Fatalf("PG identity isolation events = %#v", events)
	}
	for _, ev := range events {
		if got := pgOutboxCount(t, pool, ctx, h.tenantA, ev.ID); got != 1 {
			t.Errorf("PG outbox rows for event %s = %d, want 1", ev.ID, got)
		}
	}
	if got := handoverAuditCount(h.audit.Records()); got != auditsBefore+2 {
		t.Errorf("PG handover audits after user actions = %d, want %d", got, auditsBefore+2)
	}
	if got := pgTenantCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid`, h.tenantA); got <= noticesBefore {
		t.Errorf("PG notices after remind = %d, want > %d", got, noticesBefore)
	}

	// Kinds-only scope permits a legal user and a legal agent receiver.
	seedPGActiveHandoverTemplate(t, ctx, h, h.proj2Scope(), "workflow", "PG kinds-only workflow",
		workflowConfigWithReceiverScope(&ReceiverScope{Kinds: []string{"user", "agent"}}), time.Date(2026, 12, 27, 9, 5, 0, 0, time.UTC))
	agentRecipient := testUUID(t, 921)
	id2, _ := h.createApprovedRequirementAt(t, h.memberA, h.proj2Scope(), "workflow", "PG legal agent POST", []any{})
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj2Scope(), id2, "closed",
		[]Receiver{{Kind: "agent", ID: agentRecipient}}, "legal agent POST")
	agentHid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND kind = 'agent' AND id_ref = $3::uuid`, h.tenantA, agentHid, agentRecipient); n != 1 {
		t.Fatalf("PG legal agent recipient rows = %d, want 1", n)
	}
	id3, rev3 := h.createApprovedRequirementAt(t, h.memberA, h.proj2Scope(), "workflow", "PG legal agent transition", []any{})
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id3+"/transition", h.memberA,
		jsonBody(map[string]any{
			"to": "closed", "comment": "legal agent transition",
			"receivers": []Receiver{{Kind: "agent", ID: agentRecipient}},
		}), rev3)
	legalLocked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	legalHid, _ := legalLocked["handover_id"].(string)
	if legalLocked["state"] != "approved" || legalLocked["handover_locked"] != true || !ValidUUID(legalHid) {
		t.Fatalf("PG legal agent transition = %#v", legalLocked)
	}
	if n := pgHandoverRows(t, id3); n != 1 {
		t.Fatalf("PG legal agent transition handover rows = %d, want 1", n)
	}
	if n := pgTenantCount(t, `SELECT count(*) FROM collab.recipient WHERE tenant_id = $1::uuid AND handover_id = $2::uuid AND kind = 'agent' AND id_ref = $3::uuid`, h.tenantA, legalHid, agentRecipient); n != 1 {
		t.Fatalf("PG legal agent transition recipient rows = %d, want 1", n)
	}
}

func fmtState(status string, rev, remindCount int, lastReminded *time.Time, closeReason string) string {
	if lastReminded == nil {
		return fmt.Sprintf("%s/%d/%d/nil/%s", status, rev, remindCount, closeReason)
	}
	return fmt.Sprintf("%s/%d/%d/%s/%s", status, rev, remindCount, lastReminded.UTC().Format(time.RFC3339), closeReason)
}
