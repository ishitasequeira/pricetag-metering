package tier3

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"
	"time"
)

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

func TestEventsIngest_NoTenantHeader(t *testing.T) {
	harness.Cleanup()

	rate := map[string]any{
		"name":  "e2e-no-header-rate",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 1}}},
	}
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name": "e2e-no-header-budget", "limit": 1000,
		"period_start":    time.Now().UTC().AddDate(0, 0, -10).Format(time.RFC3339),
		"period_duration": "P1M", "renewal_type": "drain",
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &budgetCreated)
	budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)

	resp = harness.DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref": budgetID,
		"rate_ref":   rateID,
		"subjects":   []map[string]string{{"kind": "tenant", "name": harness.Tenant}},
	})
	harness.RequireStatus(t, resp, http.StatusCreated)
	resp.Body.Close()

	// No X-Tenant header on the ingest call — the payload's harness.Tenant stands
	// alone.
	body, err := json.Marshal(map[string]any{
		"specversion": "1.0",
		"id":          "evt-no-header-1",
		"source":      "praxis/praxis-pod-e2e-0",
		"type":        "io.opendatahub.aigateway.usage.v1",
		"time":        time.Now().UTC().Format(time.RFC3339),
		"data": map[string]any{
			"request_id": "evt-no-header-1",
			"identity":   map[string]any{"user": "alice", "tenant": harness.Tenant},
			"resource":   map[string]string{"model": "e2e-no-header-model"},
			"usage":      map[string]int64{"input_tokens": 42},
		},
	})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, harness.BaseURL()+"/api/v1/events", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	raw, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post event without harness.Tenant header: %v", err)
	}
	defer raw.Body.Close()
	if raw.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 ingesting without X-Tenant, got %d", raw.StatusCode)
	}

	// The event landed under the payload harness.Tenant: visible through the
	// harness.Tenant-scoped usage query (which does send the header).
	resp = harness.DoRequest(t, "GET", "/api/v1/usage?range=24h&group_by=model", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var result map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &result)
	found := false
	for _, row := range result["data"].([]any) {
		dims := row.(map[string]any)["dimensions"].(map[string]any)
		if dims["model"] == "e2e-no-header-model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("event ingested without X-Tenant not visible under its payload harness.Tenant: %v", result["data"])
	}
}

// Event attributes are query-only dimensions: they never influence
// admission or charging, but the usage query can group by them
// (group_by=attr:<name>) and filter on them (attribute=<name>==<value>,
// repeatable). Same-key repeats are a disjunction — an event carries one
// value per attribute — and different keys conjoin.
