package e2e_test

import (
	"encoding/json"
	"fmt"
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"
)

// --- Rates ---

func TestRates_CRUD(t *testing.T) {
	// The forwarded proxy identity is recorded as the mutation's actor —
	// the audit trail (who changed the config, not just when).
	doRequestWithActor := func(method, path string, body any, actor string) *http.Response {
		return harness.DoRequestWithHeaders(t, method, path, body, map[string]string{"X-MaaS-Username": actor})
	}
	actorResp := doRequestWithActor("POST", "/api/v1/rates", map[string]any{
		"name":  "e2e-actor-rate",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 1}}},
	}, "ops-alice@example.com")
	harness.RequireStatus(t, actorResp, http.StatusCreated)
	var actorCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, actorResp), &actorCreated)
	actorMeta := actorCreated["metadata"].(map[string]any)
	if actorMeta["created_by"] != "ops-alice@example.com" || actorMeta["updated_by"] != "ops-alice@example.com" {
		t.Errorf("actor not recorded: created_by=%v updated_by=%v", actorMeta["created_by"], actorMeta["updated_by"])
	}
	actorResp = doRequestWithActor("PUT", "/api/v1/rates/"+actorMeta["id"].(string), map[string]any{
		"name":  "e2e-actor-rate",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 2}}},
	}, "ops-bob@example.com")
	harness.RequireStatus(t, actorResp, http.StatusOK)
	var actorUpdated map[string]any
	json.Unmarshal(harness.ReadBody(t, actorResp), &actorUpdated)
	actorMeta = actorUpdated["metadata"].(map[string]any)
	if actorMeta["created_by"] != "ops-alice@example.com" {
		t.Errorf("created_by must survive updates: %v", actorMeta["created_by"])
	}
	if actorMeta["updated_by"] != "ops-bob@example.com" {
		t.Errorf("updated_by must track the last actor: %v", actorMeta["updated_by"])
	}
	actorResp = harness.DoRequest(t, "DELETE", "/api/v1/rates/"+actorMeta["id"].(string), nil)
	harness.RequireStatus(t, actorResp, http.StatusNoContent)
	actorResp.Body.Close()

	rate := map[string]any{
		"name": "standard",
		"items": []map[string]any{
			{
				"resource": map[string]string{"model": "claude-sonnet-5-5", "provider": "anthropic"},
				"costs":    map[string]int64{"input_tokens": 3, "output_tokens": 15, "cache_read_tokens": 1, "cache_write_tokens": 4, "reasoning_tokens": 15},
			},
		},
	}

	// Create
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)
	t.Logf("created rate id=%s", id)

	// Get
	resp = harness.DoRequest(t, "GET", "/api/v1/rates/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	if fetched["spec"].(map[string]any)["name"] != "standard" {
		t.Fatalf("expected name 'standard', got %v", fetched["spec"].(map[string]any)["name"])
	}

	// List
	resp = harness.DoRequest(t, "GET", "/api/v1/rates", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var listing map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &listing)
	if listing["total"].(float64) < 1 {
		t.Fatal("expected at least 1 rate in listing")
	}

	// Update
	rate["name"] = "standard-updated"
	resp = harness.DoRequest(t, "PUT", "/api/v1/rates/"+id, rate)
	harness.RequireStatus(t, resp, http.StatusOK)
	var updated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &updated)
	if updated["spec"].(map[string]any)["name"] != "standard-updated" {
		t.Fatalf("expected updated name, got %v", updated["spec"].(map[string]any)["name"])
	}

	// Delete
	resp = harness.DoRequest(t, "DELETE", "/api/v1/rates/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusNoContent)

	// Verify deleted
	resp = harness.DoRequest(t, "GET", "/api/v1/rates/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)
}

func TestRates_MultipleModels(t *testing.T) {
	rate := map[string]any{
		"name": "multi-model",
		"items": []map[string]any{
			{
				"resource": map[string]string{"model": "claude-sonnet-5-5", "provider": "anthropic"},
				"costs":    map[string]int64{"input_tokens": 3, "output_tokens": 15},
			},
			{
				"resource": map[string]string{"model": "granite-3.3-8b", "provider": "ibm"},
				"costs":    map[string]int64{"input_tokens": 1, "output_tokens": 5},
			},
		},
	}

	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)

	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "GET", "/api/v1/rates/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	items := fetched["spec"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 rate items, got %d", len(items))
	}
}

// --- Budgets ---

func TestBudgets_CRUD(t *testing.T) {
	budget := map[string]any{
		"name":            "monthly-100k",
		"limit":           100000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	}

	// Create
	resp := harness.DoRequest(t, "POST", "/api/v1/budgets", budget)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)
	t.Logf("created budget id=%s", id)

	// Get
	resp = harness.DoRequest(t, "GET", "/api/v1/budgets/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	spec := fetched["spec"].(map[string]any)
	if spec["name"] != "monthly-100k" {
		t.Fatalf("expected name 'monthly-100k', got %v", spec["name"])
	}
	if int64(spec["limit"].(float64)) != 100000 {
		t.Fatalf("expected limit 100000, got %v", spec["limit"])
	}

	// List
	resp = harness.DoRequest(t, "GET", "/api/v1/budgets", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var listing map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &listing)
	if listing["total"].(float64) < 1 {
		t.Fatal("expected at least 1 budget in listing")
	}

	// Update
	budget["limit"] = 200000
	resp = harness.DoRequest(t, "PUT", "/api/v1/budgets/"+id, budget)
	harness.RequireStatus(t, resp, http.StatusOK)
	var updated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &updated)
	if int64(updated["spec"].(map[string]any)["limit"].(float64)) != 200000 {
		t.Fatalf("expected updated limit 200000, got %v", updated["spec"].(map[string]any)["limit"])
	}

	// Delete
	resp = harness.DoRequest(t, "DELETE", "/api/v1/budgets/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusNoContent)

	// Verify deleted
	resp = harness.DoRequest(t, "GET", "/api/v1/budgets/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusNotFound)
}

func TestBudgets_Rollover(t *testing.T) {
	maxCarry := int64(50000)
	budget := map[string]any{
		"name":            "quarterly-rollover",
		"limit":           500000,
		"period_start":    "2026-10-01T00:00:00Z",
		"period_duration": "P3M",
		"renewal_type":    "rollover",
		"max_carry":       maxCarry,
	}

	resp := harness.DoRequest(t, "POST", "/api/v1/budgets", budget)
	harness.RequireStatus(t, resp, http.StatusCreated)

	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "GET", "/api/v1/budgets/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	spec := fetched["spec"].(map[string]any)
	if spec["renewal_type"] != "rollover" {
		t.Fatalf("expected renewal_type 'rollover', got %v", spec["renewal_type"])
	}
	if int64(spec["max_carry"].(float64)) != maxCarry {
		t.Fatalf("expected max_carry %d, got %v", maxCarry, spec["max_carry"])
	}
}

// --- Budget Policies ---

func TestBudgetPolicies_CRUD(t *testing.T) {
	rate := map[string]any{
		"name": "policy-test-rate",
		"items": []map[string]any{
			{
				"resource": map[string]string{},
				"costs":    map[string]int64{"input_tokens": 1, "output_tokens": 1},
			},
		},
	}
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)

	budget := map[string]any{
		"name":            "policy-test-budget",
		"limit":           1000000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	}
	resp = harness.DoRequest(t, "POST", "/api/v1/budgets", budget)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &budgetCreated)
	budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)

	policy := map[string]any{
		"budget_ref":     budgetID,
		"rate_ref":       rateID,
		"deduct_overage": false,
		"subjects": []map[string]string{
			{"kind": "user", "name": "alice"},
			{"kind": "user", "name": "bob"},
		},
	}

	// Create
	resp = harness.DoRequest(t, "POST", "/api/v1/budget_policies", policy)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)
	t.Logf("created budget policy id=%s", id)

	// Get
	resp = harness.DoRequest(t, "GET", "/api/v1/budget_policies/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	spec := fetched["spec"].(map[string]any)
	subjects := spec["subjects"].([]any)
	if len(subjects) != 2 {
		t.Fatalf("expected 2 subjects, got %d", len(subjects))
	}

	// List
	resp = harness.DoRequest(t, "GET", "/api/v1/budget_policies", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var listing map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &listing)
	if listing["total"].(float64) < 1 {
		t.Fatal("expected at least 1 policy in listing")
	}

	// Update — add a subject
	policy["subjects"] = []map[string]string{
		{"kind": "user", "name": "alice"},
		{"kind": "user", "name": "bob"},
		{"kind": "group", "name": "engineering"},
	}
	resp = harness.DoRequest(t, "PUT", "/api/v1/budget_policies/"+id, policy)
	harness.RequireStatus(t, resp, http.StatusOK)
	var updated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &updated)
	updatedSubjects := updated["spec"].(map[string]any)["subjects"].([]any)
	if len(updatedSubjects) != 3 {
		t.Fatalf("expected 3 subjects after update, got %d", len(updatedSubjects))
	}
}

func TestBudgetPolicies_SoftOverage(t *testing.T) {
	rate := map[string]any{
		"name": "overage-test-rate",
		"items": []map[string]any{
			{
				"resource": map[string]string{},
				"costs":    map[string]int64{"input_tokens": 3, "output_tokens": 15},
			},
		},
	}
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)

	budget := map[string]any{
		"name":            "overage-test-budget",
		"limit":           50000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	}
	resp = harness.DoRequest(t, "POST", "/api/v1/budgets", budget)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &budgetCreated)
	budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)

	policy := map[string]any{
		"budget_ref":     budgetID,
		"rate_ref":       rateID,
		"deduct_overage": true,
		"subjects": []map[string]string{
			{"kind": "user", "name": "charlie"},
		},
		"overage": map[string]any{},
	}

	resp = harness.DoRequest(t, "POST", "/api/v1/budget_policies", policy)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "GET", "/api/v1/budget_policies/"+id, nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var fetched map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &fetched)
	spec := fetched["spec"].(map[string]any)
	if spec["overage"] == nil {
		t.Fatal("expected overage to be present")
	}
	if spec["deduct_overage"] != true {
		t.Fatal("expected deduct_overage to be true")
	}
}

// --- Tenant header ---

func TestMissingTenantHeader(t *testing.T) {
	req, err := http.NewRequest("GET", harness.BaseURL()+"/api/v1/rates", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Tenant header, got %d", resp.StatusCode)
	}
}

// --- Health ---

func TestHealth(t *testing.T) {
	resp, err := http.Get(harness.BaseURL() + "/health")
	if err != nil {
		t.Fatalf("health check failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /health, got %d", resp.StatusCode)
	}
}

// --- Tenant isolation ---

func TestTenantIsolation(t *testing.T) {
	rate := map[string]any{
		"name": "tenant-isolation-rate",
		"items": []map[string]any{
			{
				"resource": map[string]string{},
				"costs":    map[string]int64{"input_tokens": 1, "output_tokens": 1},
			},
		},
	}

	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var created map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &created)
	id := created["metadata"].(map[string]any)["id"].(string)

	// Try to fetch from a different harness.Tenant
	req, _ := http.NewRequest("GET", harness.BaseURL()+fmt.Sprintf("/api/v1/rates/%s", id), nil)
	req.Header.Set("X-Tenant", "other-harness.Tenant")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for different harness.Tenant, got %d", resp.StatusCode)
	}
}
