package middleware_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/middleware"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

func TestAuthRateLimiter_RejectsAfterMax(t *testing.T) {
	app := fiber.New()
	app.Post("/login", middleware.AuthRateLimiter(2, time.Minute), func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	request := func() *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "/login", nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		return resp
	}

	for i := 0; i < 2; i++ {
		resp := request()
		resp.Body.Close()
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, resp.StatusCode)
		}
	}

	resp := request()
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusTooManyRequests {
		t.Fatalf("expected 429 after the limit, got %d", resp.StatusCode)
	}

	var body contracts.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "RATE_LIMITED" {
		t.Fatalf("unexpected error code: %+v", body)
	}
}
