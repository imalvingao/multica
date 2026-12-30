package collabv1

import (
	"strings"
	"time"
)

const (
	HandoverRecipientPending     = "pending"
	HandoverRecipientAccepted    = "accepted"
	HandoverRecipientRejected    = "rejected"
	HandoverRecipientInvalidated = "invalidated"

	// HandoverRemindCooldown bounds how often an initiator may remind pending
	// recipients of the same handover.
	HandoverRemindCooldown = time.Minute

	HandoverViewAll       = "all"
	HandoverViewPending   = "pending"
	HandoverViewInitiated = "initiated"

	maxHandoverReasonBytes = 4000
)

// HandoverSubjectRef identifies the subject object a handover applies to.
type HandoverSubjectRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Receiver is one frozen recipient of a handover (contract shape).
type Receiver struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// HandoverCandidate is the frozen requirement content that is applied
// atomically when every recipient accepts the handover.
type HandoverCandidate struct {
	Title    string         `json:"title"`
	Owner    string         `json:"owner"`
	Priority string         `json:"priority"`
	Values   map[string]any `json:"values"`
}

// HandoverRecipientRecord is one persisted recipient decision row.
type HandoverRecipientRecord struct {
	ID        string
	Kind      string
	IDRef     string
	Decision  string
	Reason    string
	DecidedAt *time.Time
	Position  int
	Rev       int64
	CreatedBy string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// HandoverRecord is the persisted representation of a handover order.
type HandoverRecord struct {
	ID          string
	Scope       Scope
	Rev         int64
	SubjectKind string
	SubjectID   string
	FromState   string
	ToState     string
	Status      string
	Comment     string
	Candidate   HandoverCandidate
	// SubjectRev is the requirement revision observed when the handover was
	// prepared. It is checked under the store lock and never persisted.
	SubjectRev     int64
	CloseReason    string
	CreatedBy      string
	CreatedByKind  string
	UpdatedBy      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	AcceptedAt     *time.Time
	ClosedAt       *time.Time
	RemindCount    int
	LastRemindedAt *time.Time
	Recipients     []HandoverRecipientRecord
}

func handoverActive(status string) bool {
	return status == HandoverStatusPending || status == HandoverStatusPartiallyAccepted
}

func handoverStatusActive(status string) bool { return handoverActive(status) }

func cloneHandoverRecord(rec HandoverRecord) HandoverRecord {
	candidate := rec.Candidate
	candidate.Values = cloneValues(rec.Candidate.Values)
	rec.Candidate = candidate
	if rec.AcceptedAt != nil {
		t := *rec.AcceptedAt
		rec.AcceptedAt = &t
	}
	if rec.ClosedAt != nil {
		t := *rec.ClosedAt
		rec.ClosedAt = &t
	}
	if rec.LastRemindedAt != nil {
		t := *rec.LastRemindedAt
		rec.LastRemindedAt = &t
	}
	recipients := make([]HandoverRecipientRecord, 0, len(rec.Recipients))
	for _, r := range rec.Recipients {
		cp := r
		if r.DecidedAt != nil {
			t := *r.DecidedAt
			cp.DecidedAt = &t
		}
		recipients = append(recipients, cp)
	}
	rec.Recipients = recipients
	return rec
}

func (r HandoverRecord) subject() HandoverSubjectRef {
	return HandoverSubjectRef{Kind: r.SubjectKind, ID: r.SubjectID}
}

func (r HandoverRecord) remainingReceivers() []Receiver {
	out := make([]Receiver, 0, len(r.Recipients))
	for _, rec := range r.Recipients {
		if rec.Decision == HandoverRecipientPending {
			out = append(out, Receiver{Kind: rec.Kind, ID: rec.IDRef})
		}
	}
	return out
}

func (r HandoverRecord) acceptedReceivers() []Receiver {
	out := make([]Receiver, 0, len(r.Recipients))
	for _, rec := range r.Recipients {
		if rec.Decision == HandoverRecipientAccepted {
			out = append(out, Receiver{Kind: rec.Kind, ID: rec.IDRef})
		}
	}
	return out
}

// HandoverView is the API representation of a handover record.
type HandoverView struct {
	ID                 string                  `json:"id"`
	Scope              Scope                   `json:"scope"`
	Rev                int64                   `json:"rev"`
	Subject            HandoverSubjectRef      `json:"subject"`
	SourceState        string                  `json:"source_state"`
	FromState          string                  `json:"from_state"`
	ToState            string                  `json:"to_state"`
	Status             string                  `json:"status"`
	Comment            string                  `json:"comment"`
	RemainingReceivers []Receiver              `json:"remaining_receivers"`
	Receivers          []HandoverRecipientView `json:"receivers"`
	CreatedBy          string                  `json:"created_by"`
	CreatedByKind      string                  `json:"created_by_kind"`
	UpdatedBy          string                  `json:"updated_by"`
	CreatedAt          string                  `json:"created_at"`
	UpdatedAt          string                  `json:"updated_at"`
	AcceptedAt         *string                 `json:"accepted_at,omitempty"`
	ClosedAt           *string                 `json:"closed_at,omitempty"`
	CloseReason        string                  `json:"close_reason,omitempty"`
	RemindCount        int                     `json:"remind_count"`
	LastRemindedAt     *string                 `json:"last_reminded_at,omitempty"`
}

// HandoverRecipientView exposes one frozen recipient and its decision.
type HandoverRecipientView struct {
	Kind      string  `json:"kind"`
	ID        string  `json:"id"`
	Decision  string  `json:"decision"`
	Reason    string  `json:"reason,omitempty"`
	DecidedAt *string `json:"decided_at,omitempty"`
}

// View renders the handover for API responses.
func (r HandoverRecord) View() HandoverView {
	remaining := r.remainingReceivers()
	recipients := make([]HandoverRecipientView, 0, len(r.Recipients))
	for _, rec := range r.Recipients {
		rv := HandoverRecipientView{
			Kind:     rec.Kind,
			ID:       rec.IDRef,
			Decision: rec.Decision,
			Reason:   rec.Reason,
		}
		if rec.DecidedAt != nil {
			ts := formatTime(*rec.DecidedAt)
			rv.DecidedAt = &ts
		}
		recipients = append(recipients, rv)
	}
	view := HandoverView{
		ID:                 r.ID,
		Scope:              r.Scope,
		Rev:                r.Rev,
		Subject:            r.subject(),
		SourceState:        r.FromState,
		FromState:          r.FromState,
		ToState:            r.ToState,
		Status:             r.Status,
		Comment:            r.Comment,
		RemainingReceivers: remaining,
		Receivers:          recipients,
		CreatedBy:          r.CreatedBy,
		CreatedByKind:      r.CreatedByKind,
		UpdatedBy:          r.UpdatedBy,
		CreatedAt:          formatTime(r.CreatedAt),
		UpdatedAt:          formatTime(r.UpdatedAt),
		CloseReason:        r.CloseReason,
		RemindCount:        r.RemindCount,
	}
	if r.AcceptedAt != nil {
		ts := formatTime(*r.AcceptedAt)
		view.AcceptedAt = &ts
	}
	if r.ClosedAt != nil {
		ts := formatTime(*r.ClosedAt)
		view.ClosedAt = &ts
	}
	if r.LastRemindedAt != nil {
		ts := formatTime(*r.LastRemindedAt)
		view.LastRemindedAt = &ts
	}
	return view
}

// HandoverDecisionView is the response payload of a handover decision.
type HandoverDecisionView struct {
	ID                 string                  `json:"id"`
	Scope              Scope                   `json:"scope"`
	Rev                int64                   `json:"rev"`
	Status             string                  `json:"status"`
	SourceState        string                  `json:"source_state"`
	ToState            string                  `json:"to_state"`
	RemainingReceivers []Receiver              `json:"remaining_receivers"`
	Receivers          []HandoverRecipientView `json:"receivers"`
	Action             string                  `json:"action"`
	DecidedBy          string                  `json:"decided_by"`
	DecidedAt          string                  `json:"decided_at"`
	EventID            string                  `json:"event_id"`
	CloseReason        string                  `json:"close_reason,omitempty"`
	RemindCount        int                     `json:"remind_count,omitempty"`
}

// HandoverFilter narrows handover lists.
type HandoverFilter struct {
	View        string
	Statuses    []string
	SubjectKind string
	SubjectID   string
	ActorKind   string
	ActorID     string
	Active      *bool
	IDs         []string
}

func normalizedHandoverActorKind(kind string) string {
	if kind == "" {
		return "user"
	}
	return kind
}

// handoverInitiatorMatches reports whether the actor is the order initiator.
// A user and an agent can share a UUID, so both the kind and ID must match.
func handoverInitiatorMatches(rec HandoverRecord, actorKind, actorID string) bool {
	if actorID == "" || rec.CreatedBy != actorID {
		return false
	}
	return normalizedHandoverActorKind(rec.CreatedByKind) == normalizedHandoverActorKind(actorKind)
}

func handoverMatchesFilter(rec HandoverRecord, filter HandoverFilter) bool {
	if !matchesFilterIDs(filter.IDs, rec.ID) {
		return false
	}
	if len(filter.Statuses) > 0 && !containsString(filter.Statuses, rec.Status) {
		return false
	}
	if filter.SubjectKind != "" && rec.SubjectKind != filter.SubjectKind {
		return false
	}
	if filter.SubjectID != "" && rec.SubjectID != filter.SubjectID {
		return false
	}
	if filter.Active != nil && *filter.Active != handoverActive(rec.Status) {
		return false
	}
	switch filter.View {
	case "", HandoverViewAll:
	case HandoverViewInitiated:
		if !handoverInitiatorMatches(rec, filter.ActorKind, filter.ActorID) {
			return false
		}
	case HandoverViewPending:
		if filter.ActorID == "" || !handoverActive(rec.Status) {
			return false
		}
		found := false
		for _, r := range rec.Recipients {
			if r.Kind == filter.ActorKind && r.IDRef == filter.ActorID && r.Decision == HandoverRecipientPending {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func sortHandoverRecords(records []HandoverRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0; j-- {
			a, b := records[j-1], records[j]
			if a.UpdatedAt.After(b.UpdatedAt) || (a.UpdatedAt.Equal(b.UpdatedAt) && a.ID > b.ID) {
				break
			}
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

// HandoverEvent is one immutable process event emitted for a handover action.
type HandoverEvent struct {
	ID        string
	TenantID  string
	Scope     Scope
	Stream    string
	Seq       int64
	Type      string
	Actor     map[string]any
	Source    string
	Refs      map[string]any
	Payload   map[string]any
	At        time.Time
	CreatedBy string
}

// HandoverNotice is one in-app notice row created from a handover event.
type HandoverNotice struct {
	ID        string
	TenantID  string
	Scope     Scope
	EventID   string
	UserID    string
	ReadAt    *time.Time
	CreatedAt time.Time
}

func receiverList(receivers []Receiver) []Receiver {
	out := make([]Receiver, 0, len(receivers))
	for _, receiver := range receivers {
		out = append(out, Receiver{Kind: strings.TrimSpace(receiver.Kind), ID: strings.TrimSpace(receiver.ID)})
	}
	return out
}

func receiverPayload(receivers []Receiver) []map[string]any {
	out := make([]map[string]any, 0, len(receivers))
	for _, receiver := range receivers {
		out = append(out, map[string]any{"kind": receiver.Kind, "id": receiver.ID})
	}
	return out
}
