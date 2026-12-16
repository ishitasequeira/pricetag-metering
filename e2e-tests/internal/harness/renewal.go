package harness

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/opendatahub-io/ai-metering-service/internal/admission"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
	goredis "github.com/redis/go-redis/v9"
)

// RenewalFixture is one model, rate, budget, and tenant-subject policy, plus
// the Redis handles for the budget's derived state.
type RenewalFixture struct {
	BalanceKey string
	resource   map[string]string
	Client     *goredis.Client
}

// IngestAt ingests one event as alice at the given event time; the event
// time decides which period the charge lands in.
func (rf *RenewalFixture) IngestAt(t *testing.T, eventID string, eventTime time.Time, inputTokens int64) {
	t.Helper()
	resp := DoRequest(t, "POST", "/api/v1/events", map[string]any{
		"specversion":     "1.0",
		"id":              eventID,
		"source":          "praxis/e2e-test",
		"type":            "io.opendatahub.aigateway.usage.v1",
		"time":            eventTime.Format(time.RFC3339),
		"datacontenttype": "application/json",
		"data": map[string]any{
			"request_id": "req-" + eventID,
			"identity":   map[string]any{"user": "alice", "tenant": Tenant},
			"resource":   rf.resource,
			"usage":      map[string]int64{"input_tokens": inputTokens},
		},
	})
	RequireStatus(t, resp, http.StatusNoContent)
}

func (rf *RenewalFixture) FlagKey() string {
	return admission.BuildAdmissionKey(Tenant, api.Subject{Kind: api.SubjectKindTenant, Name: Tenant}, rf.resource, "")
}

func (rf *RenewalFixture) ExpectBalance(t *testing.T, want int64) {
	t.Helper()
	if got := RedisGet(t, rf.Client, rf.BalanceKey); got != fmt.Sprintf("%d", want) {
		t.Fatalf("balance %s: expected %d, got %s", rf.BalanceKey, want, got)
	}
}

func (rf *RenewalFixture) ExpectFlag(t *testing.T, want string) {
	t.Helper()
	if got := RedisGet(t, rf.Client, rf.FlagKey()); got != want {
		t.Fatalf("admission flag %s: expected %s, got %s", rf.FlagKey(), want, got)
	}
}

// RenewalHealth is the renewal block of the /health payload.
type RenewalHealth struct {
	LastSweepAt       time.Time `json:"last_sweep_at"`
	Interval          string    `json:"interval"`
	LastReconcileAt   time.Time `json:"last_reconcile_at"`
	ReconcileInterval string    `json:"reconcile_interval"`
}

func GetRenewalHealth(t *testing.T) RenewalHealth {
	t.Helper()
	resp := DoRequest(t, "GET", "/health", nil)
	RequireStatus(t, resp, http.StatusOK)
	var h struct {
		Renewal RenewalHealth `json:"renewal"`
	}
	JSONUnmarshal(t, ReadBody(t, resp), &h)
	return h.Renewal
}

// WaitForSweep waits until the renewal loop has run a sweep after the given
// baseline. Call it with a baseline read after the test's setup (budgets
// created, events ingested): the waited-for sweep then observes the final
// ledger state, and the assertions that follow are deterministic — a sweep
// that already ran before the baseline does not count, since it may have
// renewed from incomplete setup.
func WaitForSweep(t *testing.T, baseline time.Time) {
	t.Helper()
	health := GetRenewalHealth(t)
	interval, err := time.ParseDuration(health.Interval)
	if err != nil {
		t.Fatalf("parse sweep interval %q from /health: %v", health.Interval, err)
	}

	// One tick plus a margin for the sweep's own work.
	deadline := time.Now().Add(interval + 15*time.Second)
	for {
		if GetRenewalHealth(t).LastSweepAt.After(baseline) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("renewal loop did not sweep within its interval (%s) plus margin — last sweep at %s",
				interval, baseline)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// WaitForReconcile waits until the reconcile loop has run a pass after the
// given baseline. Skips the test when the configured reconcile interval is
// too slow for an e2e wait — run the stack with a small
// renewal.reconcileInterval to enable reconcile coverage.
func WaitForReconcile(t *testing.T, baseline time.Time) {
	t.Helper()
	health := GetRenewalHealth(t)
	interval, err := time.ParseDuration(health.ReconcileInterval)
	if err != nil {
		t.Fatalf("parse reconcile interval %q from /health: %v", health.ReconcileInterval, err)
	}
	if interval > time.Minute {
		// Not a skip: recovery after Redis loss is the contract this test
		// exists to prove, and a green run without it hides a broken rebuild.
		t.Fatalf("reconcile interval %s is too slow for an e2e wait; run the stack with renewal.reconcileInterval under a minute (the compose config uses 10s)", interval)
	}

	// One interval plus a margin for the reconcile pass's own work.
	deadline := time.Now().Add(interval + 30*time.Second)
	for {
		if GetRenewalHealth(t).LastReconcileAt.After(baseline) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("reconcile loop did not run within its interval (%s) plus margin — last reconcile at %s",
				interval, baseline)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// NewRenewalFixture creates the model/rate/budget/policy set for one
// renewal scenario. The budget's anchor is back-dated so its first boundary
// (anchor + PT120S) is already due and the next one is ~2 minutes out.
func NewRenewalFixture(t *testing.T, model, renewalType string, limit int64, maxCarry *int64, deductOverage bool) *RenewalFixture {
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

	anchor := time.Now().UTC().Add(-130 * time.Second)
	budget := map[string]any{
		"name":            model + "-budget",
		"limit":           limit,
		"period_start":    anchor.Format(time.RFC3339),
		"period_duration": "PT120S",
		"renewal_type":    renewalType,
	}
	if maxCarry != nil {
		budget["max_carry"] = *maxCarry
	}
	resp = DoRequest(t, "POST", "/api/v1/budgets", budget)
	RequireStatus(t, resp, http.StatusCreated)
	var budgetCreated map[string]any
	JSONUnmarshal(t, ReadBody(t, resp), &budgetCreated)
	budgetID := budgetCreated["metadata"].(map[string]any)["id"].(string)

	resp = DoRequest(t, "POST", "/api/v1/budget_policies", map[string]any{
		"budget_ref":     budgetID,
		"rate_ref":       rateID,
		"subjects":       []map[string]string{{"kind": "tenant", "name": Tenant}},
		"deduct_overage": deductOverage,
	})
	RequireStatus(t, resp, http.StatusCreated)

	return &RenewalFixture{
		BalanceKey: admission.BuildBalanceKey(Tenant, budgetID),
		resource:   resource,
		Client:     RedisClient(t),
	}
}

func Int64Ptr(v int64) *int64 { return &v }
