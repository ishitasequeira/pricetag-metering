# AI Metering Service testing requirements

This document tracks the testing responsibilities for RHAI-58859 on the `v2`
branch. The existing Go E2E suite exercises the service with PostgreSQL and
Redis; a separate Python suite must prove that the ODH deployment and request
path work together. The two suites should not duplicate the same behavior.

## Ownership boundary

| Owner | Responsibilities to test |
| --- | --- |
| Metering service team | Service APIs, CloudEvent ingestion, event-time pricing, idempotent settlement, balances, admission flag writes, renewal, reconciliation, and metrics. Own the Go unit, handler, and live-stack E2E tests in this repository. |
| Admission crate and Redis teams | Redis key compatibility with the service, identity and resource matching, state folding, read failures, and admission performance under load. Coordinate failure and load scenarios with the Redis team. |
| AI Gateway Operator (AGO) team | Module CRD schema and reconciliation, metering Deployment, Service and monitoring resources, readiness, cleanup, and upgrades. AGO owns the `AIGateway` module CR, not DSC or DSCI. |
| AI Gateway Controller (AGC) team | Per-tenant metering opt-in, Praxis admission configuration, and delivery of the read-only Redis credential to the tenant gateway. |
| ODH platform operator team | DSC/DSCI/platform CR lifecycle, deployment of AGO and its ServiceAccount/RBAC, environment injection, and aggregation of module status. |
| MaaS component maintainers (`opendatahub-tests`) | Python cluster-level product E2E under `tests/ai_gateway/models_as_a_service/metering/`, including fixtures, markers, and cross-component assertions. |
| QE and DevTestOps | Components-Testing pipeline onboarding and execution against nightlies and release candidates. Confirm whether ATRIS runs the suite and who owns its configuration. |

The metering workload is planned as an AGO sub-component, rather than a
separate metering module operator. AGO's deployment and AGC's per-tenant wiring
are not in this repository; each team's controller tests belong with its code.
Product E2E should verify their boundary without repeating controller unit tests.

## Coverage matrix

| Level | Contract | Current evidence | Remaining work |
| --- | --- | --- | --- |
| Unit | Rate matching, BU arithmetic, policy resolution, period renewal, and admission flag computation | `internal/accounting/accounting_test.go`, `internal/balance/renewal_test.go`, `internal/balance/flags_test.go`, `internal/period/period_test.go` | Add event-time rate selection and arithmetic overflow cases when the rate-history contract is settled. The focused flag tests cover stale-key deletion and storage failures; renewal tests cover folding and rebuild. |
| Functional | Event validation, budget and rate management, usage queries, and utilization | `internal/handler/events_test.go`, `internal/handler/rates_test.go`, `internal/handler/budget_policies_test.go`, `internal/handler/budgets_test.go`, `internal/handler/usage_test.go`, `internal/handler/utilization_test.go`, `e2e-tests/tier2/mgmt_test.go`, `e2e-tests/tier2/usage_test.go` | Budget CRUD, limit-change re-derivation, utilization math, and `QueryMe` tenant/identity scoping have direct handler tests. Add other failure cases when their API contracts are defined. |
| Integration | One CloudEvent produces one durable charge and one balance decrement; replay produces neither; the Go writer and Rust reader agree on keys and states | `internal/handler/events_test.go`, `e2e-tests/tier1/admission_test.go`, `e2e-tests/tier1/crate_test.go` | Add concurrent duplicate-delivery coverage with PostgreSQL and Redis. Treat a missing Cargo toolchain as a failed admission-contract gate, not a passing skip. |
| Negative and failure | Invalid requests and tenant isolation fail as specified; database and Redis failures do not silently corrupt accounting or admission state | `e2e-tests/tier3/` covers a missing `X-Tenant` on every management route, tenant isolation across rates, budgets, and policies, create-time validation, and an ingest without a tenant header; `tier2/delete_test.go` covers delete of a missing object and a budget still in use; `tier1/concurrency_test.go` covers concurrent duplicate delivery | Add negative usage counts and negative rate costs (ADR line 372 requires rejecting both, and nothing asserts it); inject PostgreSQL failure during ingest and Redis flush/reconnect or read failure. Agree on fail-open/fail-closed behavior with the admission and Redis owners before locking assertions. |
| Regression | Exact-limit, soft overage, multiple budgets, renewal, and Redis balance rebuild | `e2e-tests/tier1/admission_test.go`, `e2e-tests/tier1/renewal_test.go`, `internal/balance/renewal_test.go` | Add restart/upgrade, late or out-of-order event pricing, and recovery scenarios once deployment and replay contracts are defined. |
| In-repository E2E (Go) | A live service settles an event, updates balance and flags, and the Rust admission reader sees the resulting state | `e2e-tests/tier*/` against the service, PostgreSQL, and Redis | Add concurrent delivery and failure-injection cases. Keep this suite independent of DSC and cluster deployment. |
| Product E2E (cluster, Python) | DSC enables metering; AGO deploys the service; tenant opt-in configures Praxis; inference emits usage through the collector; metering prices it; the next admission read reflects the result; disabling cleans up owned resources | Not yet written in `opendatahub-tests` | Add `tests/ai_gateway/models_as_a_service/metering/` with tenant, subscription, budget, and policy fixtures. Cover budget-exhaustion denial, `over` behavior, usage and charge reporting, monitoring scrape, and cleanup. Use `tier1` for core enforcement, `tier2` for reporting, and `tier3` for negative/failure cases; confirm markers with suite owners. |
| Performance and load | Management APIs retain acceptable latency and throughput; admission reads remain fast and reliable with concurrent tenants and Redis pressure | No dedicated performance/load suite identified | Define workload sizes and latency/error budgets with service, AGC, and Redis owners. Load-test budget/rate/usage APIs and the admission read path separately; record results against a repeatable baseline. |
| Observability | `/metrics` reflects ingest outcomes, usage lag, flag updates, budget state, and spend | `internal/metrics/metrics_test.go`, `e2e-tests/tier2/metrics_test.go` | RHAI-58857 should add an AGO-managed ServiceMonitor with `monitoring.opendatahub.io/scrape: "true"`; the cluster suite must verify discovery and a successful scrape. |

The Go suite proves service accounting and the admission reader contract without
a cluster. The Python suite proves the cross-component path from DSC through AGO,
AGC, gateway, collector, metering, and admission. Keep each assertion in the
lowest layer that can prove it, and use the product suite for the boundaries.

## E2E conventions

Following the naming kserve uses, the Go suite is **FVT**, not product E2E: it
proves the service and its data stores, not an installed product. Product E2E
lives in the Python suite listed in the ownership table.

```
e2e-tests/
  internal/harness/   shared helpers (HTTP, Redis, fixtures). No tests.
  tier1/              core enforcement
  tier2/              reporting, query and management surface
  tier3/              negative and failure-recovery cases
  resources/          fixture data
```

- **The directory is the marker.** A tier is a Go package, so tests carry no
  tier prefix in their names.
- **tier1** asserts the path that decides spend: an event settles, the balance
  moves, the flag changes, and the Rust crate reads the same state.
- **tier2** covers the reporting and management APIs: rates, budgets, policies,
  usage queries, catalog, metrics.
- **tier3** covers negative and failure cases: missing or mismatched identity,
  tenant isolation, unmatched events, and recovery after Redis loss.

All three run on every PR; the split exists so a failure is attributable and a
developer can run one slice locally, not to schedule them differently.
- **Missing prerequisites fail, they do not skip.** A test that cannot run
  because cargo or the stack is absent is a red run, not a green one — a
  passing skip hides the contract it was meant to prove.
- Each package cleans the shared stack before and after its run, so the tiers
  must not execute concurrently: `make test-e2e` passes `-p 1`.

```bash
make e2e                # provisions the stack, runs every tier, tears down
make test-e2e           # every tier against a stack that is already up
make test-e2e TIER=tier1  # one tier
```

Anything needing DSC, the AIGateway metering sub-component, tenant opt-in,
Praxis or the collector belongs in the product suite, not here: this layer must
keep working on a metering-only install.

## Execution and pipeline gates

1. Every PR targeting `v2` runs `make test` (Go unit and handler tests with
   `-race`) and `make test-rust` (admission crate unit tests). A failed test or
   missing Cargo toolchain fails the workflow. Rust's `cargo test` does not use
   Go's `-race` option. The `test` status must also be a required check in the
   effective `v2` repository rules for a failed workflow to block merging.
   That repository setting requires a maintainer with ruleset permissions; it
   is not configured by this code change.
2. Run `make test-e2e` against a disposable service, PostgreSQL, and Redis or
   Valkey. The target uses `-count=1` because these tests depend on live state
   outside the Go test cache. The crate E2E tests require Cargo.
3. Run the Python product suite on a cluster with the AGO/AGC metering deployment
   and collector integration. Record the image under test and keep Go and Python
   ownership separate.
4. Run all three live-stack e2e tiers on every PR. The compose stack
   provisions itself and the whole suite completes in about a minute, so
   there is nothing to defer to a nightly run — and no nightly pipeline exists
   for this repository yet. The tiers exist so a failure is attributable and a
   developer can run just the relevant slice locally, not to schedule them
   differently. Run the cluster-level Python product E2E on a cluster, and
   onboard both suites to the RHOAI Components-Testing pipeline for nightlies
   and release candidates. Record test commands, dependencies, timeouts,
   owners, and result artifact locations; confirm ATRIS integration.
5. Publish JUnit results and diagnostic logs for failures, with credentials and
   personal usage data removed. Demonstrate a passing nightly and release
   candidate run before considering pipeline onboarding complete.

The `v2` branch has Konflux build PipelineRuns under `.tekton/`, but no
Components-Testing configuration identified yet. The existing `Makefile`
supplies test commands; product-suite registration and execution against
release images remain separate onboarding work.

## Open dependencies

- Track AGO's metering deployment and AGC's tenant admission integration work
  as their implementation tickets are created.
- Confirm the final pricing-at-event-time, tenant opt-in, credential, and
  admission failure contracts before writing tests that freeze those semantics.
- Identify the Components-Testing configuration, nightly and release candidate
  image references, and ATRIS ownership with QE and DevTestOps.
