package e2e_test

import (
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"
)

// Cross-language e2e: the admission flags the Go service writes to Redis are
// read back through the metering-admission Rust crate — the same crate
// Praxis embeds — via its admission-check CLI harness. Each test drives the
// service through the API exactly like admission_test.go, then asserts the
// crate's folded decision matches the flags the Go side computed. Any drift
// between the two key computations (resource hash, key shape, state values)
// fails here.
//
// Requires cargo in PATH; the suite skips these tests otherwise.

func TestAdmissionCrate_MatchesServiceFlags(t *testing.T) {
	at := harness.NewAdmissionTest(t, "crate-balance", harness.BudgetSpec{Limit: 1000}) // hard enforcement

	// Cost 300 of 1000: the service writes allow; the crate must read it.
	at.Ingest(t, "evt-crate-001", 100)
	at.ExpectFlag(t, "allow")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "allow")

	// Exhaust the budget: the service writes deny; the crate must read it.
	at.Ingest(t, "evt-crate-002", 400) // cost 1200 → balance -500
	at.ExpectFlag(t, "deny")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "deny")
}

func TestAdmissionCrate_SoftOverage(t *testing.T) {
	at := harness.NewAdmissionTest(t, "crate-soft", harness.BudgetSpec{Limit: 100, Overage: map[string]any{}})

	at.Ingest(t, "evt-crate-soft-001", 200) // cost 600 → balance -500
	at.ExpectFlag(t, "over")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "over")
}

func TestAdmissionCrate_MultiBudgetFold(t *testing.T) {
	// A hard and a soft budget both exhaust: the service folds to deny, and
	// the crate's read-time fold must agree — hard deny beats soft over.
	at := harness.NewAdmissionTest(t, "crate-fold",
		harness.BudgetSpec{Limit: 100},
		harness.BudgetSpec{Limit: 100, Overage: map[string]any{}},
	)

	at.Ingest(t, "evt-crate-fold-001", 400) // cost 1200: both balances -1100
	at.ExpectFlag(t, "deny")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "deny")
}

func TestAdmissionCrate_UserFlagBeatsTenantFlag(t *testing.T) {
	// Alice has a small user-level budget under a large harness.Tenant budget. Her
	// user flag is deny while the harness.Tenant flag is allow: the crate must fold
	// her user deny over the harness.Tenant allow, while Bob (no user flag) falls
	// through to the harness.Tenant allow.
	at := harness.NewAdmissionTest(t, "crate-specificity", harness.BudgetSpec{Limit: 10000})

	resp := harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            "crate-specificity-alice",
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

	at.Ingest(t, "evt-crate-spec-001", 200) // cost 600: alice -500, harness.Tenant 9400
	at.ExpectFlagFor(t, "user", "alice", "deny")
	at.ExpectFlagFor(t, "tenant", harness.Tenant, "allow")

	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "deny")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "bob"}, "allow")
}

func TestAdmissionCrate_GroupFold(t *testing.T) {
	// A group-subject policy exhausts for engineering. Alice (member) folds
	// the group deny across her identity objects; Bob (non-member) has no
	// flags at all — the crate's no-budget case, allowed.
	at := harness.NewAdmissionTestForSubjects(t, "crate-group",
		[]map[string]string{{"kind": "group", "name": "engineering"}},
		harness.BudgetSpec{Limit: 100},
	)

	at.IngestAs(t, "evt-crate-grp-001", map[string]any{
		"user": "alice", "groups": []string{"engineering"}, "tenant": harness.Tenant,
	}, 200) // cost 600 → balance -500
	at.ExpectFlagFor(t, "group", "engineering", "deny")

	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice", Groups: []string{"engineering", "data-science"}}, "deny")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "bob", Groups: []string{"data-science"}}, "allow")
}

func TestAdmissionCrate_GroupQualifiedByOrganization(t *testing.T) {
	// With an organization on the identity the service writes the group flag
	// as "{org}/{name}"; the crate must build the same key. A group whose
	// literal name contains "/" is escaped, so it reads a different key.
	at := harness.NewAdmissionTestForSubjects(t, "crate-group-org",
		[]map[string]string{{"kind": "group", "name": "engineering"}},
		harness.BudgetSpec{Limit: 100},
	)

	at.IngestAs(t, "evt-crate-group-org-001", map[string]any{
		"user": "alice", "groups": []string{"engineering"},
		"organization": "research", "tenant": harness.Tenant,
	}, 200) // cost 600 → balance -500

	at.ExpectFlagForOrg(t, "group", "engineering", "research", "deny")
	harness.ExpectCrate(t, at, harness.CrateIdentity{
		User: "alice", Groups: []string{"engineering"}, Organization: "research",
	}, "deny")

	// The same group name without the organization is a different key and has
	// no flag; so does a literal "research/engineering" group name.
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice", Groups: []string{"engineering"}}, "allow")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice", Groups: []string{"research/engineering"}}, "allow")
}

func TestAdmissionCrate_OrganizationFlag(t *testing.T) {
	// The organization key segment is the full "organization" spelling; the
	// crate must build the same key.
	at := harness.NewAdmissionTestForSubjects(t, "crate-org",
		[]map[string]string{{"kind": "organization", "name": "research"}},
		harness.BudgetSpec{Limit: 100},
	)

	at.IngestAs(t, "evt-crate-org-001", map[string]any{
		"user": "alice", "organization": "research", "tenant": harness.Tenant,
	}, 200) // cost 600 → balance -500
	at.ExpectFlagFor(t, "organization", "research", "deny")

	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice", Organization: "research"}, "deny")
}

func TestAdmissionCrate_NoFlagsIsAllowed(t *testing.T) {
	// No policy matches this identity at all: no flags exist for the
	// resource, and the crate must treat that as allowed (the service's
	// no-budget fail-open design).
	at := harness.NewAdmissionTestForSubjects(t, "crate-nomatch",
		[]map[string]string{{"kind": "user", "name": "carol"}},
		harness.BudgetSpec{Limit: 100},
	)

	at.Ingest(t, "evt-crate-nm-001", 100)
	at.ExpectFlagAbsent(t, "user", "alice")
	harness.ExpectCrate(t, at, harness.CrateIdentity{User: "alice"}, "allow")
}
