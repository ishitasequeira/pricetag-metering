package e2e_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

const tenantB = "rival-corp"

func cleanupTenantB(t *testing.T) {
	t.Helper()
	for _, path := range []string{"/api/v1/budget_policies", "/api/v1/budgets", "/api/v1/rates"} {
		resp := doRequestTenant(t, "GET", path+"?limit=1000", nil, tenantB)
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		var listing map[string]any
		json.Unmarshal(readBody(t, resp), &listing)
		items, ok := listing["items"].([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			id := item.(map[string]any)["metadata"].(map[string]any)["id"].(string)
			r := doRequestTenant(t, "DELETE", path+"/"+id, nil, tenantB)
			r.Body.Close()
		}
	}
}

// TestTenantIsolation_RatesCRUD verifies that tenant A's rates are invisible
// to tenant B and vice versa.
func TestTenantIsolation_RatesCRUD(t *testing.T) {
	cleanup()

	rate := map[string]any{
		"name":  "iso-rate-a",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 1}}},
	}
	resp := doRequest(t, "POST", "/api/v1/rates", rate)
	requireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(readBody(t, resp), &created)
	rateID := created["metadata"].(map[string]any)["id"].(string)

	// Tenant B cannot see tenant A's rate by ID.
	resp = doRequestTenant(t, "GET", "/api/v1/rates/"+rateID, nil, tenantB)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tenant B saw tenant A's rate: status %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Tenant B's rate listing is empty.
	resp = doRequestTenant(t, "GET", "/api/v1/rates", nil, tenantB)
	requireStatus(t, resp, http.StatusOK)
	var listing map[string]any
	json.Unmarshal(readBody(t, resp), &listing)
	if int(listing["total"].(float64)) != 0 {
		t.Fatalf("tenant B sees %v rates, want 0", listing["total"])
	}

	// Tenant B cannot update tenant A's rate.
	resp = doRequestTenant(t, "PUT", "/api/v1/rates/"+rateID, map[string]any{
		"name":  "iso-rate-a-hijacked",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 999}}},
	}, tenantB)
	if resp.StatusCode == http.StatusOK {
		t.Fatal("tenant B updated tenant A's rate")
	}
	resp.Body.Close()

	// Tenant B's delete returns 204 (idempotent) but must not actually
	// remove tenant A's rate. RHAI-151476 tracks tightening this to 404.
	resp = doRequestTenant(t, "DELETE", "/api/v1/rates/"+rateID, nil, tenantB)
	resp.Body.Close()

	// Verify tenant A's rate still exists after tenant B's delete attempt.
	resp = doRequest(t, "GET", "/api/v1/rates/"+rateID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tenant A's rate disappeared after tenant B delete: status %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// TestTenantIsolation_BudgetsCRUD verifies tenant isolation on budgets.
func TestTenantIsolation_BudgetsCRUD(t *testing.T) {
	cleanup()

	budget := map[string]any{
		"name": "iso-budget-a", "limit": 5000,
		"period_start":    time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339),
		"period_duration": "P1M", "renewal_type": "drain",
	}
	resp := doRequest(t, "POST", "/api/v1/budgets", budget)
	requireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(readBody(t, resp), &created)
	budgetID := created["metadata"].(map[string]any)["id"].(string)

	// Tenant B cannot see tenant A's budget.
	resp = doRequestTenant(t, "GET", "/api/v1/budgets/"+budgetID, nil, tenantB)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tenant B saw tenant A's budget: status %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Tenant B cannot see tenant A's utilization.
	resp = doRequestTenant(t, "GET", "/api/v1/budgets/"+budgetID+"/utilization", nil, tenantB)
	if resp.StatusCode == http.StatusOK {
		t.Fatal("tenant B saw tenant A's utilization")
	}
	resp.Body.Close()
}

// TestTenantIsolation_UsageCharges verifies that usage events charged under
// tenant A are invisible in tenant B's usage queries, even when the budgets
// and rates have the same names.
func TestTenantIsolation_UsageCharges(t *testing.T) {
	cleanup()
	cleanupTenantB(t)

	// Set up identical rate+budget+policy for both tenants.
	setupTenant := func(tid string) (rateID, budgetID string) {
		rate := map[string]any{
			"name":  "iso-charge-rate",
			"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 10}}},
		}
		resp := doRequestTenant(t, "POST", "/api/v1/rates", rate, tid)
		requireStatus(t, resp, http.StatusCreated)
		var rc map[string]any
		json.Unmarshal(readBody(t, resp), &rc)
		rateID = rc["metadata"].(map[string]any)["id"].(string)

		budget := map[string]any{
			"name": "iso-charge-budget", "limit": 100000,
			"period_start":    time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339),
			"period_duration": "P1M", "renewal_type": "drain",
		}
		resp = doRequestTenant(t, "POST", "/api/v1/budgets", budget, tid)
		requireStatus(t, resp, http.StatusCreated)
		var bc map[string]any
		json.Unmarshal(readBody(t, resp), &bc)
		budgetID = bc["metadata"].(map[string]any)["id"].(string)

		policy := map[string]any{
			"budget_ref": budgetID, "rate_ref": rateID,
			"subjects": []map[string]string{{"kind": "tenant", "name": tid}},
		}
		resp = doRequestTenant(t, "POST", "/api/v1/budget_policies", policy, tid)
		requireStatus(t, resp, http.StatusCreated)
		resp.Body.Close()

		return rateID, budgetID
	}

	setupTenant(tenant)
	setupTenant(tenantB)

	// Unique prefix per run so repeated executions don't collide with
	// events already settled in the database. The model name is also
	// unique so usage queries can filter to this run's data only.
	run := fmt.Sprintf("%d", time.Now().UnixNano())
	model := "iso-model-" + run

	// Ingest 5 events under tenant A.
	for i := range 5 {
		eid := fmt.Sprintf("iso-a-%s-%d", run, i)
		event := map[string]any{
			"specversion": "1.0",
			"id":          eid,
			"source":      "praxis/e2e",
			"type":        "io.opendatahub.aigateway.usage.v1",
			"time":        time.Now().UTC().Format(time.RFC3339),
			"data": map[string]any{
				"request_id": eid,
				"identity":   map[string]any{"user": "alice", "tenant": tenant},
				"resource":   map[string]string{"model": model},
				"usage":      map[string]int64{"input_tokens": 100},
			},
		}
		resp := doRequestTenant(t, "POST", "/api/v1/events", event, tenant)
		requireStatus(t, resp, http.StatusNoContent)
	}

	// Ingest 3 events under tenant B.
	for i := range 3 {
		eid := fmt.Sprintf("iso-b-%s-%d", run, i)
		event := map[string]any{
			"specversion": "1.0",
			"id":          eid,
			"source":      "praxis/e2e",
			"type":        "io.opendatahub.aigateway.usage.v1",
			"time":        time.Now().UTC().Format(time.RFC3339),
			"data": map[string]any{
				"request_id": eid,
				"identity":   map[string]any{"user": "bob", "tenant": tenantB},
				"resource":   map[string]string{"model": model},
				"usage":      map[string]int64{"input_tokens": 200},
			},
		}
		resp := doRequestTenant(t, "POST", "/api/v1/events", event, tenantB)
		requireStatus(t, resp, http.StatusNoContent)
	}

	// Tenant A's usage query must see exactly 5 requests.
	resp := doRequestTenant(t, "GET", "/api/v1/usage?range=24h&model="+model, nil, tenant)
	requireStatus(t, resp, http.StatusOK)
	var resultA map[string]any
	json.Unmarshal(readBody(t, resp), &resultA)
	dataA := resultA["data"].([]any)
	if len(dataA) != 1 {
		t.Fatalf("tenant A usage: expected 1 row, got %d", len(dataA))
	}
	requestsA := int(dataA[0].(map[string]any)["requests"].(float64))
	if requestsA != 5 {
		t.Fatalf("tenant A requests = %d, want 5", requestsA)
	}

	// Tenant B's usage query must see exactly 3 requests.
	resp = doRequestTenant(t, "GET", "/api/v1/usage?range=24h&model="+model, nil, tenantB)
	requireStatus(t, resp, http.StatusOK)
	var resultB map[string]any
	json.Unmarshal(readBody(t, resp), &resultB)
	dataB := resultB["data"].([]any)
	if len(dataB) != 1 {
		t.Fatalf("tenant B usage: expected 1 row, got %d", len(dataB))
	}
	requestsB := int(dataB[0].(map[string]any)["requests"].(float64))
	if requestsB != 3 {
		t.Fatalf("tenant B requests = %d, want 3", requestsB)
	}

	// Tenant A's bu_cost must reflect tenant A's charges only.
	buCostA := int(dataA[0].(map[string]any)["bu_cost"].(float64))
	buCostB := int(dataB[0].(map[string]any)["bu_cost"].(float64))
	// A: 5 events * 100 input_tokens * 10 cost = 5000
	// B: 3 events * 200 input_tokens * 10 cost = 6000
	if buCostA != 5000 {
		t.Errorf("tenant A bu_cost = %d, want 5000", buCostA)
	}
	if buCostB != 6000 {
		t.Errorf("tenant B bu_cost = %d, want 6000", buCostB)
	}
}
