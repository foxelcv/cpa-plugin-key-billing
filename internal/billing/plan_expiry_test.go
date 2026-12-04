package billing

import (
	"testing"
	"time"
)

func TestPlanExpiryStopsServingAndStaysEditable(t *testing.T) {
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	expires := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	store := newStore(t)
	store.now = func() time.Time { return now }
	store.ReplaceAll(func(state *State) { state.Keys["a"] = &KeyState{} })

	plan, err := store.CreatePlanWithBindings(Plan{ID: "p", Name: "10天-到期1214", ExpiresAt: expires, StopOnExpiry: true,
		Windows: []QuotaWindow{{Name: "额度", Amount: 5, PeriodSeconds: 86400}}}, []string{"a"})
	if err != nil || !plan.ExpiresAt.Equal(expires) || !plan.StopOnExpiry {
		t.Fatalf("CreatePlanWithBindings = %+v, %v", plan, err)
	}
	if decision := store.Authorize("a", now); !decision.Allowed || decision.Expired || !decision.ExpiresAt.Equal(expires) {
		t.Fatalf("before expiry = %+v", decision)
	}
	after := expires.Add(time.Second)
	if decision := store.Authorize("a", after); decision.Allowed || !decision.Expired {
		t.Fatalf("after expiry = %+v", decision)
	}

	off := false
	if _, err = store.UpdatePlanWithBindings(PlanPatch{ID: "p", StopOnExpiry: &off}, nil); err != nil {
		t.Fatal(err)
	}
	if decision := store.Authorize("a", after); !decision.Allowed || decision.Expired || !decision.ExpiresAt.Equal(expires) {
		t.Fatalf("switch off = %+v", decision)
	}
	on := true
	if _, err = store.UpdatePlanWithBindings(PlanPatch{ID: "p", StopOnExpiry: &on}, nil); err != nil {
		t.Fatal(err)
	}
	if store.Authorize("a", after).Allowed {
		t.Fatal("switch back on did not stop serving")
	}
	later := expires.AddDate(0, 0, 30).Format(time.RFC3339)
	if _, err = store.UpdatePlanWithBindings(PlanPatch{ID: "p", ExpiresAt: &later}, nil); err != nil {
		t.Fatal(err)
	}
	if !store.Authorize("a", after).Allowed {
		t.Fatal("extending the expiry did not resume serving")
	}
	cleared := ""
	if _, err = store.UpdatePlanWithBindings(PlanPatch{ID: "p", ExpiresAt: &cleared}, nil); err != nil {
		t.Fatal(err)
	}
	if decision := store.Authorize("a", expires.AddDate(1, 0, 0)); !decision.Allowed || !decision.ExpiresAt.IsZero() {
		t.Fatalf("cleared expiry = %+v", decision)
	}
	bad := "tomorrow"
	if _, err = store.UpdatePlanWithBindings(PlanPatch{ID: "p", ExpiresAt: &bad}, nil); err == nil {
		t.Fatal("invalid expiry was accepted")
	}
}
