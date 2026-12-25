// Package middleware holds the auth middleware guarding the document APIs.
package middleware

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/utils"
)

// APIKeyAuth rejects requests without a valid tenant API key and, on success,
// stores the tenant id in Locals so every downstream query is tenant scoped.
func APIKeyAuth(tenantRepo repository.ITenantRepo, log *logger.Logger) fiber.Handler {
	log = logger.OrNop(log)

	return func(c fiber.Ctx) error {
		apiKey := strings.TrimSpace(c.Get(constants.APIKeyHeader))
		if apiKey == "" {
			log.Warn("middleware: api key missing", "method", c.Method(), "path", c.Path())
			return unauthorized(c, "api key is required")
		}

		// Keys are random UUIDs with no tenant id inside, so a malformed value is
		// rejected before touching the database.
		if _, err := uuid.Parse(apiKey); err != nil {
			log.Warn("middleware: api key malformed", "method", c.Method(), "path", c.Path())
			return unauthorized(c, "invalid api key")
		}

		// The sha256 lookup column is indexed, so this is a single row read. The
		// bcrypt comparison below still has to pass: the index is only a lookup
		// aid, never proof of possession.
		tenant, err := tenantRepo.GetTenantByAPIKeyLookup(c.Context(), utils.HashAPIKey(apiKey))
		if err != nil {
			if !errors.Is(err, repository.ErrNotFound) {
				log.Error("middleware: api key lookup failed", "error", err)
			}
			return unauthorized(c, "invalid api key")
		}

		if tenant.ApiKey == "" {
			log.Warn("middleware: tenant has no api key", "tenant_id", tenant.Id)
			return unauthorized(c, "invalid api key")
		}

		if err := utils.CompareHashAndPassword([]byte(tenant.ApiKey), []byte(apiKey)); err != nil {
			log.Warn("middleware: api key mismatch", "tenant_id", tenant.Id)
			return unauthorized(c, "invalid api key")
		}

		c.Locals(constants.TenantIDLocalKey, tenant.Id)
		log.Debug("middleware: api key accepted", "tenant_id", tenant.Id, "method", c.Method(), "path", c.Path())
		return c.Next()
	}
}

func unauthorized(c fiber.Ctx, message string) error {
	return c.Status(fiber.StatusUnauthorized).JSON(contracts.ErrorResponse{
		Error: contracts.ErrorDetail{Code: "UNAUTHORIZED", Message: message},
	})
}
