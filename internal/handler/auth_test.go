package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

func init() { gin.SetMode(gin.TestMode) }

func TestRequireAuth_ValidToken(t *testing.T) {
	r := gin.New()
	r.GET("/ok", RequireAuth("secret-token"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestRequireAuth_MissingHeader(t *testing.T) {
	r := gin.New()
	r.GET("/ok", RequireAuth("secret-token"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestRequireAuth_WrongToken(t *testing.T) {
	r := gin.New()
	r.GET("/ok", RequireAuth("secret-token"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestRequireAuth_MalformedHeader(t *testing.T) {
	r := gin.New()
	r.GET("/ok", RequireAuth("secret-token"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for _, auth := range []string{"Basic dXNlcjpwYXNz", "Bearer ", "Token secret-token"} {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: expected 401, got %d", auth, w.Code)
		}
	}
}

func TestValidateIngestTenant_Match(t *testing.T) {
	if !ValidateIngestTenant("acme-corp", "acme-corp") {
		t.Fatal("expected match")
	}
}

func TestValidateIngestTenant_Mismatch(t *testing.T) {
	if ValidateIngestTenant("acme-corp", "other-corp") {
		t.Fatal("expected mismatch")
	}
}

func TestValidateIngestTenant_EmptyHeader(t *testing.T) {
	if ValidateIngestTenant("", "acme-corp") {
		t.Fatal("expected rejection when header tenant is empty")
	}
}

// Full ingest round-trip with auth enabled: event tenant must match X-Tenant.
func TestIngest_AuthEnabled_TenantMismatchIs403(t *testing.T) {
	r := gin.New()
	token := "test-token"
	r.POST("/events",
		RequireAuth(token),
		RequireTenant(),
		NewEventsHandler(&fakeStore{}, newFakeKV(0), true).Ingest,
	)

	event := api.CloudEvent{
		SpecVersion: "1.0",
		ID:          "evt-1",
		Source:      "test",
		Type:        "ai.usage",
		Data: api.CloudEventData{
			Identity: api.Identity{User: "alice", Tenant: "other-corp"},
			Resource: map[string]string{"model": "m1"},
		},
	}
	body, _ := json.Marshal(event)

	req := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Tenant", "acme-corp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d (body: %s)", w.Code, w.Body.String())
	}
}

func TestIngest_AuthEnabled_TenantMatchProceeds(t *testing.T) {
	r := gin.New()
	token := "test-token"
	fs := &fakeStore{}
	r.POST("/events",
		RequireAuth(token),
		RequireTenant(),
		NewEventsHandler(fs, newFakeKV(0), true).Ingest,
	)

	event := api.CloudEvent{
		SpecVersion: "1.0",
		ID:          "evt-1",
		Source:      "test",
		Type:        "ai.usage",
		Data: api.CloudEventData{
			Identity: api.Identity{User: "alice", Tenant: "acme-corp"},
			Resource: map[string]string{"model": "m1"},
		},
	}
	body, _ := json.Marshal(event)

	req := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Tenant", "acme-corp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// 204 on success (no charges, no budgets — the event passes validation
	// and settles at 0 BU).
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d (body: %s)", w.Code, w.Body.String())
	}
}

func TestIngest_AuthDisabled_NoHeaderRequired(t *testing.T) {
	r := gin.New()
	fs := &fakeStore{}
	r.POST("/events", NewEventsHandler(fs, newFakeKV(0), false).Ingest)

	event := api.CloudEvent{
		SpecVersion: "1.0",
		ID:          "evt-1",
		Source:      "test",
		Type:        "ai.usage",
		Data: api.CloudEventData{
			Identity: api.Identity{User: "alice", Tenant: "acme-corp"},
			Resource: map[string]string{"model": "m1"},
		},
	}
	body, _ := json.Marshal(event)

	req := httptest.NewRequest(http.MethodPost, "/events", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d (body: %s)", w.Code, w.Body.String())
	}
}
