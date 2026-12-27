package shared

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

var fixedTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

const timeSecond = time.Second

func timeZero() time.Time {
	return time.Time{}
}

func laterTime() time.Time {
	return fixedTime.Add(time.Minute)
}

func mustValidMeta(t *testing.T) RecordMeta {
	t.Helper()
	scope, err := ProjectScope(uuid.New(), uuid.New(), uuid.New())
	if err != nil {
		t.Fatalf("ProjectScope() error = %v", err)
	}
	meta, err := NewRecordMeta(scope.TenantID, scope, uuid.New(), fixedTime)
	if err != nil {
		t.Fatalf("NewRecordMeta() error = %v", err)
	}
	return meta
}

func mustTenantScope(t *testing.T, tenant uuid.UUID) Scope {
	t.Helper()
	scope, err := TenantScope(tenant)
	if err != nil {
		t.Fatalf("TenantScope() error = %v", err)
	}
	return scope
}

func TestV01TableNames(t *testing.T) {
	names := V01TableNames()
	want := []string{"policy", "request_key", "import_map", "event", "outbox", "inbox_event", "projection", "relation", "notice"}
	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d", len(names), len(want))
	}
	seen := map[string]bool{}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q", i, name, want[i])
		}
		if seen[name] {
			t.Errorf("duplicate table name %q", name)
		}
		seen[name] = true
	}
}

func TestValidV01Models(t *testing.T) {
	meta := mustValidMeta(t)
	eventID := uuid.New()
	otherID := uuid.New()

	models := []struct {
		name   string
		record interface{ Validate() error }
	}{
		{"policy allow", Policy{RecordMeta: meta, Action: "read", SubjectKind: "user", SubjectID: uuid.New(), Effect: EffectAllow}},
		{"policy deny", Policy{RecordMeta: meta, Action: "write", SubjectKind: "agent", SubjectID: uuid.New(), Effect: EffectDeny}},
		{"request_key", RequestKey{RecordMeta: meta, Actor: uuid.New(), Key: "req-1", Hash: "sha256:abc", Result: json.RawMessage(`{"ok":true}`)}},
		{"import_map", ImportMap{RecordMeta: meta, Source: "legacy", OldID: "old-1", NewID: uuid.New(), Batch: "b1"}},
		{"event", Event{RecordMeta: meta, Stream: "requirement", Seq: 1, Type: "created", Actor: json.RawMessage(`{"kind":"agent","id":"` + uuid.NewString() + `"}`), Source: "api", Refs: json.RawMessage(`{"requirement_id":"` + uuid.NewString() + `"}`), At: laterTime(), Payload: json.RawMessage(`{"x":1}`)}},
		{"outbox pending", Outbox{RecordMeta: meta, EventID: eventID, Destination: "webhook", Attempt: 0, NextAt: laterTime(), Status: OutboxStatusPending}},
		{"outbox leased", Outbox{RecordMeta: meta, EventID: eventID, Destination: "webhook", Attempt: 2, NextAt: laterTime(), Lease: timePtr(laterTime()), Status: OutboxStatusLeased}},
		{"inbox_event", InboxEvent{RecordMeta: meta, Consumer: "proj", EventID: eventID}},
		{"projection", Projection{RecordMeta: meta, Source: "stream:1", IDRef: otherID, LastSeq: 0, Data: json.RawMessage(`{}`)}},
		{"relation closed", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime, ValidTo: timePtr(laterTime())}},
		{"relation open", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime}},
		{"notice unread", Notice{RecordMeta: meta, EventID: eventID, UserID: uuid.New()}},
		{"notice read", Notice{RecordMeta: meta, EventID: eventID, UserID: uuid.New(), ReadAt: timePtr(laterTime())}},
	}
	for _, tt := range models {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.record.Validate(); err != nil {
				t.Errorf("Validate() error = %v", err)
			}
		})
	}
}

func timePtr(value time.Time) *time.Time {
	return &value
}

func TestV01ModelsRejectInvalidRows(t *testing.T) {
	meta := mustValidMeta(t)
	eventID := uuid.New()
	validJSON := json.RawMessage(`{}`)

	tests := []struct {
		name   string
		record interface{ Validate() error }
	}{
		{"policy missing action", Policy{RecordMeta: meta, Action: " ", SubjectKind: "user", SubjectID: uuid.New(), Effect: EffectAllow}},
		{"policy missing subject kind", Policy{RecordMeta: meta, Action: "read", SubjectKind: "", SubjectID: uuid.New(), Effect: EffectAllow}},
		{"policy nil subject id", Policy{RecordMeta: meta, Action: "read", SubjectKind: "user", SubjectID: uuid.Nil, Effect: EffectAllow}},
		{"policy invalid effect", Policy{RecordMeta: meta, Action: "read", SubjectKind: "user", SubjectID: uuid.New(), Effect: "grant"}},
		{"policy inherits meta validation", Policy{RecordMeta: RecordMeta{}, Action: "read", SubjectKind: "user", SubjectID: uuid.New(), Effect: EffectAllow}},

		{"request_key nil actor", RequestKey{RecordMeta: meta, Actor: uuid.Nil, Key: "k", Hash: "h", Result: validJSON}},
		{"request_key empty key", RequestKey{RecordMeta: meta, Actor: uuid.New(), Key: " ", Hash: "h", Result: validJSON}},
		{"request_key empty hash", RequestKey{RecordMeta: meta, Actor: uuid.New(), Key: "k", Hash: "", Result: validJSON}},
		{"request_key invalid result json", RequestKey{RecordMeta: meta, Actor: uuid.New(), Key: "k", Hash: "h", Result: json.RawMessage(`{`)}},
		{"request_key empty result", RequestKey{RecordMeta: meta, Actor: uuid.New(), Key: "k", Hash: "h"}},

		{"import_map missing source", ImportMap{RecordMeta: meta, Source: "", OldID: "old", NewID: uuid.New(), Batch: "b"}},
		{"import_map missing old id", ImportMap{RecordMeta: meta, Source: "src", OldID: " ", NewID: uuid.New(), Batch: "b"}},
		{"import_map missing batch", ImportMap{RecordMeta: meta, Source: "src", OldID: "old", NewID: uuid.New(), Batch: ""}},
		{"import_map nil new id", ImportMap{RecordMeta: meta, Source: "src", OldID: "old", NewID: uuid.Nil, Batch: "b"}},

		{"event missing stream", Event{RecordMeta: meta, Stream: "", Seq: 1, Type: "t", Actor: validJSON, Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event missing type", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: " ", Actor: validJSON, Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event missing source", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: validJSON, Source: "", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event zero seq", Event{RecordMeta: meta, Stream: "st", Seq: 0, Type: "t", Actor: validJSON, Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event negative seq", Event{RecordMeta: meta, Stream: "st", Seq: -1, Type: "t", Actor: validJSON, Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event actor not object", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: json.RawMessage(`[]`), Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event actor invalid json", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: json.RawMessage(`{`), Source: "s", Refs: validJSON, At: laterTime(), Payload: validJSON}},
		{"event refs invalid json", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: validJSON, Source: "s", Refs: json.RawMessage(`[`), At: laterTime(), Payload: validJSON}},
		{"event payload empty", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: validJSON, Source: "s", Refs: validJSON, At: laterTime()}},
		{"event zero at", Event{RecordMeta: meta, Stream: "st", Seq: 1, Type: "t", Actor: validJSON, Source: "s", Refs: validJSON, Payload: validJSON}},

		{"outbox nil event", Outbox{RecordMeta: meta, EventID: uuid.Nil, Destination: "webhook", Attempt: 0, NextAt: laterTime(), Status: OutboxStatusPending}},
		{"outbox empty destination", Outbox{RecordMeta: meta, EventID: eventID, Destination: " ", Attempt: 0, NextAt: laterTime(), Status: OutboxStatusPending}},
		{"outbox negative attempt", Outbox{RecordMeta: meta, EventID: eventID, Destination: "webhook", Attempt: -1, NextAt: laterTime(), Status: OutboxStatusPending}},
		{"outbox zero next_at", Outbox{RecordMeta: meta, EventID: eventID, Destination: "webhook", Attempt: 0, Status: OutboxStatusPending}},
		{"outbox unknown status", Outbox{RecordMeta: meta, EventID: eventID, Destination: "webhook", Attempt: 0, NextAt: laterTime(), Status: "queued"}},

		{"inbox empty consumer", InboxEvent{RecordMeta: meta, Consumer: " ", EventID: eventID}},
		{"inbox nil event", InboxEvent{RecordMeta: meta, Consumer: "proj", EventID: uuid.Nil}},

		{"projection empty source", Projection{RecordMeta: meta, Source: "", IDRef: uuid.New(), LastSeq: 0, Data: validJSON}},
		{"projection nil id_ref", Projection{RecordMeta: meta, Source: "s", IDRef: uuid.Nil, LastSeq: 0, Data: validJSON}},
		{"projection negative last_seq", Projection{RecordMeta: meta, Source: "s", IDRef: uuid.New(), LastSeq: -1, Data: validJSON}},
		{"projection invalid data", Projection{RecordMeta: meta, Source: "s", IDRef: uuid.New(), LastSeq: 0, Data: json.RawMessage(`{"a":`)}},

		{"relation missing src kind", Relation{RecordMeta: meta, SrcKind: "", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime}},
		{"relation missing dst kind", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: " ", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime}},
		{"relation missing kind", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "", ValidFrom: fixedTime}},
		{"relation nil src id", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.Nil, DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime}},
		{"relation nil dst id", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.Nil, Kind: "has", ValidFrom: fixedTime}},
		{"relation zero valid_from", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has"}},
		{"relation valid_to equals valid_from", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime, ValidTo: timePtr(fixedTime)}},
		{"relation valid_to before valid_from", Relation{RecordMeta: meta, SrcKind: "requirement", SrcID: uuid.New(), DstKind: "baseline", DstID: uuid.New(), Kind: "has", ValidFrom: fixedTime, ValidTo: timePtr(fixedTime.Add(-timeSecond))}},

		{"notice nil event", Notice{RecordMeta: meta, EventID: uuid.Nil, UserID: uuid.New()}},
		{"notice nil user", Notice{RecordMeta: meta, EventID: eventID, UserID: uuid.Nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.record.Validate(); !errors.Is(err, ErrInvalidRecord) {
				t.Errorf("Validate() error = %v, want ErrInvalidRecord", err)
			}
		})
	}
}
