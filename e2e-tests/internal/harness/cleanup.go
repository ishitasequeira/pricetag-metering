package harness

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// RunMain is the TestMain body every tier package uses: it clears the stack
// before and after the package's tests so each tier is independent. Redis
// state the API's deletes cannot reach (balance counters and admission flags)
// is dropped at the end.
func RunMain(m *testing.M) {
	// Redis state is cleared on both sides: an interrupted run skips the
	// trailing cleanup, and stale balances or flags would then be the first
	// thing the next tier asserts against.
	Cleanup()
	CleanupRedis()
	code := m.Run()
	Cleanup()
	CleanupRedis()
	os.Exit(code)
}

func Cleanup() {
	log.Println("cleaning up test data before suite run...")

	cleanupUsage()
	cleanupResource("/api/v1/budget_policies")
	cleanupResource("/api/v1/budgets")
	cleanupResource("/api/v1/rates")

	log.Println("cleanup complete")
}

func cleanupUsage() {
	req, _ := http.NewRequest("DELETE", BaseURL()+"/api/v1/usage", nil)
	req.Header.Set("X-Tenant", Tenant)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("cleanup usage: %v (is the service running with --debug?)", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		var result map[string]any
		json.Unmarshal(body, &result)
		log.Printf("deleted %v usage records", result["deleted"])
	} else {
		log.Printf("cleanup usage: status %d (service may not be running with --debug)", resp.StatusCode)
	}
}

func cleanupResource(path string) {
	req, _ := http.NewRequest("GET", BaseURL()+path+"?limit=1000", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant", Tenant)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("cleanup %s: %v", path, err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var listing map[string]any
	json.Unmarshal(body, &listing)

	items, ok := listing["items"].([]any)
	if !ok || len(items) == 0 {
		log.Printf("%s: nothing to delete", path)
		return
	}

	for _, item := range items {
		id := item.(map[string]any)["metadata"].(map[string]any)["id"].(string)
		req, _ := http.NewRequest("DELETE", BaseURL()+path+"/"+id, nil)
		req.Header.Set("X-Tenant", Tenant)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Printf("cleanup %s/%s: %v", path, id, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent {
			log.Printf("deleted %s/%s", path, id)
		}
	}
}

// CleanupRedis drops every ai-metering:* key. It runs after the suite so the
// stack is left clean even though the API's budget delete does not (yet)
// remove balance and admission keys. Best effort: an unreachable Redis is
// logged, not fatal, so the suite result is preserved.
func CleanupRedis() {
	opts, err := goredis.ParseURL(RedisURL())
	if err != nil {
		log.Printf("cleanup redis: %v", err)
		return
	}
	client := goredis.NewClient(opts)
	defer client.Close()

	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		log.Printf("cleanup redis: %v", err)
		return
	}

	deleted := 0
	var cursor uint64
	for {
		keys, next, err := client.Scan(ctx, cursor, "ai-metering:*", 100).Result()
		if err != nil {
			log.Printf("cleanup redis: %v", err)
			return
		}
		if len(keys) > 0 {
			if err := client.Del(ctx, keys...).Err(); err != nil {
				log.Printf("cleanup redis: %v", err)
				return
			}
			deleted += len(keys)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	log.Printf("cleanup redis: deleted %d keys", deleted)
}
