package shared

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func validPeopleMeta(t *testing.T) RecordMeta {
	t.Helper()
	tenant := uuid.New()
	scope, err := TenantScope(tenant)
	if err != nil {
		t.Fatalf("TenantScope: %v", err)
	}
	meta, err := NewRecordMeta(tenant, scope, uuid.New(), time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("NewRecordMeta: %v", err)
	}
	return meta
}

func TestPeopleTableNames(t *testing.T) {
	names := PeopleTableNames()
	want := []string{"org", "org_member", "binding", "nomination"}
	if len(names) != len(want) {
		t.Fatalf("PeopleTableNames() = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("PeopleTableNames()[%d] = %q, want %q", i, names[i], want[i])
		}
	}
}

func TestValidBindingMode(t *testing.T) {
	for _, mode := range []string{BindingModePrimary, BindingModeAll, BindingModeAny, BindingModeSequential} {
		if !ValidBindingMode(mode) {
			t.Errorf("ValidBindingMode(%q) = false, want true", mode)
		}
	}
	for _, mode := range []string{"", "PRIMARY", "all ", "majority", "single"} {
		if ValidBindingMode(mode) {
			t.Errorf("ValidBindingMode(%q) = true, want false", mode)
		}
	}
}

func TestOrgValidate(t *testing.T) {
	meta := validPeopleMeta(t)
	valid := Org{RecordMeta: meta, Name: "Platform Team", State: RecordStateActive}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid org rejected: %v", err)
	}
	archived := valid
	archived.State = RecordStateArchived
	if err := archived.Validate(); err != nil {
		t.Fatalf("archived org rejected: %v", err)
	}

	badName := valid
	badName.Name = "   "
	if err := badName.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("blank name err = %v, want ErrInvalidRecord", err)
	}
	tooLong := valid
	tooLong.Name = repeatRune('a', 201)
	if err := tooLong.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("long name err = %v, want ErrInvalidRecord", err)
	}
	badState := valid
	badState.State = "deleted"
	if err := badState.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("bad state err = %v, want ErrInvalidRecord", err)
	}
	badMeta := valid
	badMeta.ID = uuid.Nil
	if err := badMeta.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil id err = %v, want ErrInvalidRecord", err)
	}
}

func TestOrgMemberValidate(t *testing.T) {
	meta := validPeopleMeta(t)
	valid := OrgMember{RecordMeta: meta, OrgID: uuid.New(), UserID: uuid.New(), Role: "tech_manager", Rank: 2, IsPrimary: true}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid member rejected: %v", err)
	}
	negative := valid
	negative.Rank = -1
	if err := negative.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("negative rank err = %v, want ErrInvalidRecord", err)
	}
	noOrg := valid
	noOrg.OrgID = uuid.Nil
	if err := noOrg.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil org err = %v, want ErrInvalidRecord", err)
	}
	noUser := valid
	noUser.UserID = uuid.Nil
	if err := noUser.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil user err = %v, want ErrInvalidRecord", err)
	}
	noRole := valid
	noRole.Role = " "
	if err := noRole.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("blank role err = %v, want ErrInvalidRecord", err)
	}
}

func TestBindingValidate(t *testing.T) {
	meta := validPeopleMeta(t)
	valid := Binding{RecordMeta: meta, OrgID: uuid.New(), Role: "tech_manager", Mode: BindingModeAll, State: RecordStateActive}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid binding rejected: %v", err)
	}
	for _, mode := range []string{BindingModePrimary, BindingModeAny, BindingModeSequential} {
		b := valid
		b.Mode = mode
		if err := b.Validate(); err != nil {
			t.Errorf("mode %q rejected: %v", mode, err)
		}
	}
	badMode := valid
	badMode.Mode = "round_robin"
	if err := badMode.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("bad mode err = %v, want ErrInvalidRecord", err)
	}
	badOrg := valid
	badOrg.OrgID = uuid.Nil
	if err := badOrg.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil org err = %v, want ErrInvalidRecord", err)
	}
	badRole := valid
	badRole.Role = ""
	if err := badRole.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("blank role err = %v, want ErrInvalidRecord", err)
	}
	badState := valid
	badState.State = "deleted"
	if err := badState.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("bad state err = %v, want ErrInvalidRecord", err)
	}
}

func TestNominationValidate(t *testing.T) {
	meta := validPeopleMeta(t)
	valid := Nomination{RecordMeta: meta, ReqID: uuid.New(), Role: "tech_manager", UserID: uuid.New(), State: RecordStateActive}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid nomination rejected: %v", err)
	}
	noReq := valid
	noReq.ReqID = uuid.Nil
	if err := noReq.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil req err = %v, want ErrInvalidRecord", err)
	}
	noUser := valid
	noUser.UserID = uuid.Nil
	if err := noUser.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil user err = %v, want ErrInvalidRecord", err)
	}
	noRole := valid
	noRole.Role = " "
	if err := noRole.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("blank role err = %v, want ErrInvalidRecord", err)
	}
	badState := valid
	badState.State = "deleted"
	if err := badState.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("bad state err = %v, want ErrInvalidRecord", err)
	}
	badPosition := valid
	badPosition.Position = -1
	if err := badPosition.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("negative position err = %v, want ErrInvalidRecord", err)
	}
	archived := valid
	archived.State = RecordStateArchived
	if err := archived.Validate(); err != nil {
		t.Errorf("archived nomination rejected: %v", err)
	}
}

func repeatRune(r rune, n int) string {
	out := make([]rune, n)
	for i := range out {
		out[i] = r
	}
	return string(out)
}
