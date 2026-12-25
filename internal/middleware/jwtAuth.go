package middleware

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
)

// TokenAuthenticator validates a bearer token and returns its tenant id.
type TokenAuthenticator interface {
	AuthenticateToken(ctx context.Context, token string) (string, error)
}

// BearerToken extracts the token from an "Authorization: Bearer <token>" header.
func BearerToken(header string) string {
	scheme, token, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// JWTAuth rejects requests without a valid, live tenant session.
func JWTAuth(auth TokenAuthenticator, log *logger.Logger) fiber.Handler {
	log = logger.OrNop(log)

	return func(c fiber.Ctx) error {
		token := BearerToken(c.Get(fiber.HeaderAuthorization))
		if token == "" {
			log.Warn("middleware: bearer token missing", "method", c.Method(), "path", c.Path())
			return unauthorized(c, "bearer token is required")
		}

		tenantID, err := auth.AuthenticateToken(c.Context(), token)
		if err != nil {
			log.Warn("middleware: bearer token rejected", "method", c.Method(), "path", c.Path(), "error", err)
			return unauthorized(c, "invalid or expired token")
		}

		c.Locals(constants.TenantIDLocalKey, tenantID)
		log.Debug("middleware: bearer token accepted", "tenant_id", tenantID, "method", c.Method(), "path", c.Path())
		return c.Next()
	}
}
