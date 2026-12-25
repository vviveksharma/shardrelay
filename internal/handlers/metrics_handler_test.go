package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/telemetry"
)

type fakeMetricsQuerier struct {
	mu         sync.Mutex
	calls      int
	lastFilter telemetry.MetricsFilter
	result     []telemetry.QuestionTypeMetrics
	err        error
}

func (f *fakeMetricsQuerier) QueryRAGMetrics(_ context.Context, filter telemetry.MetricsFilter) ([]telemetry.QuestionTypeMetrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastFilter = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

func (f *fakeMetricsQuerier) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newMetricsTestApp(store handlers.MetricsQuerier) *fiber.App {
	app := fiber.New()
	handlers.NewMetricsHandler(store, logger.Nop()).Register(app)
	return app
}

func TestGetRAGMetrics_ReturnsPercentilesAndTokenBreakdown(t *testing.T) {
	store := &fakeMetricsQuerier{
		result: []telemetry.QuestionTypeMetrics{
			{
				QuestionType: "factual",
				Count:        10,
				ErrorCount:   1,
				RagLatencyMS: telemetry.LatencyMetrics{P50: 100, P90: 200, P95: 250},
				OllamaLatencyMS: telemetry.LatencyMetrics{
					P50: 80, P90: 180, P95: 230,
				},
				RetrievalLatency: telemetry.LatencyMetrics{P50: 5, P90: 10, P95: 12},
				Tokens: telemetry.TokenMetrics{
					AvgPrompt: 30, AvgCompletion: 40,
					P50Total: 70, P90Total: 90, P95Total: 110,
				},
			},
		},
	}
	app := newMetricsTestApp(store)

	before := time.Now().UTC()
	resp, body := perform(t, app, http.MethodGet,
		"/metrics/rag?nocache=true&window=7d&question_type=factual&status=all", "")
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got handlers.RAGMetricsResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Window != "7d" || got.Status != "all" || got.QuestionType != "factual" {
		t.Fatalf("unexpected response metadata: %+v", got)
	}
	if len(got.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(got.Results))
	}
	r := got.Results[0]
	if r.QuestionType != "factual" || r.Count != 10 || r.ErrorCount != 1 {
		t.Fatalf("unexpected group: %+v", r)
	}
	if r.RagLatencyMS.P50 != 100 || r.RagLatencyMS.P90 != 200 || r.RagLatencyMS.P95 != 250 {
		t.Fatalf("unexpected rag latency: %+v", r.RagLatencyMS)
	}
	if r.OllamaLatencyMS.P50 != 80 || r.OllamaLatencyMS.P90 != 180 || r.OllamaLatencyMS.P95 != 230 {
		t.Fatalf("unexpected ollama latency: %+v", r.OllamaLatencyMS)
	}
	if r.RetrievalLatency.P50 != 5 || r.RetrievalLatency.P90 != 10 || r.RetrievalLatency.P95 != 12 {
		t.Fatalf("unexpected retrieval latency: %+v", r.RetrievalLatency)
	}
	if r.Tokens.AvgPrompt != 30 || r.Tokens.AvgCompletion != 40 ||
		r.Tokens.P50Total != 70 || r.Tokens.P90Total != 90 || r.Tokens.P95Total != 110 {
		t.Fatalf("unexpected tokens: %+v", r.Tokens)
	}

	// Also assert the JSON wire shape contains the documented keys.
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode raw response: %v", err)
	}
	results := raw["results"].([]any)
	first := results[0].(map[string]any)
	for _, key := range []string{"question_type", "count", "error_count", "rag_latency_ms", "ollama_latency_ms", "retrieval_latency_ms", "tokens"} {
		if _, ok := first[key]; !ok {
			t.Fatalf("missing key %q in response: %s", key, body)
		}
	}

	// window=7d must translate to a since ~7 days before now.
	elapsed := before.Sub(store.lastFilter.Since)
	if elapsed < 7*24*time.Hour-time.Minute || elapsed > 7*24*time.Hour+time.Minute {
		t.Fatalf("expected since ~7d ago, got %v", elapsed)
	}
	if store.lastFilter.QuestionType != "factual" || store.lastFilter.Status != "all" {
		t.Fatalf("filter not forwarded: %+v", store.lastFilter)
	}
}

func TestGetRAGMetrics_CachesAndHonorsNoCache(t *testing.T) {
	store := &fakeMetricsQuerier{
		result: []telemetry.QuestionTypeMetrics{{
			QuestionType: "factual",
			Count:        1,
			RagLatencyMS: telemetry.LatencyMetrics{P50: 1, P90: 1, P95: 1},
		}},
	}
	app := newMetricsTestApp(store)

	if resp, body := perform(t, app, http.MethodGet, "/metrics/rag", ""); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("first call failed: %d (%s)", resp.StatusCode, body)
	}
	if resp, body := perform(t, app, http.MethodGet, "/metrics/rag", ""); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("second call failed: %d (%s)", resp.StatusCode, body)
	}
	if store.callCount() != 1 {
		t.Fatalf("expected cached second call, store called %d times", store.callCount())
	}

	if resp, body := perform(t, app, http.MethodGet, "/metrics/rag?nocache=true", ""); resp.StatusCode != fiber.StatusOK {
		t.Fatalf("nocache call failed: %d (%s)", resp.StatusCode, body)
	}
	if store.callCount() != 2 {
		t.Fatalf("expected nocache to bypass cache, store called %d times", store.callCount())
	}
}

func TestGetRAGMetrics_ValidatesQueryParams(t *testing.T) {
	app := newMetricsTestApp(&fakeMetricsQuerier{})

	if resp, body := perform(t, app, http.MethodGet, "/metrics/rag?window=bad", ""); resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400 for bad window, got %d (%s)", resp.StatusCode, body)
	}
	if resp, body := perform(t, app, http.MethodGet, "/metrics/rag?status=weird", ""); resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected 400 for bad status, got %d (%s)", resp.StatusCode, body)
	}
}

func TestGetRAGMetrics_StoreError(t *testing.T) {
	store := &fakeMetricsQuerier{err: errors.New("db down")}
	app := newMetricsTestApp(store)

	resp, body := perform(t, app, http.MethodGet, "/metrics/rag?nocache=true", "")
	if resp.StatusCode != fiber.StatusInternalServerError {
		t.Fatalf("expected 500, got %d (%s)", resp.StatusCode, body)
	}
}
