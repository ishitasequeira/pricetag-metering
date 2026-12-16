package tier2

import (
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

// missingID is a well-formed UUID that no resource in the stack carries.
const missingID = "00000000-0000-0000-0000-000000000000"

// Deletes must be honest about absence: a 204 for an id that never existed
// hides a typo in a client, and hides a handler wired to the wrong store.
func TestDeleteMissing_Returns404(t *testing.T) {
	for _, path := range []string{"/api/v1/rates/", "/api/v1/budgets/", "/api/v1/budget_policies/"} {
		resp := harness.DoRequest(t, "DELETE", path+missingID, nil)
		harness.RequireStatus(t, resp, http.StatusNotFound)
	}
}

// A budget policy can be deleted like any other object, and the delete is
// observable: the row is gone on the next read. PR #184 changed exactly this
// path, and no e2e test covered it.
func TestBudgetPolicyDelete_RemovesAndThen404s(t *testing.T) {
	rateID := createRate(t, "delete-policy")
	budgetID := createBudget(t, "delete-policy", 1000)

	resp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, resp), &created)
	policyID := created["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "DELETE", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNoContent)

	resp = harness.DoRequest(t, "GET", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)

	// Deleting it again is a delete of something that no longer exists.
	resp = harness.DoRequest(t, "DELETE", "/api/v1/budget_policies/"+policyID, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)
}

// A budget still referenced by a policy cannot be deleted; the API reports
// the conflict rather than orphaning the policy.
func TestBudgetDelete_InUseReturns409(t *testing.T) {
	rateID := createRate(t, "budget-in-use")
	budgetID := createBudget(t, "budget-in-use", 1000)

	resp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)

	resp = harness.DoRequest(t, "DELETE", "/api/v1/budgets/"+budgetID, nil)
	harness.RequireStatus(t, resp, http.StatusConflict)
}

func createRate(t *testing.T, name string) string {
	t.Helper()
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", map[string]any{
		"name":  name + "-rate",
		"items": []map[string]any{{"resource": map[string]string{"model": name}, "costs": map[string]int64{"input_tokens": 1}}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, resp), &created)
	return created["metadata"].(map[string]any)["id"].(string)
}

func createBudget(t *testing.T, name string, limit int64) string {
	t.Helper()
	resp := harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            name + "-budget",
		"limit":           limit,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, resp), &created)
	return created["metadata"].(map[string]any)["id"].(string)
}
