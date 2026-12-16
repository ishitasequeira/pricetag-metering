package harness

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/opendatahub-io/ai-metering-service/internal/admission"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
	goredis "github.com/redis/go-redis/v9"
)

type BudgetSpec struct {
	Limit   int64
	Overage map[string]any
}

// AdmissionTest drives one scenario against a uniquely-named model, so each
// test's resource hash — and therefore its admission keys — cannot collide
// with other tests or previous runs.
type AdmissionTest struct {
	BudgetIDs []string
	RateID    string
	Client    *goredis.Client
	resource  map[string]string
}

// NewAdmissionTest creates a rate for the given model and one budget +
// tenant-subject policy per budget spec, all matching that model.
func NewAdmissionTest(t *testing.T, model string, budgets ...BudgetSpec) *AdmissionTest {
	t.Helper()
	return NewAdmissionTestForSubjects(t, model,
		[]map[string]string{{"kind": "tenant", "name": Tenant}}, budgets...)
}

// NewAdmissionTestForSubjects is NewAdmissionTest with explicit policy
// subjects; every budget gets a policy subjecting all of them.
func NewAdmissionTestForSubjects(t *testing.T, model string, subjects []map[string]string, budgets ...BudgetSpec) *AdmissionTest {
	t.Helper()
	resource := map[string]string{"model": model, "provider": "test"}

	resp := DoRequest(t, "POST", "/api/v1/rates", map[string]any{
		"name": model + "-rate",
		"items": []map[string]any{
			{"resource": map[string]string{"model": model}, "costs": map[string]int64{"input_tokens": 3}},
		},
	})
	RequireStatus(t, resp, http.StatusCreated)
	var rateCreated map[string]any
	JSONUnmarshal(t, ReadBody(t, resp), &rateCreated)
	rateID := rateCreated["metadata"].(map[string]any)["id"].(string)

	at := &AdmissionTest{Client: RedisClient(t), resource: resource, RateID: rateID}
	for i, b := range budgets {
		resp = DoRequest(t, "POST", "/api/v1/budgets", map[string]any{
			"name":            fmt.Sprintf("%s-budget-%d", model, i),
			"limit":           b.Limit,
			"period_start":    "2026-11-01T00:00:00Z",
			"period_duration": "P1M",
			"renewal_type":    "drain",
		})
		RequireStatus(t, resp, http.StatusCreated)
		var budgetCreated map[string]any
		JSONUnmarshal(t, ReadBody(t, resp), &budgetCreated)
		budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)

		policy := map[string]any{
			"budget_ref": budgetID,
			"rate_ref":   rateID,
			"subjects":   subjects,
		}
		if b.Overage != nil {
			policy["overage"] = b.Overage
		}
		resp = DoRequest(t, "POST", "/api/v1/budget_policies", policy)
		RequireStatus(t, resp, http.StatusCreated)

		at.BudgetIDs = append(at.BudgetIDs, budgetID)
	}

	// Clear the flags this test may write so assertions start from a known
	// state regardless of what previous runs left behind.
	at.ClearFlag("tenant", Tenant)
	at.ClearFlag("user", "alice")
	at.ClearFlag("user", "bob")
	at.ClearFlag("user", "carol")
	at.ClearFlag("group", "engineering")
	at.ClearFlag("group", "data-science")
	at.ClearFlag("organization", "research")
	return at
}

func (at *AdmissionTest) BalanceKey(i int) string {
	return admission.BuildBalanceKey(Tenant, at.BudgetIDs[i])
}

func (at *AdmissionTest) FlagKeyFor(kind, name string) string {
	return at.FlagKeyForOrg(kind, name, "")
}

func (at *AdmissionTest) FlagKeyForOrg(kind, name, organization string) string {
	return admission.BuildAdmissionKey(Tenant, api.Subject{Kind: api.SubjectKind(kind), Name: name}, at.resource, organization)
}

func (at *AdmissionTest) ClearFlag(kind, name string) {
	at.Client.Del(context.Background(), at.FlagKeyFor(kind, name))
}

func (at *AdmissionTest) IngestEvent(t *testing.T, eventID string, identity map[string]any, resource map[string]string, inputTokens int64) {
	t.Helper()
	// Event time is now-based so usage queries with relative ranges (e.g.
	// range=30d, whose upper bound is the current time) always include it.
	resp := DoRequest(t, "POST", "/api/v1/events", map[string]any{
		"specversion":     "1.0",
		"id":              eventID,
		"source":          "praxis/e2e-test",
		"type":            "io.opendatahub.aigateway.usage.v1",
		"time":            time.Now().UTC().Format(time.RFC3339),
		"datacontenttype": "application/json",
		"data": map[string]any{
			"request_id": "req-" + eventID,
			"identity":   identity,
			"resource":   resource,
			"usage":      map[string]int64{"input_tokens": inputTokens},
		},
	})
	RequireStatus(t, resp, http.StatusNoContent)
}

func (at *AdmissionTest) IngestAs(t *testing.T, eventID string, identity map[string]any, inputTokens int64) {
	t.Helper()
	at.IngestEvent(t, eventID, identity, at.resource, inputTokens)
}

func (at *AdmissionTest) Ingest(t *testing.T, eventID string, inputTokens int64) {
	t.Helper()
	at.IngestAs(t, eventID, map[string]any{"user": "alice", "tenant": Tenant}, inputTokens)
}

func (at *AdmissionTest) ExpectBalance(t *testing.T, i int, want int64) {
	t.Helper()
	key := at.BalanceKey(i)
	if got := RedisGet(t, at.Client, key); got != fmt.Sprintf("%d", want) {
		t.Fatalf("balance %s: expected %d, got %s", key, want, got)
	}
}

func (at *AdmissionTest) ExpectFlag(t *testing.T, want string) {
	t.Helper()
	at.ExpectFlagFor(t, "tenant", Tenant, want)
}

func (at *AdmissionTest) ExpectFlagFor(t *testing.T, kind, name, want string) {
	t.Helper()
	at.ExpectFlagForOrg(t, kind, name, "", want)
}

func (at *AdmissionTest) ExpectFlagForOrg(t *testing.T, kind, name, organization, want string) {
	t.Helper()
	key := at.FlagKeyForOrg(kind, name, organization)
	if got := RedisGet(t, at.Client, key); got != want {
		t.Fatalf("admission flag %s: expected %s, got %s", key, want, got)
	}
}

func (at *AdmissionTest) ExpectFlagAbsent(t *testing.T, kind, name string) {
	t.Helper()
	key := at.FlagKeyFor(kind, name)
	err := at.Client.Get(context.Background(), key).Err()
	if err == nil {
		t.Fatalf("admission flag %s: expected absent, got %q", key, RedisGet(t, at.Client, key))
	}
	if !errors.Is(err, goredis.Nil) {
		t.Fatalf("admission flag %s: expected absent, got error %v", key, err)
	}
}

// ExpectUsageCount asserts how many usage events were recorded for the given
// model — 0 means an unmatched event left no trace in the ledger.
func ExpectUsageCount(t *testing.T, model string, want int) {
	t.Helper()
	resp := DoRequest(t, "GET", "/api/v1/usage?range=30d&group_by=model", nil)
	RequireStatus(t, resp, http.StatusOK)
	var result struct {
		Data []struct {
			Dimensions map[string]string `json:"dimensions"`
			Requests   int               `json:"requests"`
		} `json:"data"`
	}
	JSONUnmarshal(t, ReadBody(t, resp), &result)
	for _, row := range result.Data {
		if row.Dimensions["model"] == model {
			if row.Requests != want {
				t.Fatalf("usage for model %s: expected %d requests, got %d", model, want, row.Requests)
			}
			return
		}
	}
	if want != 0 {
		t.Fatalf("expected %d usage rows for model %s, found none", want, model)
	}
}
