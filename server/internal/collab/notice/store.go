package notice

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// Store persists notices and their outbox delivery rows. Implementations must
// enforce uniqueness on (tenant, event, user) for notices and on (tenant,
// event, destination) for outbox rows so duplicate events never duplicate
// notices or deliveries.
// NoticeConsumer identifies the notice fan-out consumer in collab.inbox_event.
const NoticeConsumer = "notice"

type Store interface {
	CreateNotice(ctx context.Context, rec NoticeRecord) (NoticeRecord, bool, error)
	GetNotice(ctx context.Context, tenantID, userID, noticeID string) (NoticeRecord, bool, error)
	// UpdateNoticeRead atomically transitions an unread notice at expectedRev
	// to read. It returns the current record and whether this call changed it.
	UpdateNoticeRead(ctx context.Context, tenantID, userID, noticeID string, expectedRev int64, at time.Time, updatedBy string) (NoticeRecord, bool, error)
	ListNotices(ctx context.Context, filter NoticeFilter, afterTime time.Time, afterID string, limit int) ([]NoticeRecord, bool, error)

	// MarkEventConsumed inserts the notice consumer marker for an event. It
	// returns false when the event was already consumed for this consumer.
	MarkEventConsumed(ctx context.Context, tenantID, eventID string, scope collabv1.Scope, createdBy string, at time.Time) (bool, error)
	EnqueueOutbox(ctx context.Context, rec OutboxRecord) (OutboxRecord, bool, error)
	ClaimOutbox(ctx context.Context, filter OutboxClaimFilter, now, leaseUntil time.Time) ([]OutboxRecord, error)
	// CompleteOutbox finishes a leased claim. The update is fenced by lease
	// state, attempt and the non-reusable claim rev returned by ClaimOutbox.
	CompleteOutbox(ctx context.Context, tenantID, outboxID string, attempt int, claimRev int64, status string, nextAt time.Time, lease *time.Time, now time.Time, updatedBy string) error
	GetOutbox(ctx context.Context, tenantID, outboxID string) (OutboxRecord, bool, error)
	// RetryOutbox resets a failed or dead notice outbox row to pending with
	// attempt zero while preserving its original row ID and event ID. Only
	// rows with the notice: destination and no active lease are eligible.
	RetryOutbox(ctx context.Context, tenantID, outboxID string, now time.Time, updatedBy string) (OutboxRecord, bool, error)
	ListOutboxForEvent(ctx context.Context, tenantID, eventID string) ([]OutboxRecord, error)
}

// MemoryStore is a concurrency-safe in-memory Store for tests and local
// integration fixtures.
type MemoryStore struct {
	mu       sync.Mutex
	notices  []NoticeRecord
	outbox   []OutboxRecord
	noticeID map[string]int // tenant\x00event\x00user -> index
	outboxID map[string]int // tenant\x00event\x00destination -> index
	consumed map[string]bool
}

// NewMemoryStore returns an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		noticeID: map[string]int{},
		outboxID: map[string]int{},
		consumed: map[string]bool{},
	}
}

func noticeUniqKey(tenantID, eventID, userID string) string {
	return tenantID + "\x00" + eventID + "\x00" + userID
}

func outboxUniqKey(tenantID, eventID, destination string) string {
	return tenantID + "\x00" + eventID + "\x00" + destination
}

func cloneNotice(rec NoticeRecord) NoticeRecord {
	if rec.ReadAt != nil {
		t := *rec.ReadAt
		rec.ReadAt = &t
	}
	return rec
}

func cloneOutbox(rec OutboxRecord) OutboxRecord {
	if rec.Lease != nil {
		t := *rec.Lease
		rec.Lease = &t
	}
	return rec
}

func (s *MemoryStore) CreateNotice(_ context.Context, rec NoticeRecord) (NoticeRecord, bool, error) {
	if s == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store is required")
	}
	if rec.TenantID == "" || rec.EventID == "" || rec.UserID == "" {
		return NoticeRecord{}, false, fmt.Errorf("notice requires tenant, event and user")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Rev <= 0 {
		rec.Rev = 1
	}
	key := noticeUniqKey(rec.TenantID, rec.EventID, rec.UserID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx, ok := s.noticeID[key]; ok {
		return cloneNotice(s.notices[idx]), false, nil
	}
	if !rec.CreatedAt.IsZero() {
		rec.CreatedAt = rec.CreatedAt.UTC()
	}
	if !rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = rec.UpdatedAt.UTC()
	}
	rec.ReadAt = nil
	s.notices = append(s.notices, cloneNotice(rec))
	s.noticeID[key] = len(s.notices) - 1
	return cloneNotice(rec), true, nil
}

func (s *MemoryStore) GetNotice(_ context.Context, tenantID, userID, noticeID string) (NoticeRecord, bool, error) {
	if s == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.notices {
		if rec.TenantID == tenantID && rec.UserID == userID && rec.ID == noticeID {
			return cloneNotice(rec), true, nil
		}
	}
	return NoticeRecord{}, false, nil
}

func (s *MemoryStore) UpdateNoticeRead(_ context.Context, tenantID, userID, noticeID string, expectedRev int64, at time.Time, updatedBy string) (NoticeRecord, bool, error) {
	if s == nil {
		return NoticeRecord{}, false, fmt.Errorf("notice store is required")
	}
	at = at.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.notices {
		rec := &s.notices[i]
		if rec.TenantID != tenantID || rec.UserID != userID || rec.ID != noticeID {
			continue
		}
		if rec.ReadAt != nil || rec.Rev != expectedRev {
			return cloneNotice(*rec), false, nil
		}
		read := at
		rec.ReadAt = &read
		rec.Rev++
		rec.UpdatedAt = at
		rec.UpdatedBy = updatedBy
		return cloneNotice(*rec), true, nil
	}
	return NoticeRecord{}, false, nil
}

func (s *MemoryStore) ListNotices(_ context.Context, filter NoticeFilter, afterTime time.Time, afterID string, limit int) ([]NoticeRecord, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("notice store is required")
	}
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	all := make([]NoticeRecord, len(s.notices))
	for i, rec := range s.notices {
		all[i] = cloneNotice(rec)
	}
	s.mu.Unlock()
	matched := make([]NoticeRecord, 0, len(all))
	for _, rec := range all {
		if !matchNoticeFilter(rec, filter) {
			continue
		}
		if !noticeBeforeCursor(rec, afterTime, afterID) {
			continue
		}
		matched = append(matched, rec)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].ID > matched[j].ID
	})
	hasMore := len(matched) > limit
	if hasMore {
		matched = matched[:limit]
	}
	return matched, hasMore, nil
}

func matchNoticeFilter(rec NoticeRecord, filter NoticeFilter) bool {
	if filter.TenantID != "" && rec.TenantID != filter.TenantID {
		return false
	}
	if filter.UserID != "" && rec.UserID != filter.UserID {
		return false
	}
	if filter.ID != "" && rec.ID != filter.ID {
		return false
	}
	if filter.State == NoticeStateUnread && rec.ReadAt != nil {
		return false
	}
	if filter.State == NoticeStateRead && rec.ReadAt == nil {
		return false
	}
	if filter.Scope != nil && !scopeContainsNotice(*filter.Scope, rec.Scope) {
		return false
	}
	return true
}

func scopeContainsNotice(outer, inner collabv1.Scope) bool {
	if outer.TenantID == "" || inner.TenantID != outer.TenantID {
		return false
	}
	switch outer.Kind {
	case "tenant":
		return true
	case "workspace":
		return inner.WorkspaceID == outer.WorkspaceID && (inner.Kind == "workspace" || inner.Kind == "project")
	case "project":
		return inner.Kind == "project" && inner.WorkspaceID == outer.WorkspaceID && inner.ProjectID == outer.ProjectID
	default:
		return false
	}
}

func noticeBeforeCursor(rec NoticeRecord, afterTime time.Time, afterID string) bool {
	if afterTime.IsZero() && afterID == "" {
		return true
	}
	if rec.CreatedAt.Before(afterTime) {
		return true
	}
	if rec.CreatedAt.Equal(afterTime) {
		return rec.ID < afterID
	}
	return false
}

func (s *MemoryStore) MarkEventConsumed(_ context.Context, tenantID, eventID string, _ collabv1.Scope, _ string, _ time.Time) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("notice store is required")
	}
	if tenantID == "" || eventID == "" {
		return false, fmt.Errorf("consumed event requires tenant and event")
	}
	key := tenantID + "\x00" + NoticeConsumer + "\x00" + eventID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.consumed == nil {
		s.consumed = map[string]bool{}
	}
	if s.consumed[key] {
		return false, nil
	}
	s.consumed[key] = true
	return true, nil
}

func (s *MemoryStore) EnqueueOutbox(_ context.Context, rec OutboxRecord) (OutboxRecord, bool, error) {
	if s == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store is required")
	}
	if rec.TenantID == "" || rec.EventID == "" || strings.TrimSpace(rec.Destination) == "" {
		return OutboxRecord{}, false, fmt.Errorf("outbox row requires tenant, event and destination")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Rev <= 0 {
		rec.Rev = 1
	}
	if rec.Status == "" {
		rec.Status = OutboxPending
	}
	key := outboxUniqKey(rec.TenantID, rec.EventID, rec.Destination)
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx, ok := s.outboxID[key]; ok {
		return cloneOutbox(s.outbox[idx]), false, nil
	}
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	rec.NextAt = rec.NextAt.UTC()
	rec.Lease = nil
	s.outbox = append(s.outbox, cloneOutbox(rec))
	s.outboxID[key] = len(s.outbox) - 1
	return cloneOutbox(rec), true, nil
}

func (s *MemoryStore) ClaimOutbox(_ context.Context, filter OutboxClaimFilter, now, leaseUntil time.Time) ([]OutboxRecord, error) {
	if s == nil {
		return nil, fmt.Errorf("notice store is required")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	now = now.UTC()
	leaseUntil = leaseUntil.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := make([]int, 0)
	for i, rec := range s.outbox {
		if !strings.HasPrefix(rec.Destination, NoticeDestinationPrefix) {
			continue
		}
		if filter.TenantID != "" && rec.TenantID != filter.TenantID {
			continue
		}
		if filter.EventID != "" && rec.EventID != filter.EventID {
			continue
		}
		claimable := (rec.Status == OutboxPending && !rec.NextAt.After(now)) ||
			(rec.Status == OutboxLeased && rec.Lease != nil && !rec.Lease.After(now))
		if !claimable {
			continue
		}
		candidates = append(candidates, i)
	}
	sort.Slice(candidates, func(a, b int) bool {
		ra, rb := s.outbox[candidates[a]], s.outbox[candidates[b]]
		if !ra.NextAt.Equal(rb.NextAt) {
			return ra.NextAt.Before(rb.NextAt)
		}
		return ra.ID < rb.ID
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	out := make([]OutboxRecord, 0, len(candidates))
	for _, idx := range candidates {
		rec := &s.outbox[idx]
		lease := leaseUntil
		rec.Status = OutboxLeased
		rec.Lease = &lease
		rec.Attempt++
		rec.Rev++
		rec.UpdatedAt = now
		out = append(out, cloneOutbox(*rec))
	}
	return out, nil
}

func (s *MemoryStore) CompleteOutbox(_ context.Context, tenantID, outboxID string, attempt int, claimRev int64, status string, nextAt time.Time, lease *time.Time, now time.Time, updatedBy string) error {
	if s == nil {
		return fmt.Errorf("notice store is required")
	}
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.outbox {
		rec := &s.outbox[i]
		if rec.TenantID != tenantID || rec.ID != outboxID {
			continue
		}
		if !strings.HasPrefix(rec.Destination, NoticeDestinationPrefix) {
			return fmt.Errorf("outbox row %s is not a notice destination", outboxID)
		}
		if rec.Status != OutboxLeased || rec.Lease == nil {
			return fmt.Errorf("outbox row %s is not leased", outboxID)
		}
		if rec.Attempt != attempt || rec.Rev != claimRev {
			return fmt.Errorf("outbox row %s claim version changed (attempt %d/%d, rev %d/%d)", outboxID, attempt, rec.Attempt, claimRev, rec.Rev)
		}
		rec.Status = status
		rec.NextAt = nextAt.UTC()
		if lease == nil {
			rec.Lease = nil
		} else {
			t := lease.UTC()
			rec.Lease = &t
		}
		rec.UpdatedAt = now
		rec.UpdatedBy = updatedBy
		rec.Rev++
		return nil
	}
	return fmt.Errorf("outbox row %s not found", outboxID)
}

func (s *MemoryStore) GetOutbox(_ context.Context, tenantID, outboxID string) (OutboxRecord, bool, error) {
	if s == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.outbox {
		if rec.TenantID == tenantID && rec.ID == outboxID {
			return cloneOutbox(rec), true, nil
		}
	}
	return OutboxRecord{}, false, nil
}

func (s *MemoryStore) RetryOutbox(_ context.Context, tenantID, outboxID string, now time.Time, updatedBy string) (OutboxRecord, bool, error) {
	if s == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store is required")
	}
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.outbox {
		rec := &s.outbox[i]
		if rec.TenantID != tenantID || rec.ID != outboxID {
			continue
		}
		if !strings.HasPrefix(rec.Destination, NoticeDestinationPrefix) {
			return cloneOutbox(*rec), false, nil
		}
		if (rec.Status != OutboxFailed && rec.Status != OutboxDead) || rec.Lease != nil {
			return cloneOutbox(*rec), false, nil
		}
		rec.Status = OutboxPending
		rec.Attempt = 0
		rec.Lease = nil
		rec.NextAt = now
		rec.UpdatedAt = now
		rec.UpdatedBy = updatedBy
		rec.Rev++
		return cloneOutbox(*rec), true, nil
	}
	return OutboxRecord{}, false, nil
}

func (s *MemoryStore) ListOutboxForEvent(_ context.Context, tenantID, eventID string) ([]OutboxRecord, error) {
	if s == nil {
		return nil, fmt.Errorf("notice store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OutboxRecord, 0)
	for _, rec := range s.outbox {
		if rec.TenantID == tenantID && rec.EventID == eventID {
			out = append(out, cloneOutbox(rec))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
