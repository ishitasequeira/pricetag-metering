package e2e_test

import (
	"encoding/json"
	"fmt"
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"
	"time"
)

// The cost-governance metrics (RHAIRFE-3984 AC4): budget limit, spent,
// remaining, and utilization per budget, plus per-request cost and
// cumulative spend by model. Budget/remaining/overage are exact at every
// balance write (ingest); limit/spent/utilization refresh where the
// opening balance is computed — here, the utilization API.
func TestCostGovernanceMetrics(t *testing.T) {
	harness.Cleanup()

	rate := map[string]any{
		"name":  "e2e-metrics-rate",
		"items": []map[string]any{{"resource": map[string]string{}, "costs": map[string]int64{"input_tokens": 3}}},
	}
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)

	// First period (anchored 10 days ago): opening = limit, no carry.
	resp = harness.DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
		"name": "e2e-metrics-budget", "limit": 5000,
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

	event := map[string]any{
		"specversion": "1.0",
		"id":          "evt-metrics-1",
		"source":      "praxis/praxis-pod-e2e-0",
		"type":        "io.opendatahub.aigateway.usage.v1",
		"time":        time.Now().UTC().Format(time.RFC3339),
		"data": map[string]any{
			"request_id": "evt-metrics-1",
			"identity":   map[string]any{"user": "alice", "tenant": harness.Tenant},
			"resource":   map[string]string{"model": "e2e-metrics-model"},
			"usage":      map[string]int64{"input_tokens": 100},
		},
	}
	// --- Baselines for the cumulative series: the histogram and spend
	// counter live in the server process, so earlier suite runs against the
	// same labels may have already written them — assert deltas around this
	// test's own ingests, taken BEFORE the ingest below.
	budgetLabels := fmt.Sprintf("tenant=%q,budget=%q", harness.Tenant, budgetID)
	modelLabels := fmt.Sprintf("tenant=%q,model=%q", harness.Tenant, "e2e-metrics-model")
	costSumBefore := harness.MetricValueOrZero(t, "metering_request_cost_bu_sum", modelLabels)
	costCountBefore := harness.MetricValueOrZero(t, "metering_request_cost_bu_count", modelLabels)
	spendBefore := harness.MetricValueOrZero(t, "metering_spend_bu_total", modelLabels)

	resp = harness.DoRequest(t, "POST", "/api/v1/events", event)
	harness.RequireStatus(t, resp, http.StatusNoContent)
	resp.Body.Close()

	// --- Ingest-exact gauges: 100 tokens * 3 BU = 300 charged; balance and
	// remaining are 5000 - 300 = 4700 without any utilization read.
	harness.AssertMetricValue(t, "metering_budget_balance", budgetLabels, 4700)
	harness.AssertMetricValue(t, "metering_budget_remaining", budgetLabels, 4700)
	harness.AssertMetricValue(t, "metering_budget_overage", budgetLabels, 0)

	// --- One request at 300 BU: one histogram sample, 300 BU of spend.
	harness.AssertMetricValue(t, "metering_request_cost_bu_sum", modelLabels, costSumBefore+300)
	harness.AssertMetricValue(t, "metering_request_cost_bu_count", modelLabels, costCountBefore+1)
	harness.AssertMetricValue(t, "metering_spend_bu_total", modelLabels, spendBefore+300)

	// --- A full redelivery settles nothing: no second histogram sample, no
	// second spend increment.
	resp = harness.DoRequest(t, "POST", "/api/v1/events", event)
	harness.RequireStatus(t, resp, http.StatusNoContent)
	resp.Body.Close()
	harness.AssertMetricValue(t, "metering_request_cost_bu_count", modelLabels, costCountBefore+1)
	harness.AssertMetricValue(t, "metering_request_cost_bu_sum", modelLabels, costSumBefore+300)
	harness.AssertMetricValue(t, "metering_spend_bu_total", modelLabels, spendBefore+300)

	// --- The outcome label: the charged delivery reads accepted, the
	// replay reads replayed (cumulative counters, so >= 1).
	harness.AssertMetricAtLeast(t, "metering_cloudevents_ingested_total",
		fmt.Sprintf("tenant=%q,result=%q", harness.Tenant, "accepted"), 1)
	harness.AssertMetricAtLeast(t, "metering_cloudevents_ingested_total",
		fmt.Sprintf("tenant=%q,result=%q", harness.Tenant, "replayed"), 1)

	// --- Period gauges: refreshed by the utilization read — limit 5000,
	// spent 300, utilization 300/5000 = 0.06 (spent/opening, first period).
	resp = harness.DoRequest(t, "GET", "/api/v1/budgets/"+budgetID+"/utilization", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	harness.AssertMetricValue(t, "metering_budget_limit", budgetLabels, 5000)
	harness.AssertMetricValue(t, "metering_budget_spent", budgetLabels, 300)
	harness.AssertMetricValue(t, "metering_budget_utilization_ratio", budgetLabels, 0.06)
}
