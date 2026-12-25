package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/logger"
)

type fakeChecks struct {
	dbErr     error
	awsErr    error
	ollamaErr error
}

func (f fakeChecks) CheckDB(context.Context) error     { return f.dbErr }
func (f fakeChecks) CheckAWS(context.Context) error    { return f.awsErr }
func (f fakeChecks) CheckOllama(context.Context) error { return f.ollamaErr }

func newHealthApp(checks handlers.ReadinessChecker) *fiber.App {
	app := fiber.New()
	handlers.NewHealthHandler(checks, logger.Nop()).Register(app)
	return app
}

func TestLiveness(t *testing.T) {
	resp, body := perform(t, newHealthApp(fakeChecks{}), http.MethodGet, "/healthz", "")
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got map[string]string
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got["status"] != "ok" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestReadiness_AllHealthy(t *testing.T) {
	resp, body := perform(t, newHealthApp(fakeChecks{}), http.MethodGet, "/readyz", "")
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}

	var got struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != "ok" {
		t.Fatalf("unexpected status: %q", got.Status)
	}
	for _, dep := range []string{"db", "aws", "ollama"} {
		if got.Checks[dep] != "ok" {
			t.Fatalf("expected %s to be ok, got %q", dep, got.Checks[dep])
		}
	}
}

func TestReadiness_DatabaseDown(t *testing.T) {
	resp, body := perform(t, newHealthApp(fakeChecks{dbErr: errors.New("connection refused")}), http.MethodGet, "/readyz", "")
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d (%s)", resp.StatusCode, body)
	}

	var got struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != "unavailable" {
		t.Fatalf("unexpected status: %q", got.Status)
	}
	if got.Checks["db"] == "ok" {
		t.Fatalf("expected the db check to fail, got %+v", got.Checks)
	}
	if got.Checks["aws"] != "ok" || got.Checks["ollama"] != "ok" {
		t.Fatalf("unexpected checks: %+v", got.Checks)
	}
}

func TestReadiness_AWSDown(t *testing.T) {
	resp, _ := perform(t, newHealthApp(fakeChecks{awsErr: errors.New("bucket missing")}), http.MethodGet, "/readyz", "")
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", resp.StatusCode)
	}
}

func TestReadiness_OllamaDown(t *testing.T) {
	resp, _ := perform(t, newHealthApp(fakeChecks{ollamaErr: errors.New("no route")}), http.MethodGet, "/readyz", "")
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", resp.StatusCode)
	}
}
