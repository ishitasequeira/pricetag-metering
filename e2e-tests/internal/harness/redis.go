package harness

import (
	"context"
	"os"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func RedisURL() string {
	if u := os.Getenv("METERING_REDIS_URL"); u != "" {
		return u
	}
	return "redis://localhost:6379/0"
}

func RedisClient(t *testing.T) *goredis.Client {
	t.Helper()
	opts, err := goredis.ParseURL(RedisURL())
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	client := goredis.NewClient(opts)
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("ping redis: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func RedisGet(t *testing.T, client *goredis.Client, key string) string {
	t.Helper()
	val, err := client.Get(context.Background(), key).Result()
	if err != nil {
		t.Fatalf("get %s: %v", key, err)
	}
	return val
}
