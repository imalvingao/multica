package collabimport

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestServiceGuardRails(t *testing.T) {
	ids := newFixtureIDs("unit-service")
	in := newTestInputs(t, ids, nil, nil)
	ctx := context.Background()

	svc := NewService(nil)
	if svc.Pool != nil {
		t.Fatalf("NewService(nil) pool should be nil")
	}
	if got := svc.now(); got.Location() != time.UTC {
		t.Fatalf("service clock must be UTC, got %v", got.Location())
	}
	fixed := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return fixed }
	if !svc.now().Equal(fixed) {
		t.Fatalf("service clock override not used")
	}

	if _, err := svc.Cutover(ctx, in, false, false); err == nil || !strings.Contains(err.Error(), "requires closeWrites or switchRead") {
		t.Fatalf("cutover without flags error = %v", err)
	}
	if _, err := svc.Cutover(ctx, in, true, true); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("cutover with both flags error = %v", err)
	}

	for _, tc := range []struct {
		name string
		fn   func() (*Report, error)
	}{
		{"plan", func() (*Report, error) { return svc.Plan(ctx, in) }},
		{"apply", func() (*Report, error) { return svc.Apply(ctx, in) }},
		{"reconcile", func() (*Report, error) { return svc.Reconcile(ctx, in) }},
		{"cutover close", func() (*Report, error) { return svc.Cutover(ctx, in, true, false) }},
		{"cutover switch", func() (*Report, error) { return svc.Cutover(ctx, in, false, true) }},
		{"fallback", func() (*Report, error) { return svc.Fallback(ctx, in) }},
		{"rollback", func() (*Report, error) { return svc.Rollback(ctx, in, RollbackOptions{IsolatedDB: true}) }},
	} {
		rep, err := tc.fn()
		if err != nil {
			t.Fatalf("%s nil pool unexpected error: %v", tc.name, err)
		}
		if rep.Status != StatusBlocked || len(rep.BlockingIssues) == 0 {
			t.Fatalf("%s nil pool status=%q issues=%v", tc.name, rep.Status, rep.BlockingIssues)
		}
	}

	if _, _, err := svc.LoadState(ctx, ids.TenantID, testSource, testBatch); err == nil {
		t.Fatalf("LoadState without pool should fail")
	}

	// Rollback safety assertion is checked before any database access.
	rolled := &Service{}
	rep, err := rolled.Rollback(ctx, in, RollbackOptions{})
	if err != nil {
		t.Fatalf("rollback no pool error: %v", err)
	}
	if rep.Status != StatusBlocked || !strings.Contains(strings.Join(rep.BlockingIssues, "; "), "database pool is required") {
		t.Fatalf("rollback no pool report mismatch: status=%q issues=%v", rep.Status, rep.BlockingIssues)
	}
}
