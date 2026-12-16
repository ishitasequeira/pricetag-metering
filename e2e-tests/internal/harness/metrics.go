package harness

import (
	"bufio"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ScrapeMetrics fetches /metrics and returns every sample of the named
// series as label-string -> value. /metrics is process-global (no tenant
// scope), so assertions must be label-specific — unique budget ids and
// model names — to stay isolated from the rest of the suite.
func ScrapeMetrics(t *testing.T, series string) map[string]float64 {
	t.Helper()
	resp, err := http.Get(BaseURL() + "/metrics")
	if err != nil {
		t.Fatalf("scrape /metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scrape /metrics: status %d", resp.StatusCode)
	}

	samples := make(map[string]float64)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, series) {
			continue
		}
		// <name>{<labels>} <value> — sample lines only; HELP/TYPE lines
		// start with '#'.
		idx := strings.LastIndexByte(line, ' ')
		if idx < 0 || !strings.Contains(line[:idx], "{") {
			continue
		}
		value, err := strconv.ParseFloat(line[idx+1:], 64)
		if err != nil {
			continue
		}
		labels := strings.TrimSuffix(strings.TrimPrefix(line[:idx], series+"{"), "}")
		samples[CanonicalLabels(labels)] = value
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan /metrics: %v", err)
	}
	return samples
}

// CanonicalLabels sorts the comma-separated k="v" pairs so lookups do not
// depend on Prometheus's label emission order (alphabetical by name).
func CanonicalLabels(labels string) string {
	parts := strings.Split(labels, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func MetricValue(t *testing.T, series, labels string) float64 {
	t.Helper()
	samples := ScrapeMetrics(t, series)
	v, ok := samples[CanonicalLabels(labels)]
	if !ok {
		t.Fatalf("series %s{%s} not found in /metrics (samples: %v)", series, labels, samples)
	}
	return v
}

// MetricValueOrZero reads a baseline that may legitimately not exist yet:
// on a fresh server process, a cumulative series appears only after its
// first write, so a pre-ingest baseline reads as 0.
func MetricValueOrZero(t *testing.T, series, labels string) float64 {
	t.Helper()
	samples := ScrapeMetrics(t, series)
	return samples[CanonicalLabels(labels)]
}

func AssertMetricValue(t *testing.T, series, labels string, want float64) {
	t.Helper()
	got := MetricValue(t, series, labels)
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s{%s}: got %v, want %v", series, labels, got, want)
	}
}

func AssertMetricAtLeast(t *testing.T, series, labels string, min float64) {
	t.Helper()
	got := MetricValue(t, series, labels)
	if got < min {
		t.Fatalf("%s{%s}: got %v, want >= %v", series, labels, got, min)
	}
}
