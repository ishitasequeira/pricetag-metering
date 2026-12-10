package balance

import (
	"context"
	"errors"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/internal/admission"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
	"github.com/opendatahub-io/ai-metering-service/internal/store"
)

type failingFlagStore struct {
	*fakeKeyStore
	readErr   error
	writeErr  error
	deleteErr error
}

func (f *failingFlagStore) GetKey(ctx context.Context, tenant, key string) (string, error) {
	if f.readErr != nil {
		return "", f.readErr
	}
	return f.fakeKeyStore.GetKey(ctx, tenant, key)
}

func (f *failingFlagStore) SetKey(ctx context.Context, tenant, key, value string) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	return f.fakeKeyStore.SetKey(ctx, tenant, key, value)
}

func (f *failingFlagStore) DeleteKey(ctx context.Context, tenant, key string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.fakeKeyStore.DeleteKey(ctx, tenant, key)
}

func TestRecomputeTargetsDeletesStaleFlag(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	subject := api.Subject{Kind: api.SubjectKindUser, Name: "alice"}
	key := admission.BuildAdmissionKey(tenantID, subject, resource, "")
	kv := newFakeKeyStore()
	kv.data[key] = string(admission.StateDeny)
	targets := []store.ChargeTarget{{Identity: api.Identity{User: "alice", Tenant: tenantID}, Resource: resource}}
	s := &fakeRenewalStore{rates: map[string]*api.RateResource{}}

	if err := RecomputeTargets(context.Background(), s, kv, tenantID, targets, []api.Subject{subject}); err != nil {
		t.Fatal(err)
	}
	if _, exists := kv.data[key]; exists {
		t.Fatal("stale deny flag remains after its policy was removed")
	}
	if !kv.deleted[key] {
		t.Fatal("stale flag was not explicitly deleted")
	}
}

func TestRecomputeTargetsKeepsFlagStillOwnedByPolicy(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	subject := api.Subject{Kind: api.SubjectKindUser, Name: "alice"}
	policy := api.BudgetPolicyResource{Spec: api.BudgetPolicy{
		BudgetRef: "b1", RateRef: "rate-1", Subjects: []api.Subject{subject},
	}}
	s, kv := recomputeFixture(t, map[string]int64{"b1": -1}, []api.BudgetPolicyResource{policy})
	key := admission.BuildAdmissionKey(tenantID, subject, resource, "")
	kv.data[key] = string(admission.StateAllow)
	targets := []store.ChargeTarget{{Identity: api.Identity{User: "alice", Tenant: tenantID}, Resource: resource}}

	if err := RecomputeTargets(context.Background(), s, kv, tenantID, targets, []api.Subject{subject}); err != nil {
		t.Fatal(err)
	}
	if kv.deleted[key] {
		t.Fatal("flag still owned by another policy was deleted")
	}
	if got := kv.data[key]; got != string(admission.StateDeny) {
		t.Fatalf("flag = %q, want deny from remaining policy", got)
	}
}

func TestFlagStorageErrorsStopRecompute(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	subject := api.Subject{Kind: api.SubjectKindUser, Name: "alice"}
	key := admission.BuildAdmissionKey(tenantID, subject, resource, "")
	targets := []store.ChargeTarget{{Identity: api.Identity{User: "alice", Tenant: tenantID}, Resource: resource}}
	wantErr := errors.New("redis unavailable")

	for _, tc := range []struct {
		name string
		kv   *failingFlagStore
	}{
		{"read", &failingFlagStore{fakeKeyStore: newFakeKeyStore(), readErr: wantErr}},
		{"write", &failingFlagStore{fakeKeyStore: newFakeKeyStore(), writeErr: wantErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := writeFlagStates(context.Background(), tc.kv, tenantID, map[string]admission.State{key: admission.StateDeny})
			if !errors.Is(err, wantErr) {
				t.Fatalf("error = %v, want Redis failure", err)
			}
			if _, exists := tc.kv.data[key]; exists {
				t.Fatal("failed flag operation changed stored state")
			}
		})
	}

	kv := &failingFlagStore{fakeKeyStore: newFakeKeyStore(), deleteErr: wantErr}
	kv.data[key] = string(admission.StateDeny)
	s := &fakeRenewalStore{rates: map[string]*api.RateResource{}}
	if err := RecomputeTargets(context.Background(), s, kv, tenantID, targets, []api.Subject{subject}); !errors.Is(err, wantErr) {
		t.Fatalf("delete error = %v, want Redis failure", err)
	}
	if got := kv.data[key]; got != string(admission.StateDeny) {
		t.Fatalf("failed delete changed flag to %q", got)
	}
}

func TestRecomputeFlagRejectsUnreadableBalance(t *testing.T) {
	resource := map[string]string{"model": "m1"}
	subject := api.Subject{Kind: api.SubjectKindUser, Name: "alice"}
	policy := api.BudgetPolicyResource{Spec: api.BudgetPolicy{
		BudgetRef: "b1", RateRef: "rate-1", Subjects: []api.Subject{subject},
	}}
	s, baseKV := recomputeFixture(t, map[string]int64{"b1": -1}, []api.BudgetPolicyResource{policy})
	flagKey := admission.BuildAdmissionKey(tenantID, subject, resource, "")
	baseKV.data[flagKey] = string(admission.StateDeny)
	identity := api.Identity{User: "alice", Tenant: tenantID}
	wantErr := errors.New("redis unavailable")

	for _, tc := range []struct {
		name string
		kv   *failingFlagStore
	}{
		{"read failure", &failingFlagStore{fakeKeyStore: baseKV, readErr: wantErr}},
		{"invalid balance", &failingFlagStore{fakeKeyStore: newFakeKeyStore()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "invalid balance" {
				tc.kv.data[admission.BuildBalanceKey(tenantID, "b1")] = "not-a-number"
				tc.kv.data[flagKey] = string(admission.StateDeny)
			}
			err := recomputeFlag(context.Background(), s, tc.kv, tenantID, identity, resource)
			if err == nil {
				t.Fatal("unreadable balance must fail recompute")
			}
			if tc.name == "read failure" && !errors.Is(err, wantErr) {
				t.Fatalf("error = %v, want Redis failure", err)
			}
			if got := tc.kv.data[flagKey]; got != string(admission.StateDeny) {
				t.Fatalf("admission flag changed to %q after balance failure", got)
			}
			if tc.kv.written[flagKey] {
				t.Fatal("admission flag was written after balance failure")
			}
		})
	}
}
