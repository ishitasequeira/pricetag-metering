package harness

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Cross-language check: the admission flags the Go service writes to Redis are
// read back through the metering-admission Rust crate — the same crate Praxis
// embeds — via its admission-check CLI harness. Each test drives the service
// through the API exactly like the admission tests, then asserts the crate's
// folded decision matches the flags the Go side computed. Any drift between
// the two key computations (resource hash, key shape, state values) fails
// here.
//
// Requires cargo in PATH. A missing toolchain fails the test rather than
// skipping it: this is the only check that the Go writer and the Rust reader
// agree, so a silent pass would hide the one contract nothing else covers.

var (
	crateBinOnce sync.Once
	crateBinPath string
	crateBinErr  error
)

// admissionCheckBin builds the crate's CLI harness once per test run and
// returns its path.
func admissionCheckBin(t *testing.T) string {
	t.Helper()
	crateBinOnce.Do(func() {
		if _, err := exec.LookPath("cargo"); err != nil {
			crateBinErr = fmt.Errorf("cargo not found in PATH (required by the admission crate tests): %w", err)
			return
		}
		// Resolve the crate from this source file so the path does not depend
		// on the test binary's working directory.
		_, thisFile, _, ok := runtime.Caller(0)
		if !ok {
			crateBinErr = fmt.Errorf("cannot locate harness source file")
			return
		}
		dir := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "metering-admission")
		cmd := exec.Command("cargo", "build", "--example", "admission-check")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			crateBinErr = fmt.Errorf("cargo build: %v\n%s", err, out)
			return
		}
		crateBinPath = filepath.Join(dir, "target", "debug", "examples", "admission-check")
	})
	if crateBinErr != nil {
		t.Fatalf("admission crate e2e failed: %v", crateBinErr)
	}
	return crateBinPath
}

// CrateIdentity is the caller identity handed to the crate — the same fields
// the service's event identity carries.
type CrateIdentity struct {
	User         string
	Groups       []string
	Organization string
}

// crateCheck runs the crate's harness against the stack's Redis for the
// test's resource and returns its folded decision: "allow", "over" or "deny".
func crateCheck(t *testing.T, at *AdmissionTest, id CrateIdentity) string {
	t.Helper()

	args := []string{"--url", RedisURL(), "--tenant", Tenant}
	if id.User != "" {
		args = append(args, "--user", id.User)
	}
	for _, group := range id.Groups {
		args = append(args, "--group", group)
	}
	if id.Organization != "" {
		args = append(args, "--org", id.Organization)
	}
	for k, v := range at.resource {
		args = append(args, "--resource", k+"="+v)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, admissionCheckBin(t), args...).Output()
	if err != nil {
		t.Fatalf("admission-check: %v\n%s", err, out)
	}
	result := strings.TrimSpace(string(out))
	switch result {
	case "allow", "over", "deny":
		return result
	default:
		t.Fatalf("admission-check: unexpected output %q", result)
		return ""
	}
}

// ExpectCrate asserts the crate's decision for the given identity.
func ExpectCrate(t *testing.T, at *AdmissionTest, id CrateIdentity, want string) {
	t.Helper()
	if got := crateCheck(t, at, id); got != want {
		t.Fatalf("crate decision for %+v: expected %s, got %s", id, want, got)
	}
}
