package tier3

import (
	"io"
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

const otherTenant = "other-tenant"

func getAs(t *testing.T, path, tenant string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", harness.BaseURL()+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if tenant != "" {
		req.Header.Set("X-Tenant", tenant)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

// Tenant scoping is the security boundary, and one resource proves nothing
// about the others: each handler resolves the tenant itself. The owning
// tenant must still see the object, so a read broken for everyone fails here
// too.
func TestTenantIsolation_AcrossResources(t *testing.T) {
	rateResp := harness.DoRequest(t, "POST", "/api/v1/rates", map[string]any{
		"name":  "isolation-rate",
		"items": []map[string]any{{"resource": map[string]string{"model": "isolation"}, "costs": map[string]int64{"input_tokens": 1}}},
	})
	harness.RequireStatus(t, rateResp, http.StatusCreated)
	var rate map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, rateResp), &rate)
	rateID := rate["metadata"].(map[string]any)["id"].(string)

	budgetResp := harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name":            "isolation-budget",
		"limit":           1000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	})
	harness.RequireStatus(t, budgetResp, http.StatusCreated)
	var budget map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, budgetResp), &budget)
	budgetID := budget["metadata"].(map[string]any)["id"].(string)

	policyResp := harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, policyResp, http.StatusCreated)
	var policy map[string]any
	harness.JSONUnmarshal(t, harness.ReadBody(t, policyResp), &policy)
	policyID := policy["metadata"].(map[string]any)["id"].(string)

	for _, path := range []string{
		"/api/v1/rates/" + rateID,
		"/api/v1/budgets/" + budgetID,
		"/api/v1/budget_policies/" + policyID,
	} {
		if status, body := getAs(t, path, harness.Tenant); status != http.StatusOK {
			t.Fatalf("owner GET %s: status %d, want 200: %s", path, status, body)
		}
		if status, body := getAs(t, path, otherTenant); status != http.StatusNotFound {
			t.Fatalf("foreign GET %s: status %d, want 404: %s", path, status, body)
		}
	}
}

// The tenant comes from the header on every management route, so the header
// is required on every management route — a handler registered outside the
// guarded group is exactly the bug this catches.
func TestMissingTenantHeader_AllManagementRoutes(t *testing.T) {
	paths := []string{
		"/api/v1/rates",
		"/api/v1/budgets",
		"/api/v1/budget_policies",
		"/api/v1/usage",
		"/api/v1/utilization",
		"/api/v1/my/usage",
		"/api/v1/my/utilization",
		"/api/v1/catalog-rates",
	}
	for _, path := range paths {
		if status, body := getAs(t, path, ""); status != http.StatusForbidden {
			t.Fatalf("GET %s without X-Tenant: status %d, want 403: %s", path, status, body)
		}
	}
}
