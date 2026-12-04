package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"cpa-key-billing/internal/billing"
)

func TestPlanExpiryRoundTripsAndMigratesFromV30(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database := openDatabase(t, path)
	if _, err := database.db.Exec(`ALTER TABLE plans DROP COLUMN expires_at;
        ALTER TABLE plans DROP COLUMN stop_on_expiry; PRAGMA user_version=30;`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	database = openDatabase(t, path)
	expires := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	state := mustLoad(t, database).State
	state.Plans = []billing.Plan{
		{ID: "p", Name: "10天-到期1214", Currency: billing.USD, ExpiresAt: expires, StopOnExpiry: true,
			Windows: []billing.QuotaWindow{{ID: "w", Name: "额度", Amount: 5, PeriodSeconds: 86400}}},
		{ID: "q", Name: "plain", Currency: billing.USD,
			Windows: []billing.QuotaWindow{{ID: "w", Name: "额度", Amount: 5, PeriodSeconds: 86400}}},
	}
	mustSave(t, database, state, billing.Changes{Plans: true})
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	database = openDatabase(t, path)
	plans := mustLoad(t, database).State.Plans
	if len(plans) != 2 || !plans[0].ExpiresAt.Equal(expires) || !plans[0].StopOnExpiry || !plans[1].ExpiresAt.IsZero() || plans[1].StopOnExpiry {
		t.Fatalf("plans = %+v", plans)
	}
}
