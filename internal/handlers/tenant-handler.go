package handlers

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/middleware"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/service"
)

// TenantHandler exposes tenant administration and login endpoints.
type TenantHandler struct {
	svc service.ITenant
	log *logger.Logger
}

// NewTenantHandler injects the tenant service.
func NewTenantHandler(svc service.ITenant, log *logger.Logger) *TenantHandler {
	return &TenantHandler{svc: svc, log: logger.OrNop(log)}
}

// RegisterPublic mounts the routes that do not need a JWT yet. Any middleware
// passed here runs on all of them, so registration, login and key rotation
// share the same credential-attempt limiter.
func (h *TenantHandler) RegisterPublic(router fiber.Router, mw ...fiber.Handler) {
	registerRoute(router.Post, "/tenants", mw, h.CreateTenant)
	registerRoute(router.Post, "/tenants/login", mw, h.Login)
	// Credentials in the body authenticate the tenant and rotate the key on the
	// existing tenant row, so the client does not need to carry a JWT.
	registerRoute(router.Post, "/tenants/api-key/rotate", mw, h.RotateAPIKey)
}

// RegisterProtected mounts the routes that require a valid tenant JWT.
func (h *TenantHandler) RegisterProtected(router fiber.Router, mw ...fiber.Handler) {
	registerRoute(router.Get, "/tenants", mw, h.ListTenant)
	registerRoute(router.Post, "/tenants/api-key", mw, h.GenerateAPIKey)
	registerRoute(router.Post, "/tenants/logout", mw, h.Logout)
}

// CreateTenant handles POST /tenants.
func (h *TenantHandler) CreateTenant(c fiber.Ctx) error {
	var req contracts.TenantRequest
	if err := c.Bind().Body(&req); err != nil {
		h.log.Warn("handler: create tenant invalid body", "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body")
	}

	resp, err := h.svc.CreateTenant(c.Context(), req)
	if err != nil {
		return handleTenantError(c, h.log, err)
	}

	h.log.Info("handler: tenant created", "user_name", req.Username)
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// Login handles POST /tenants/login and returns the tenant JWT.
func (h *TenantHandler) Login(c fiber.Ctx) error {
	var req contracts.TenantRequest
	if err := c.Bind().Body(&req); err != nil {
		h.log.Warn("handler: tenant login invalid body", "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body")
	}

	resp, err := h.svc.Login(c.Context(), req)
	if err != nil {
		return handleTenantError(c, h.log, err)
	}

	h.log.Info("handler: tenant login responded", "user_name", req.Username)
	return c.Status(fiber.StatusOK).JSON(resp)
}

// ListTenant handles GET /tenants for an authenticated tenant. Only the
// configured admin tenant(s) are allowed to list every tenant.
func (h *TenantHandler) ListTenant(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}

	resp, err := h.svc.ListTenant(c.Context(), tenantID)
	if err != nil {
		return handleTenantError(c, h.log, err)
	}
	return c.Status(fiber.StatusOK).JSON(resp)
}

// GenerateAPIKey handles POST /tenants/api-key for the authenticated tenant.
func (h *TenantHandler) GenerateAPIKey(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}

	resp, err := h.svc.GenerateAPIKey(c.Context(), tenantID)
	if err != nil {
		return handleTenantError(c, h.log, err)
	}

	h.log.Info("handler: api key generated", "tenant_id", tenantID)
	return c.Status(fiber.StatusOK).JSON(resp)
}

// RotateAPIKey handles POST /tenants/api-key/rotate: it logs the tenant in with
// user_name/password and replaces that tenant's API key in place.
func (h *TenantHandler) RotateAPIKey(c fiber.Ctx) error {
	var req contracts.TenantRequest
	if err := c.Bind().Body(&req); err != nil {
		h.log.Warn("handler: rotate api key invalid body", "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body")
	}

	resp, err := h.svc.RotateAPIKey(c.Context(), req)
	if err != nil {
		return handleTenantError(c, h.log, err)
	}

	h.log.Info("handler: api key rotated", "user_name", req.Username)
	return c.Status(fiber.StatusOK).JSON(resp)
}

// Logout handles POST /tenants/logout by revoking the presented session.
func (h *TenantHandler) Logout(c fiber.Ctx) error {
	token := middleware.BearerToken(c.Get(fiber.HeaderAuthorization))
	if err := h.svc.Logout(c.Context(), token); err != nil {
		return handleTenantError(c, h.log, err)
	}

	return c.Status(fiber.StatusOK).JSON(contracts.TenantResponse{Message: "logged out successfully"})
}

// tenantFromLocals reads the tenant id stored by the auth middleware.
func tenantFromLocals(c fiber.Ctx) (string, bool) {
	tenantID, ok := c.Locals(constants.TenantIDLocalKey).(string)
	if !ok || tenantID == "" {
		return "", false
	}
	return tenantID, true
}

func handleTenantError(c fiber.Ctx, log *logger.Logger, err error) error {
	switch {
	case errors.Is(err, service.ErrInvalidRequest):
		log.Warn("handler: tenant invalid request", "method", c.Method(), "path", c.Path(), "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", err.Error())
	case errors.Is(err, service.ErrUnauthorized):
		log.Warn("handler: tenant unauthorized", "method", c.Method(), "path", c.Path())
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "invalid credentials")
	case errors.Is(err, service.ErrConflict):
		log.Warn("handler: tenant conflict", "method", c.Method(), "path", c.Path())
		return sendError(c, fiber.StatusConflict, "CONFLICT", "user_name already exists")
	case errors.Is(err, service.ErrForbidden):
		log.Warn("handler: tenant forbidden", "method", c.Method(), "path", c.Path())
		return sendError(c, fiber.StatusForbidden, "FORBIDDEN", "not allowed to perform this action")
	case errors.Is(err, service.ErrNotFound):
		log.Warn("handler: tenant not found", "method", c.Method(), "path", c.Path())
		return sendError(c, fiber.StatusNotFound, "NOT_FOUND", "tenant not found")
	default:
		log.Error("handler: tenant internal error", "method", c.Method(), "path", c.Path(), "error", err)
		return sendError(c, fiber.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
}
