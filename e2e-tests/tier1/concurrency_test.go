package tier1

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

// Duplicate delivery is deduped by the CloudEvent id, and the charge ledger
// carries UNIQUE (usage_id, budget_ref) as the per-charge marker. Sequential
// replays pass under a read-then-write check; only concurrent arrivals
// exercise the constraint that actually arbitrates the race.
func TestIngest_ConcurrentDuplicateDeliveryChargesOnce(t *testing.T) {
	at := harness.NewAdmissionTest(t, "concurrent-dup", harness.BudgetSpec{Limit: 1000})

	event := map[string]any{
		"specversion":     "1.0",
		"id":              "evt-concurrent-dup",
		"source":          "praxis/e2e-test",
		"type":            "io.opendatahub.aigateway.usage.v1",
		"time":            time.Now().UTC().Format(time.RFC3339),
		"datacontenttype": "application/json",
		"data": map[string]any{
			"request_id": "req-evt-concurrent-dup",
			"identity":   map[string]any{"user": "alice", "tenant": harness.Tenant},
			"resource":   map[string]string{"model": "concurrent-dup", "provider": "test"},
			"usage":      map[string]int64{"input_tokens": 100},
		},
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}

	const attempts = 8
	statuses := make([]int, attempts)
	errs := make([]error, attempts)

	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Requests are built directly: the harness helpers call t.Fatalf,
			// which is only legal on the test goroutine.
			req, err := http.NewRequest("POST", harness.BaseURL()+"/api/v1/events", bytes.NewReader(payload))
			if err != nil {
				errs[i] = err
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant", harness.Tenant)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errs[i] = err
				return
			}
			defer resp.Body.Close()
			io.Copy(io.Discard, resp.Body)
			statuses[i] = resp.StatusCode
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("delivery %d: %v", i, err)
		}
	}
	for i, status := range statuses {
		if status != http.StatusNoContent {
			t.Fatalf("delivery %d: status %d, want %d", i, status, http.StatusNoContent)
		}
	}

	// Cost 300 once: the balance proves a single charge, and the ledger
	// proves the redeliveries left exactly one event.
	at.ExpectBalance(t, 0, 700)
	harness.ExpectUsageCount(t, "concurrent-dup", 1)
}
