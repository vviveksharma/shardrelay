package handlers

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/logger"
)

// ReadinessChecker probes the dependencies the server needs to serve traffic.
type ReadinessChecker interface {
	CheckDB(ctx context.Context) error
	CheckAWS(ctx context.Context) error
	CheckOllama(ctx context.Context) error
}

// HealthHandler exposes liveness and readiness endpoints.
type HealthHandler struct {
	checks ReadinessChecker
	log    *logger.Logger
}

// NewHealthHandler injects the dependency checker.
func NewHealthHandler(checks ReadinessChecker, log *logger.Logger) *HealthHandler {
	return &HealthHandler{checks: checks, log: logger.OrNop(log)}
}

// Register mounts /healthz and /readyz on the given router.
func (h *HealthHandler) Register(router fiber.Router) {
	router.Get("/healthz", h.Live)
	router.Get("/readyz", h.Ready)
}

// Live reports that the process is up and serving, without touching dependencies.
func (h *HealthHandler) Live(c fiber.Ctx) error {
	return c.Status(fiber.StatusOK).JSON(fiber.Map{"status": "ok"})
}

// Ready reports whether the database, AWS and Ollama are all reachable.
func (h *HealthHandler) Ready(c fiber.Ctx) error {
	checks := map[string]string{
		"db":     "ok",
		"aws":    "ok",
		"ollama": "ok",
	}
	healthy := true

	if err := h.checks.CheckDB(c.Context()); err != nil {
		checks["db"] = err.Error()
		healthy = false
	}
	if err := h.checks.CheckAWS(c.Context()); err != nil {
		checks["aws"] = err.Error()
		healthy = false
	}
	if err := h.checks.CheckOllama(c.Context()); err != nil {
		checks["ollama"] = err.Error()
		healthy = false
	}

	if !healthy {
		h.log.Warn("handler: readiness failed", "checks", checks)
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status": "unavailable",
			"checks": checks,
		})
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"status": "ok",
		"checks": checks,
	})
}
