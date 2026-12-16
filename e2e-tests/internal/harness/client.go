// Package harness holds the shared plumbing for the e2e suite: HTTP helpers
// against the running service, Redis access, and the fixtures each scenario
// builds on. It is imported by the tier packages (tier1, tier2, tier3), which
// hold only test functions.
package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

const (
	DefaultBaseURL = "http://localhost:8080"

	// Tenant is the tenant every scenario runs under. Tests that need
	// isolation use unique model and budget names instead.
	Tenant = "acme-corp"
)

// BaseURL is the service the suite targets.
func BaseURL() string {
	if u := os.Getenv("METERING_SERVICE_URL"); u != "" {
		return u
	}
	return DefaultBaseURL
}

func DoRequest(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	return DoRequestTenant(t, method, path, body, Tenant)
}

func DoRequestTenant(t *testing.T, method, path string, body any, tenantID string) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(newRequest(t, method, path, body, tenantID))
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func DoRequestWithHeaders(t *testing.T, method, path string, body any, headers map[string]string) *http.Response {
	t.Helper()
	req := newRequest(t, method, path, body, Tenant)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func newRequest(t *testing.T, method, path string, body any, tenantID string) *http.Request {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, BaseURL()+path, r)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant", tenantID)
	return req
}

func ReadBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b
}

func RequireStatus(t *testing.T, resp *http.Response, expected int) {
	t.Helper()
	if resp.StatusCode != expected {
		body := ReadBody(t, resp)
		t.Fatalf("expected status %d, got %d: %s", expected, resp.StatusCode, string(body))
	}
}

func JSONUnmarshal(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
}
