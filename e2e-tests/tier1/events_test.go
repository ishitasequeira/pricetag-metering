package tier1

import (
	"encoding/json"
	"fmt"
	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
	"net/http"
	"testing"
	"time"
)

func TestEvents_Ingest100(t *testing.T) {
	harness.Cleanup()

	// Create a rate covering all models
	rate := map[string]any{
		"name": "e2e-events-rate",
		"items": []map[string]any{
			{
				"resource": map[string]string{},
				"costs":    map[string]int64{"input_tokens": 3, "output_tokens": 15, "cache_read_tokens": 1, "cache_write_tokens": 4, "reasoning_tokens": 15},
			},
		},
	}
	resp := harness.DoRequest(t, "POST", "/api/v1/rates", rate)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)
	t.Logf("created rate id=%s", rateID)

	// Create a budget
	budget := map[string]any{
		"name":            "e2e-events-budget",
		"limit":           10000000,
		"period_start":    "2026-11-01T00:00:00Z",
		"period_duration": "P1M",
		"renewal_type":    "drain",
	}
	resp = harness.DoRequest(t, "POST", "/api/v1/budgets", budget)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &budgetCreated)
	budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)
	t.Logf("created budget id=%s", budgetID)

	// Create a harness.Tenant-level policy so all events match
	policy := map[string]any{
		"budget_ref":     budgetID,
		"rate_ref":       rateID,
		"deduct_overage": false,
		"subjects": []map[string]string{
			{"kind": "tenant", "name": harness.Tenant},
		},
	}
	resp = harness.DoRequest(t, "POST", "/api/v1/budget_policies", policy)
	harness.RequireStatus(t, resp, http.StatusCreated)
	var policyCreated map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &policyCreated)
	policyID := policyCreated["metadata"].(map[string]any)["id"].(string)
	t.Logf("created budget policy id=%s", policyID)

	// Ingest 100 events distributed across the past 14 days
	users := []string{"alice", "bob", "charlie", "diana", "eve"}
	groups := [][]string{
		{"engineering", "ml-team"},
		{"engineering"},
		{"data-science"},
		{"data-science", "ml-team"},
		{"platform"},
	}
	orgs := []string{"research", "research", "product", "product", "infra"}
	models := []struct {
		model    string
		provider string
	}{
		{"claude-sonnet-5-5", "anthropic"},
		{"granite-3.3-8b", "ibm"},
		{"llama-3.1-70b", "meta"},
	}

	now := time.Now().UTC()
	base := now.AddDate(0, 0, -2)
	eventCount := 100
	days := 14

	for i := 0; i < eventCount; i++ {
		user := users[i%len(users)]
		model := models[i%len(models)]
		userIdx := i % len(users)

		// Spread events across 14 days ending 2 days ago, so even with
		// hour overflow no event lands in the future.
		daysAgo := days - 1 - (i % days)
		hourOffset := (i / days) * 3
		eventTime := time.Date(base.Year(), base.Month(), base.Day()-daysAgo, 8+hourOffset, i%60, 0, 0, time.UTC)

		event := map[string]any{
			"specversion":     "1.0",
			"id":              fmt.Sprintf("evt-e2e-%04d", i),
			"source":          "praxis/praxis-pod-e2e-0",
			"type":            "io.opendatahub.aigateway.usage.v1",
			"time":            eventTime.Format(time.RFC3339),
			"datacontenttype": "application/json",
			"data": map[string]any{
				"request_id": fmt.Sprintf("req-e2e-%04d", i),
				"identity": map[string]any{
					"user":         user,
					"groups":       groups[userIdx],
					"organization": orgs[userIdx],
					"tenant":       harness.Tenant,
				},
				"resource": map[string]string{
					"model":    model.model,
					"provider": model.provider,
				},
				"usage": map[string]int64{
					"input_tokens":       int64(200 + i*10),
					"output_tokens":      int64(50 + i*5),
					"cache_read_tokens":  int64(10 + i*2),
					"cache_write_tokens": int64(2 + i),
					"reasoning_tokens":   int64(5 + i*3),
				},
			},
		}

		resp := harness.DoRequest(t, "POST", "/api/v1/events", event)
		harness.RequireStatus(t, resp, http.StatusNoContent)
		resp.Body.Close()
	}

	t.Logf("ingested %d CloudEvents across %d days for %d users and %d models",
		eventCount, days, len(users), len(models))

	// Precompute expected totals from the event generation logic above.
	// Rate costs: input_tokens=3, output_tokens=15, cache_read_tokens=1,
	//             cache_write_tokens=4, reasoning_tokens=15
	var expectedRequests int64
	var expectedInputTokens, expectedOutputTokens int64
	var expectedCacheRead, expectedCacheWrite, expectedReasoning int64
	var expectedBUCost int64

	sevenDaysAgo := now.AddDate(0, 0, -7)
	var expected7dRequests int64
	var expected7dBUCost int64

	for i := 0; i < eventCount; i++ {
		input := int64(200 + i*10)
		output := int64(50 + i*5)
		cacheRead := int64(10 + i*2)
		cacheWrite := int64(2 + i)
		reasoning := int64(5 + i*3)
		buCost := input*3 + output*15 + cacheRead*1 + cacheWrite*4 + reasoning*15

		daysAgo := days - 1 - (i % days)
		hourOffset := (i / days) * 3
		eventTime := time.Date(base.Year(), base.Month(), base.Day()-daysAgo, 8+hourOffset, i%60, 0, 0, time.UTC)

		expectedRequests++
		expectedInputTokens += input
		expectedOutputTokens += output
		expectedCacheRead += cacheRead
		expectedCacheWrite += cacheWrite
		expectedReasoning += reasoning
		expectedBUCost += buCost

		if !eventTime.Before(sevenDaysAgo) && !eventTime.After(now) {
			expected7dRequests++
			expected7dBUCost += buCost
		}
	}
	t.Logf("expected 30d: %d requests, %d BU; 7d: %d requests, %d BU",
		expectedRequests, expectedBUCost, expected7dRequests, expected7dBUCost)

	// --- Query: total usage over 30d (covers all 14 days) ---
	t.Run("total_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 total row, got %d", len(data))
		}
		row := data[0].(map[string]any)
		requests := int64(row["requests"].(float64))
		buCost := int64(row["bu_cost"].(float64))
		usage := row["usage"].(map[string]any)

		if requests != expectedRequests {
			t.Errorf("requests: expected %d, got %d", expectedRequests, requests)
		}
		if buCost != expectedBUCost {
			t.Errorf("bu_cost: expected %d, got %d", expectedBUCost, buCost)
		}
		if int64(usage["input_tokens"].(float64)) != expectedInputTokens {
			t.Errorf("input_tokens: expected %d, got %v", expectedInputTokens, usage["input_tokens"])
		}
		if int64(usage["output_tokens"].(float64)) != expectedOutputTokens {
			t.Errorf("output_tokens: expected %d, got %v", expectedOutputTokens, usage["output_tokens"])
		}
		t.Logf("total 30d: %d requests, %d BU cost", requests, buCost)
	})

	// --- Query: total usage over 7d ---
	t.Run("total_7d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=7d", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 total row, got %d", len(data))
		}
		row := data[0].(map[string]any)
		requests := int64(row["requests"].(float64))
		buCost := int64(row["bu_cost"].(float64))

		if requests != expected7dRequests {
			t.Errorf("requests: expected %d, got %d", expected7dRequests, requests)
		}
		if buCost != expected7dBUCost {
			t.Errorf("bu_cost: expected %d, got %d", expected7dBUCost, buCost)
		}
		t.Logf("total 7d: %d requests, %d BU cost", requests, buCost)
	})

	// --- Query: daily granularity over 7d ---
	t.Run("daily_7d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=7d&granularity=day", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) == 0 {
			t.Fatal("expected at least 1 daily bucket")
		}

		var totalRequests, totalBUCost int64
		for _, item := range data {
			row := item.(map[string]any)
			totalRequests += int64(row["requests"].(float64))
			totalBUCost += int64(row["bu_cost"].(float64))
		}

		if totalRequests != expected7dRequests {
			t.Errorf("sum of daily requests: expected %d, got %d", expected7dRequests, totalRequests)
		}
		if totalBUCost != expected7dBUCost {
			t.Errorf("sum of daily bu_cost: expected %d, got %d", expected7dBUCost, totalBUCost)
		}
		t.Logf("daily 7d: %d buckets, %d total requests, %d total BU cost", len(data), totalRequests, totalBUCost)
	})

	// --- Query: daily granularity over 30d — sum of daily buckets must equal total ---
	t.Run("daily_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&granularity=day", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) == 0 {
			t.Fatal("expected at least 1 daily bucket")
		}

		var totalRequests, totalBUCost int64
		for _, item := range data {
			row := item.(map[string]any)
			totalRequests += int64(row["requests"].(float64))
			totalBUCost += int64(row["bu_cost"].(float64))
		}

		if totalRequests != expectedRequests {
			t.Errorf("sum of daily requests: expected %d, got %d", expectedRequests, totalRequests)
		}
		if totalBUCost != expectedBUCost {
			t.Errorf("sum of daily bu_cost: expected %d, got %d", expectedBUCost, totalBUCost)
		}
		t.Logf("daily 30d: %d buckets, %d total requests, %d total BU cost", len(data), totalRequests, totalBUCost)
	})

	// --- Query: grouped by model — sum across models must equal total ---
	t.Run("by_model_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=model", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != len(models) {
			t.Fatalf("expected %d model groups, got %d", len(models), len(data))
		}

		if got := int64(result["total"].(float64)); got != int64(len(models)) {
			t.Errorf("total groups: expected %d, got %d", len(models), got)
		}

		var totalRequests, totalBUCost int64
		for _, item := range data {
			row := item.(map[string]any)
			dims := row["dimensions"].(map[string]any)
			reqs := int64(row["requests"].(float64))
			cost := int64(row["bu_cost"].(float64))
			totalRequests += reqs
			totalBUCost += cost
			t.Logf("  model=%s: %d requests, %d BU cost", dims["model"], reqs, cost)
		}

		if totalRequests != expectedRequests {
			t.Errorf("sum of model requests: expected %d, got %d", expectedRequests, totalRequests)
		}
		if totalBUCost != expectedBUCost {
			t.Errorf("sum of model bu_cost: expected %d, got %d", expectedBUCost, totalBUCost)
		}
	})

	// --- Query: grouped by user — sum across users must equal total ---
	t.Run("by_user_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=user", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != len(users) {
			t.Fatalf("expected %d user groups, got %d", len(users), len(data))
		}

		var totalRequests int64
		for _, item := range data {
			row := item.(map[string]any)
			dims := row["dimensions"].(map[string]any)
			reqs := int64(row["requests"].(float64))
			totalRequests += reqs
			t.Logf("  user=%s: %d requests", dims["user"], reqs)
		}

		if totalRequests != expectedRequests {
			t.Errorf("sum of user requests: expected %d, got %d", expectedRequests, totalRequests)
		}
	})

	// --- Query: daily + grouped by model — cross-check ---
	t.Run("daily_by_model_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&granularity=day&group_by=model", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) == 0 {
			t.Fatal("expected at least 1 row")
		}

		var totalRequests, totalBUCost int64
		for _, item := range data {
			row := item.(map[string]any)
			totalRequests += int64(row["requests"].(float64))
			totalBUCost += int64(row["bu_cost"].(float64))
		}

		if totalRequests != expectedRequests {
			t.Errorf("sum of daily×model requests: expected %d, got %d", expectedRequests, totalRequests)
		}
		if totalBUCost != expectedBUCost {
			t.Errorf("sum of daily×model bu_cost: expected %d, got %d", expectedBUCost, totalBUCost)
		}
		t.Logf("daily×model 30d: %d rows, %d total requests", len(data), totalRequests)
	})

	// --- Query: filter by single user ---
	t.Run("filter_user_alice", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&user=alice", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 row for alice, got %d", len(data))
		}
		row := data[0].(map[string]any)
		requests := int64(row["requests"].(float64))

		// alice is users[0], gets events where i%5==0: i=0,5,10,...,95 → 20 events
		expectedAlice := int64(eventCount / len(users))
		if requests != expectedAlice {
			t.Errorf("alice requests: expected %d, got %d", expectedAlice, requests)
		}
		t.Logf("alice: %d requests", requests)
	})

	// --- Query: grouped by budget — the per-charge view. Every event in
	// this fixture charges the one budget, so the single group's requests
	// and bu_cost must equal the event-level totals.
	t.Run("by_budget_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=budget", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 budget group, got %d", len(data))
		}
		row := data[0].(map[string]any)
		dims := row["dimensions"].(map[string]any)
		if dims["budget"] != budgetID {
			t.Errorf("budget group = %v, want %s", dims["budget"], budgetID)
		}
		requests := int64(row["requests"].(float64))
		cost := int64(row["bu_cost"].(float64))
		if requests != expectedRequests {
			t.Errorf("budget requests: expected %d, got %d", expectedRequests, requests)
		}
		if cost != expectedBUCost {
			t.Errorf("budget bu_cost: expected %d, got %d", expectedBUCost, cost)
		}
		t.Logf("budget %s: %d requests, %d BU cost", budgetID, requests, cost)
	})

	// --- Query: order_by with a time granularity — the bucket leads, so
	// the series stays chronological and the metric ranks the groups
	// within each bucket.
	t.Run("daily_by_model_order_by_cost", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&granularity=day&group_by=model&order_by=bu_cost", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) < 2 {
			t.Fatalf("expected multiple day/model cells, got %d", len(data))
		}
		var lastBucket string
		var lastCost float64
		for i, item := range data {
			row := item.(map[string]any)
			bucket := row["bucket"].(string)
			cost := row["bu_cost"].(float64)
			if i > 0 {
				if bucket < lastBucket {
					t.Fatalf("buckets out of chronological order at row %d: %s after %s", i, bucket, lastBucket)
				}
				if bucket == lastBucket && cost > lastCost {
					t.Fatalf("within bucket %s, bu_cost increased: %v after %v", bucket, cost, lastCost)
				}
			}
			lastBucket, lastCost = bucket, cost
		}
		t.Logf("daily ordered cells: %d, chronology and per-bucket ranking hold", len(data))
	})

	// --- Query: /usage/me scopes to the forwarded identity — alice sees
	// only her own 20 events, and identity dimensions in group_by are
	// rejected. The same events queried unscoped show all 100.
	expectedAlice := int64(eventCount / len(users))
	t.Run("usage_me_scopes_to_caller", func(t *testing.T) {
		resp := harness.DoRequestWithHeaders(t, "GET", "/api/v1/my/usage?range=30d", nil,
			map[string]string{"X-MaaS-Username": "alice"})
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 flat row, got %d", len(data))
		}
		row := data[0].(map[string]any)
		if got := int64(row["requests"].(float64)); got != expectedAlice {
			t.Errorf("/my/usage requests = %d, want %d (only alice's events)", got, expectedAlice)
		}

		// The scope is forced: an explicit user filter is ignored.
		resp = harness.DoRequestWithHeaders(t, "GET", "/api/v1/my/usage?range=30d&user=bob", nil,
			map[string]string{"X-MaaS-Username": "alice"})
		harness.RequireStatus(t, resp, http.StatusOK)
		json.Unmarshal(harness.ReadBody(t, resp), &result)
		if got := int64(result["data"].([]any)[0].(map[string]any)["requests"].(float64)); got != expectedAlice {
			t.Errorf("/my/usage with user filter = %d, want %d (filter must be ignored)", got, expectedAlice)
		}

		// Identity dimensions in group_by are rejected.
		resp = harness.DoRequestWithHeaders(t, "GET", "/api/v1/my/usage?range=30d&group_by=user", nil,
			map[string]string{"X-MaaS-Username": "alice"})
		harness.RequireStatus(t, resp, http.StatusBadRequest)
		resp.Body.Close()
	})

	// --- Query: percentiles of the per-request cost distribution. Every
	// event's cost is 1443 + 156*i (deterministic fixture), so the flat
	// window's percentiles are exactly computable.
	t.Run("percentiles_total_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&percentiles=p50,p95,p99", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result struct {
			Data []struct {
				Requests   int64              `json:"requests"`
				Percentile map[string]float64 `json:"percentiles"`
			} `json:"data"`
		}
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		if len(result.Data) != 1 {
			t.Fatalf("expected 1 flat row, got %d", len(result.Data))
		}
		row := result.Data[0]
		if row.Requests != int64(eventCount) {
			t.Fatalf("flat requests = %d, want %d", row.Requests, eventCount)
		}
		// percentile_cont interpolates between order statistics; assert
		// with tolerance for float8 rounding.
		expected := map[string]float64{"p50": 9165, "p95": 16114.8, "p99": 16732.56}
		for name, want := range expected {
			got, ok := row.Percentile[name]
			if !ok {
				t.Fatalf("percentile %s missing: %v", name, row.Percentile)
			}
			if diff := got - want; diff < -1 || diff > 1 {
				t.Errorf("flat %s = %v, want ~%v", name, got, want)
			}
		}
		// Monotone by construction.
		if !(row.Percentile["p50"] <= row.Percentile["p95"] && row.Percentile["p95"] <= row.Percentile["p99"]) {
			t.Errorf("percentiles not monotone: %v", row.Percentile)
		}
	})

	// --- Query: percentiles per group — each model gets its own
	// distribution, absent percentiles stay absent.
	t.Run("percentiles_by_model_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=model&percentiles=p50,p95", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result struct {
			Data []struct {
				Dimensions map[string]string  `json:"dimensions"`
				Percentile map[string]float64 `json:"percentiles"`
			} `json:"data"`
		}
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		if len(result.Data) != len(models) {
			t.Fatalf("expected %d model groups, got %d", len(models), len(result.Data))
		}
		for _, row := range result.Data {
			if row.Percentile["p50"] <= 0 || row.Percentile["p95"] <= row.Percentile["p50"] {
				t.Errorf("model %s: bad percentiles %v", row.Dimensions["model"], row.Percentile)
			}
		}
	})

	// --- Query: percentiles compose with the budget dimension — the
	// per-request charges to the single budget.
	t.Run("percentiles_by_budget_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=budget&percentiles=p50,p95", nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result struct {
			Data []struct {
				Percentile map[string]float64 `json:"percentiles"`
			} `json:"data"`
		}
		json.Unmarshal(harness.ReadBody(t, resp), &result)
		if len(result.Data) != 1 {
			t.Fatalf("expected 1 budget group, got %d", len(result.Data))
		}
		// Same distribution as the flat window: every event charges only
		// this budget.
		got := result.Data[0].Percentile["p50"]
		if diff := got - 9165; diff < -1 || diff > 1 {
			t.Errorf("budget p50 = %v, want ~9165", got)
		}
	})

	// --- Invalid percentile spellings are rejected (the names are
	// embedded in SQL).
	resp = harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&percentiles=p50,bogus", nil)
	harness.RequireStatus(t, resp, http.StatusBadRequest)
	resp.Body.Close()

	// --- A flat query over an empty window returns zero rows, not SQL's
	// one-row aggregate artifact with NULL sums (which the scanner cannot
	// decode). Empty collections are [] never null: data is an empty
	// array, group_by an empty array, total 0.
	resp = harness.DoRequest(t, "GET", "/api/v1/usage?range=custom&from=2026-01-01&to=2026-01-02&percentiles=p50,p95", nil)
	harness.RequireStatus(t, resp, http.StatusOK)
	var emptyResult map[string]any
	json.Unmarshal(harness.ReadBody(t, resp), &emptyResult)
	if data, ok := emptyResult["data"].([]any); !ok || len(data) != 0 {
		t.Errorf("empty flat window: data = %v, want empty array", emptyResult["data"])
	}
	if gb, ok := emptyResult["group_by"].([]any); !ok || len(gb) != 0 {
		t.Errorf("empty flat window: group_by = %v, want empty array", emptyResult["group_by"])
	}
	if got := int64(emptyResult["total"].(float64)); got != 0 {
		t.Errorf("empty flat window: total = %d, want 0", got)
	}
	resp.Body.Close()

	// --- Query: filtered by budget — flat totals for that budget's charges.
	t.Run("filter_budget_30d", func(t *testing.T) {
		resp := harness.DoRequest(t, "GET", "/api/v1/usage?range=30d&budget="+budgetID, nil)
		harness.RequireStatus(t, resp, http.StatusOK)
		var result map[string]any
		json.Unmarshal(harness.ReadBody(t, resp), &result)

		data := result["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("expected 1 row, got %d", len(data))
		}
		row := data[0].(map[string]any)
		requests := int64(row["requests"].(float64))
		cost := int64(row["bu_cost"].(float64))
		if requests != expectedRequests {
			t.Errorf("budget-filtered requests: expected %d, got %d", expectedRequests, requests)
		}
		if cost != expectedBUCost {
			t.Errorf("budget-filtered bu_cost: expected %d, got %d", expectedBUCost, cost)
		}
	})
}

// Events that resolve no charges — no policy matches the resource — stay
// in the ledger (one row per CloudEvent) and surface in the usage queries:
// the empty-budget group in group_by=budget is the unmetered-traffic view.
// A group_by dimension the events do not carry groups under the empty
// string instead of failing.
