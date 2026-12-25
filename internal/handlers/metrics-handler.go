package handlers

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/telemetry"
)

// MetricsQuerier is the read-only source behind GET /metrics/rag.
type MetricsQuerier interface {
	QueryRAGMetrics(ctx context.Context, filter telemetry.MetricsFilter) ([]telemetry.QuestionTypeMetrics, error)
}

// RAGMetricsResponse is the JSON body returned by GET /metrics/rag.
type RAGMetricsResponse struct {
	Window       string                          `json:"window"`
	QuestionType string                          `json:"question_type,omitempty"`
	Status       string                          `json:"status"`
	Results      []telemetry.QuestionTypeMetrics `json:"results"`
}

type metricsCacheEntry struct {
	expires time.Time
	resp    RAGMetricsResponse
}

// MetricsHandler serves the cached read-only RAG metrics endpoint.
type MetricsHandler struct {
	store    MetricsQuerier
	log      *logger.Logger
	cacheTTL time.Duration
	now      func() time.Time

	mu    sync.Mutex
	cache map[string]metricsCacheEntry
}

// NewMetricsHandler builds the handler with a 12-second in-memory cache.
func NewMetricsHandler(store MetricsQuerier, log *logger.Logger) *MetricsHandler {
	return &MetricsHandler{
		store:    store,
		log:      logger.OrNop(log),
		cacheTTL: 12 * time.Second,
		now:      time.Now,
		cache:    make(map[string]metricsCacheEntry),
	}
}

// Register mounts GET /metrics/rag on the router.
func (h *MetricsHandler) Register(router fiber.Router) {
	router.Get("/metrics/rag", h.GetRAGMetrics)
}

// GetRAGMetrics handles GET /metrics/rag?window=24h&question_type=&status=ok&nocache=true.
func (h *MetricsHandler) GetRAGMetrics(c fiber.Ctx) error {
	windowStr := strings.TrimSpace(c.Query("window"))
	if windowStr == "" {
		windowStr = "24h"
	}
	window, err := parseWindow(windowStr)
	if err != nil {
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "window must be a positive duration such as 1h, 24h or 7d")
	}

	questionType := strings.TrimSpace(c.Query("question_type"))
	status := strings.TrimSpace(c.Query("status"))
	if status == "" {
		status = telemetry.StatusOK
	}
	switch status {
	case telemetry.StatusOK, telemetry.StatusAborted, telemetry.StatusError, "all":
	default:
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "status must be ok, aborted, error or all")
	}

	bypassCache := false
	if raw := strings.TrimSpace(c.Query("nocache")); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil && parsed {
			bypassCache = true
		}
	}

	cacheKey := windowStr + "|" + questionType + "|" + status
	if !bypassCache {
		if cached, ok := h.cached(cacheKey); ok {
			return c.Status(fiber.StatusOK).JSON(cached)
		}
	}

	filter := telemetry.MetricsFilter{
		Since:        h.now().UTC().Add(-window),
		QuestionType: questionType,
		Status:       status,
	}
	results, err := h.store.QueryRAGMetrics(c.Context(), filter)
	if err != nil {
		h.log.Error("handler: query rag metrics failed", "error", err)
		return sendError(c, fiber.StatusInternalServerError, "INTERNAL_ERROR", "failed to query metrics")
	}
	if results == nil {
		results = []telemetry.QuestionTypeMetrics{}
	}

	resp := RAGMetricsResponse{
		Window:       windowStr,
		QuestionType: questionType,
		Status:       status,
		Results:      results,
	}
	if !bypassCache {
		h.storeCache(cacheKey, resp)
	}
	return c.Status(fiber.StatusOK).JSON(resp)
}

func (h *MetricsHandler) cached(key string) (RAGMetricsResponse, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[key]
	if !ok || !h.now().Before(entry.expires) {
		if ok {
			delete(h.cache, key)
		}
		return RAGMetricsResponse{}, false
	}
	return entry.resp, true
}

func (h *MetricsHandler) storeCache(key string, resp RAGMetricsResponse) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cache[key] = metricsCacheEntry{
		expires: h.now().Add(h.cacheTTL),
		resp:    resp,
	}
}

// parseWindow accepts Go durations (1h, 30m) plus day notation (7d).
func parseWindow(raw string) (time.Duration, error) {
	if strings.HasSuffix(raw, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(raw, "d"))
		if err != nil || days <= 0 {
			return 0, strconv.ErrSyntax
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, strconv.ErrSyntax
	}
	return d, nil
}
