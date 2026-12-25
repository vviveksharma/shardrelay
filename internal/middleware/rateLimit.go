package middleware

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

// AuthRateLimiter caps credential attempts per client IP. It is mounted on the
// routes that run bcrypt (login and API-key rotation) so unauthenticated
// requests cannot be used to brute-force passwords or exhaust CPU.
func AuthRateLimiter(max int, window time.Duration) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        max,
		Expiration: window,
		KeyGenerator: func(c fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).JSON(contracts.ErrorResponse{
				Error: contracts.ErrorDetail{
					Code:    "RATE_LIMITED",
					Message: "too many attempts, try again later",
				},
			})
		},
	})
}
