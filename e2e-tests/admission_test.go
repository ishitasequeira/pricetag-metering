package e2e_test

import (
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/internal/admission"
)

// These tests verify the data-plane state the Metering Service derives from
// ingested events: the Redis balance counters and the admission flags. They
// run against the same stack as the rest of the e2e suite (service on
// METERING_SERVICE_URL, Redis on METERING_REDIS_URL).

func TestAdmission_BalanceAndFlags(t *testing.T) {
	at := harness.NewAdmissionTest(t, "admission-balance", harness.BudgetSpec{Limit: 1000}) // hard enforcement

	// One event, cost 300: balance 1000-300=700, still allowed.
	at.Ingest(t, "evt-adm-001", 100)
	at.ExpectBalance(t, 0, 700)
	at.ExpectFlag(t, "allow")

	// Redelivering the same event must not charge twice.
	at.Ingest(t, "evt-adm-001", 100)
	at.ExpectBalance(t, 0, 700)

	// An event that exhausts the budget: balance 700-1200=-500, hard deny.
	at.Ingest(t, "evt-adm-002", 400)
	at.ExpectBalance(t, 0, -500)
	at.ExpectFlag(t, "deny")

	// Redelivery while in overage must not deepen it.
	at.Ingest(t, "evt-adm-002", 400)
	at.ExpectBalance(t, 0, -500)

	// Topping up the budget raises the ceiling going forward: the 1500
	// already spent this period still counts, so the balance becomes
	// 5000-1500=3500 — and the deny flag lifts immediately, without
	// waiting for the next accounted event.
	resp := harness.DoRequest(t, "PUT", "/api/v1/budgets/"+at.BudgetIDs[0], map[string]any{
		"name":            "admission-balance-budget-0",
		"limit":           5000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	harness.RequireStatus(t, resp, http.StatusOK)

	at.ExpectBalance(t, 0, 5000-1500)
	at.ExpectFlag(t, "allow")

	at.Ingest(t, "evt-adm-003", 10)
	at.ExpectBalance(t, 0, 5000-1500-30)
	at.ExpectFlag(t, "allow")
}

func TestAdmission_SoftOverage(t *testing.T) {
	at := harness.NewAdmissionTest(t, "admission-soft", harness.BudgetSpec{Limit: 100, Overage: map[string]any{}})

	// Cost 600 against a 100 budget: balance -500, soft overage, not deny.
	at.Ingest(t, "evt-soft-001", 200)
	at.ExpectBalance(t, 0, -500)
	at.ExpectFlag(t, "over")
}

func TestAdmission_MultiBudgetFold(t *testing.T) {
	// Two budgets charge the same events through two harness.Tenant-level policies
	// on the same model. Both exhaust; the shared (harness.Tenant, resource) flag
	// must fold to the hard budget's deny, not the soft budget's over.
	at := harness.NewAdmissionTest(t, "admission-fold",
		harness.BudgetSpec{Limit: 100},                            // hard
		harness.BudgetSpec{Limit: 100, Overage: map[string]any{}}, // soft
	)

	// Cost 1200 against two 100-limit budgets: both go to -1100.
	at.Ingest(t, "evt-fold-001", 400)
	at.ExpectBalance(t, 0, -1100)
	at.ExpectBalance(t, 1, -1100)
	at.ExpectFlag(t, "deny")

	// Redelivery must not double-charge either budget.
	at.Ingest(t, "evt-fold-001", 400)
	at.ExpectBalance(t, 0, -1100)
	at.ExpectBalance(t, 1, -1100)
}

func TestAdmission_FoldPartialExhaustion(t *testing.T) {
	// Hard budget healthy, soft budget exhausted: the fold is over.
	// Once the hard budget also exhausts: the fold is deny.
	at := harness.NewAdmissionTest(t, "admission-fold-partial",
		harness.BudgetSpec{Limit: 10000},                          // hard
		harness.BudgetSpec{Limit: 100, Overage: map[string]any{}}, // soft
	)

	// Cost 600: hard 10000-600=9400 (allow), soft 100-600=-500 (over) → over.
	at.Ingest(t, "evt-fp-001", 200)
	at.ExpectBalance(t, 0, 9400)
	at.ExpectBalance(t, 1, -500)
	at.ExpectFlag(t, "over")

	// Cost 12000: hard 9400-12000=-2600 (deny), soft deeper (over) → deny.
	at.Ingest(t, "evt-fp-002", 4000)
	at.ExpectBalance(t, 0, -2600)
	at.ExpectFlag(t, "deny")
}

func TestAdmission_ExactLimitBoundary(t *testing.T) {
	// A charge that lands the balance exactly on zero flips the flag to
	// deny — a zero balance is not positive, so it is treated as exhausted.
	at := harness.NewAdmissionTest(t, "admission-boundary", harness.BudgetSpec{Limit: 300})

	at.Ingest(t, "evt-bnd-001", 100) // cost 300 → balance exactly 0
	at.ExpectBalance(t, 0, 0)
	at.ExpectFlag(t, "deny")

	at.Ingest(t, "evt-bnd-002", 1) // cost 3 → balance -3
	at.ExpectBalance(t, 0, -3)
	at.ExpectFlag(t, "deny")
}

func TestAdmission_ZeroCost(t *testing.T) {
	// A zero-cost event still settles: charge row written, flag computed.
	at := harness.NewAdmissionTest(t, "admission-zerocost", harness.BudgetSpec{Limit: 100})

	at.Ingest(t, "evt-zc-001", 0) // cost 0
	at.ExpectBalance(t, 0, 100)
	at.ExpectFlag(t, "allow")
	harness.ExpectUsageCount(t, "admission-zerocost", 1)
}

func TestAdmission_MostSpecificWins(t *testing.T) {
	// Alice has a direct user policy (small, hard budget) on top of a
	// harness.Tenant-wide policy (large budget). Her user flag is the answer for
	// her; the harness.Tenant flag is written separately for users without one.
	at := harness.NewAdmissionTest(t, "admission-specificity",
		harness.BudgetSpec{Limit: 10000}, // harness.Tenant-level, stays healthy
	)

	// Add a user-level policy with its own small budget on the same model.
	resp := harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            "admission-specificity-alice",
		"limit":           100,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, resp), &budgetCreated)
	aliceBudget := budgetCreated["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": aliceBudget,
		"rate_ref":   at.RateID,
		"subjects":   []map[string]string{{"kind": "user", "name": "alice"}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)

	// Alice's event charges both budgets; her user budget exhausts, so her
	// user flag is deny while the harness.Tenant flag stays allow.
	at.Ingest(t, "evt-spec-001", 200) // cost 600
	aliceKey := admission.BuildBalanceKey(harness.Tenant, aliceBudget)
	if got := harness.RedisGet(t, at.Client, aliceKey); got != "-500" {
		t.Fatalf("alice balance: expected -500, got %s", got)
	}
	at.ExpectBalance(t, 0, 10000-600)
	at.ExpectFlagFor(t, "user", "alice", "deny")
	at.ExpectFlagFor(t, "tenant", harness.Tenant, "allow")

	// Bob has no user policy: no user flag is written for him, and the
	// harness.Tenant flag governs him at read time (crate falls through).
	at.IngestAs(t, "evt-spec-002", map[string]any{"user": "bob", "tenant": harness.Tenant}, 10)
	at.ExpectFlagAbsent(t, "user", "bob")
	at.ExpectFlagFor(t, "tenant", harness.Tenant, "allow")
}

func TestAdmission_GroupSubject(t *testing.T) {
	// A group-subject policy charges members and writes the group flag;
	// non-members are untouched.
	at := harness.NewAdmissionTestForSubjects(t, "admission-group",
		[]map[string]string{{"kind": "group", "name": "engineering"}},
		harness.BudgetSpec{Limit: 100},
	)

	// Alice is in engineering: charged, group flag written.
	at.IngestAs(t, "evt-grp-001", map[string]any{
		"user": "alice", "groups": []string{"engineering"}, "tenant": harness.Tenant,
	}, 200) // cost 600 → balance -500
	at.ExpectBalance(t, 0, -500)
	at.ExpectFlagFor(t, "group", "engineering", "deny")
	at.ExpectFlagAbsent(t, "user", "alice") // no user-level policy exists

	// Bob is in another group: no policy matches, nothing charged.
	at.IngestAs(t, "evt-grp-002", map[string]any{
		"user": "bob", "groups": []string{"data-science"}, "tenant": harness.Tenant,
	}, 200)
	at.ExpectBalance(t, 0, -500) // unchanged
	at.ExpectFlagAbsent(t, "group", "data-science")
	// Both events are in the ledger — one row per CloudEvent — but only
	// alice's charged: bob's row is unmetered (0 BU, no budget group).
	harness.ExpectUsageCount(t, "admission-group", 2)
}

func TestAdmission_OrganizationSubject(t *testing.T) {
	at := harness.NewAdmissionTestForSubjects(t, "admission-org",
		[]map[string]string{{"kind": "organization", "name": "research"}},
		harness.BudgetSpec{Limit: 10000},
	)

	at.IngestAs(t, "evt-org-001", map[string]any{
		"user": "alice", "organization": "research", "tenant": harness.Tenant,
	}, 100) // cost 300
	at.ExpectBalance(t, 0, 9700)
	// The key segment is the full "organization" spelling.
	at.ExpectFlagFor(t, "organization", "research", "allow")

	// An event without an organization does not match the policy.
	at.IngestAs(t, "evt-org-002", map[string]any{"user": "bob", "tenant": harness.Tenant}, 100)
	at.ExpectBalance(t, 0, 9700) // unchanged
}

func TestAdmission_MultiSubjectPolicy(t *testing.T) {
	// One policy subjecting both alice and the engineering group: an event
	// from alice (a member) writes both flags from the same single charge.
	at := harness.NewAdmissionTestForSubjects(t, "admission-multisubject",
		[]map[string]string{
			{"kind": "user", "name": "alice"},
			{"kind": "group", "name": "engineering"},
		},
		harness.BudgetSpec{Limit: 10000},
	)

	at.IngestAs(t, "evt-ms-001", map[string]any{
		"user": "alice", "groups": []string{"engineering"}, "tenant": harness.Tenant,
	}, 100) // cost 300, charged once
	at.ExpectBalance(t, 0, 9700)
	at.ExpectFlagFor(t, "user", "alice", "allow")
	at.ExpectFlagFor(t, "group", "engineering", "allow")
}

func TestAdmission_NoMatchingPolicy(t *testing.T) {
	// The policy subjects carol; alice's event matches nothing. It is
	// still persisted — the ledger is one row per CloudEvent — but meters
	// at nothing: no charges, no flags, no balance change. It surfaces in
	// the empty-budget group: the unmetered-traffic view.
	at := harness.NewAdmissionTestForSubjects(t, "admission-nomatch",
		[]map[string]string{{"kind": "user", "name": "carol"}},
		harness.BudgetSpec{Limit: 100},
	)

	at.Ingest(t, "evt-nm-001", 100)
	at.ExpectBalance(t, 0, 100) // untouched
	at.ExpectFlagAbsent(t, "user", "alice")
	harness.ExpectUsageCount(t, "admission-nomatch", 1)
}

func TestAdmission_RateItemMismatch(t *testing.T) {
	// The policy matches the identity, but its rate has no item for the
	// event's model: no charge, no flags — but the event is persisted
	// (one row per CloudEvent), meters at 0, and surfaces as unmetered.
	at := harness.NewAdmissionTest(t, "admission-ratemismatch", harness.BudgetSpec{Limit: 100})

	otherResource := map[string]string{"model": "admission-ratemismatch-other", "provider": "test"}
	at.IngestEvent(t, "evt-rm-001", map[string]any{"user": "alice", "tenant": harness.Tenant}, otherResource, 100)

	at.ExpectBalance(t, 0, 100) // untouched
	at.ExpectFlagAbsent(t, "tenant", harness.Tenant)
	harness.ExpectUsageCount(t, "admission-ratemismatch-other", 1)
}
