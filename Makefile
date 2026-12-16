.PHONY: fmt test test-rust e2e test-e2e test-e2e-tier1 test-e2e-tier2 test-e2e-tier3 rust-build rust-release run e2e-up e2e-down

# Format Go and Rust sources in place. gofmt is a no-op on clean files, so
# `make fmt` is safe to run repeatedly; rustfmt via cargo fmt likewise.
fmt:
	gofmt -w .
	cargo fmt --manifest-path metering-admission/Cargo.toml

# Unit tests (excludes e2e tests that require a running server)
test:
	go test -race $(shell go list ./... | grep -v /e2e-tests)

# Rust admission crate: unit tests (key vectors against the Go
# implementation, fold semantics, CLI harness compile)
test-rust:
	@command -v cargo >/dev/null 2>&1 || { echo 'cargo is required for the Rust unit-test gate' >&2; exit 1; }
	cargo test --manifest-path metering-admission/Cargo.toml

# Rust admission crate: build the library and examples. --examples
# includes the admission-check CLI harness the e2e suite invokes; the
# Go e2e tests also build it themselves (skipping when cargo is
# missing), so this target is a convenience, not a prerequisite.
rust-build:
	cargo build --manifest-path metering-admission/Cargo.toml --examples

# Rust admission crate: optimized release build (library + examples).
# The e2e harness lands in metering-admission/target/release/examples/
# admission-check.
rust-release:
	cargo build --manifest-path metering-admission/Cargo.toml --release --examples

# E2E tests. -count=1 is required: these tests depend on a running
# Metering Service, PostgreSQL, and Redis, none of which are part of
# the test binary's cache key. Without it, `go test` replays a stale
# cached result and never hits the server.
#
# Tiers: 1 = core enforcement (settle, balance, flags, crate read),
# 2 = reporting, query and management surface, 3 = negative and
# failure-recovery cases. Each package cleans the shared stack before and
# after its run, so the tiers must run one at a time — hence -p 1.
#
# The targets below assume the stack and service are already up; CI and a
# from-scratch local run should use `make e2e`, which provisions both.

# One command from nothing: stack up, service up, all tiers, teardown.
e2e:
	./hack/e2e-run.sh all
test-e2e:
	go test -p 1 ./e2e-tests/tier1/ ./e2e-tests/tier2/ ./e2e-tests/tier3/ -count=1 -v
test-e2e-tier1:
	go test ./e2e-tests/tier1/ -count=1 -v
test-e2e-tier2:
	go test ./e2e-tests/tier2/ -count=1 -v
test-e2e-tier3:
	go test ./e2e-tests/tier3/ -count=1 -v

# Run the service locally against .local/config.yaml
run:
	go run ./cmd/metering-service --config-dir .local --debug

# Local e2e stack (deploy/compose.yaml). See "Local e2e stack" in the README.
e2e-up:
	docker compose -f deploy/compose.yaml up -d --wait

# Down drops the volumes, so the next e2e-up starts from an empty database.
e2e-down:
	docker compose -f deploy/compose.yaml down -v
