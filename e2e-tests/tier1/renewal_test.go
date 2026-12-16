package tier1

import (
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"testing"
	"time"
)

func TestRenewal_RefillsBalanceAndLiftsDeny(t *testing.T) {
	// A drain budget, exhausted into hard denial in the completed period:
	// the renewal must refill the balance to the limit and lift the deny
	// flag to allow. Without the flag recompute, a hard-denied identity
	// produces no further events and the deny would never lift.
	rf := harness.NewRenewalFixture(t, "renewal-drain", "drain", 300, nil, false)

	// Cost 600 in the completed period against a 300 budget: the period
	// ended at -300 with the flag deny.
	eventTime := time.Now().UTC().Add(-70 * time.Second)
	rf.IngestAt(t, "evt-renewal-drain-001", eventTime, 200)

	harness.WaitForSweep(t, harness.GetRenewalHealth(t).LastSweepAt)
	rf.ExpectBalance(t, 300) // limit, drained
	rf.ExpectFlag(t, "allow")
}

func TestRenewal_CurrentPeriodChargesSurviveRefill(t *testing.T) {
	// Charges accrued in the new period before the renewal processes the
	// boundary must survive the refill: ingest does not wait for the
	// renewal loop, so a plain SET to the opening balance would erase
	// them. The renewed balance is opening (limit) minus what the current
	// period has already spent.
	rf := harness.NewRenewalFixture(t, "renewal-current", "drain", 300, nil, false)

	// Cost 600 charged after the boundary (the current period).
	rf.IngestAt(t, "evt-renewal-current-001", time.Now().UTC(), 200)

	harness.WaitForSweep(t, harness.GetRenewalHealth(t).LastSweepAt)
	rf.ExpectBalance(t, -300) // 300 limit - 600 current-period charges
	rf.ExpectFlag(t, "deny")
}

func TestRenewal_DeductOverageCarriesDebt(t *testing.T) {
	// A deduct_overage budget overspent by 600 in the completed period:
	// the renewal starts the new period at limit - 600 = -300, and the
	// flag must stay deny — the recompute derives it from the renewed
	// (still negative) balance rather than assuming a renewal allows.
	rf := harness.NewRenewalFixture(t, "renewal-deduct", "drain", 300, nil, true)

	// The event is back-dated into the completed period so its cost counts
	// as the previous period's spend. Cost 900: overage 600.
	eventTime := time.Now().UTC().Add(-70 * time.Second)
	rf.IngestAt(t, "evt-renewal-deduct-001", eventTime, 300)

	harness.WaitForSweep(t, harness.GetRenewalHealth(t).LastSweepAt)
	rf.ExpectBalance(t, -300) // 300 - 600 overage
	rf.ExpectFlag(t, "deny")
}

func TestRenewal_RolloverCarriesUnused(t *testing.T) {
	// A rollover budget barely used in the completed period: the renewal
	// carries the unused budget forward, capped by max_carry.
	rf := harness.NewRenewalFixture(t, "renewal-rollover", "rollover", 300, harness.Int64Ptr(100), false)

	// Cost 30 in the completed period: 270 unused, carry capped at 100.
	eventTime := time.Now().UTC().Add(-70 * time.Second)
	rf.IngestAt(t, "evt-renewal-rollover-001", eventTime, 10)

	harness.WaitForSweep(t, harness.GetRenewalHealth(t).LastSweepAt)
	rf.ExpectBalance(t, 400) // 300 limit + 100 carry
	rf.ExpectFlag(t, "allow")
}
