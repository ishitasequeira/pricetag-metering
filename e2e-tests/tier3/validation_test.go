package tier3

import (
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/e2e-tests/internal/harness"
)

// Create-time validation, asserted for the rules the handlers actually
// implement. A create that stores something the service cannot price or
// resolve is worse than a rejection: it fails later, at ingest, where the
// cause is far from the mistake.
func TestCreateValidation_RejectsInvalidObjects(t *testing.T) {
	cases := []struct {
		name string
		path string
		body map[string]any
	}{
		{
			name: "rate with a wildcard resource value",
			path: "/api/v1/rates",
			body: map[string]any{
				"name":  "validation-wildcard-rate",
				"items": []map[string]any{{"resource": map[string]string{"model": "*"}, "costs": map[string]int64{"input_tokens": 1}}},
			},
		},
		{
			name: "budget with an unparseable period duration",
			path: "/api/v1/budgets",
			body: map[string]any{
				"name":            "validation-duration-budget",
				"limit":           1000,
				"period_start":    "2026-11-01T00:00:00Z",
				"period_duration": "not-a-duration",
				"renewal_type":    "drain",
			},
		},
		{
			name: "policy with no subjects",
			path: "/api/v1/budget_policies",
			body: map[string]any{
				"budget_ref": "00000000-0000-0000-0000-000000000000",
				"rate_ref":   "00000000-0000-0000-0000-000000000000",
				"subjects":   []map[string]string{},
			},
		},
		{
			name: "policy with an unknown subject kind",
			path: "/api/v1/budget_policies",
			body: map[string]any{
				"budget_ref": "00000000-0000-0000-0000-000000000000",
				"rate_ref":   "00000000-0000-0000-0000-000000000000",
				"subjects":   []map[string]string{{"kind": "team", "name": "infra"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := harness.DoRequest(t, "POST", tc.path, tc.body)
			if resp.StatusCode != http.StatusBadRequest {
				body := harness.ReadBody(t, resp)
				t.Fatalf("POST %s: status %d, want 400: %s", tc.path, resp.StatusCode, body)
			}
			resp.Body.Close()
		})
	}
}
