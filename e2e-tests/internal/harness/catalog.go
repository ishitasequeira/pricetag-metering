package harness

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

func ListCatalogRates(t *testing.T, query string) api.Listing[api.ResourceCatalogRate] {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, BaseURL()+"/api/v1/catalog-rates?"+query, nil)
	req.Header.Set("X-Tenant", Tenant)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list catalog rates: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list catalog rates (?%s): status %d: %s", query, resp.StatusCode, body)
	}
	var listing api.Listing[api.ResourceCatalogRate]
	if err := json.Unmarshal(body, &listing); err != nil {
		t.Fatalf("unmarshal catalog listing: %v", err)
	}
	return listing
}

func GetCatalogRate(t *testing.T, id string) api.ResourceCatalogRate {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, BaseURL()+"/api/v1/catalog-rates/"+id, nil)
	req.Header.Set("X-Tenant", Tenant)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get catalog rate: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get catalog rate: status %d: %s", resp.StatusCode, body)
	}
	var entry api.ResourceCatalogRate
	if err := json.Unmarshal(body, &entry); err != nil {
		t.Fatalf("unmarshal catalog rate: %v", err)
	}
	return entry
}
