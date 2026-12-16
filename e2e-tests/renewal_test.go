package e2e_test

import (
	"context"
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"testing"
	"time"
)

// These tests verify the renewal loop end to end: at a period boundary the
// balance is refilled per the budget's renewal semantics and the admission
// flags the old balance had driven to deny are recomputed from the new
// state.
//
// The budgets use a short period duration with a back-dated anchor so the
// first boundary is already due — the tests never wait for a period to
// elapse. The renewal itself is observed, not triggered: each test reads
// the loop's liveness signal from /health after its setup is complete,
// waits for the next sweep to run, and then asserts the renewed Redis
// state. This exercises the real loop (ticker, claim, refill, flag
// recompute) with no test-only endpoints. The wait is bounded by the
// configured sweep interval, which /health reports, so a deployment with a
// shorter interval gets proportionally faster tests.
//
// The next boundary is far enough out that exactly one renewal runs during
// the test — a recurring short period would re-renew with an empty previous
// period and lift a deduct_overage deny (overage is forgiven after one
// period, by design).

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

func TestRenewal_ReconcileRebuildsAfterRedisLoss(t *testing.T) {
	// The repair path: Redis loses a budget's derived state (flush,
	// failover) — absent keys would read as "no budget applies", i.e.
	// unlimited. The reconcile loop rebuilds the balance and flags from
	// the ledger.
	rf := harness.NewRenewalFixture(t, "renewal-reconcile", "drain", 300, nil, false)

	// Cost 600 charged in the current period: balance -300, flag deny.
	rf.IngestAt(t, "evt-renewal-reconcile-001", time.Now().UTC(), 200)
	rf.ExpectBalance(t, -300)
	rf.ExpectFlag(t, "deny")

	// Simulate the loss: drop the derived state, leave the ledger intact.
	deleted, err := rf.Client.Del(context.Background(), rf.BalanceKey, rf.FlagKey()).Result()
	if err != nil || deleted != 2 {
		t.Fatalf("drop derived state: deleted=%d err=%v", deleted, err)
	}

	harness.WaitForReconcile(t, harness.GetRenewalHealth(t).LastReconcileAt)
	rf.ExpectBalance(t, -300) // rebuilt: opening 300 - current spend 600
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
