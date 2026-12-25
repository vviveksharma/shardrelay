package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	internalogger "github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/telemetry"
	"gorm.io/datatypes"
)


type capturePublisher struct {
	events chan telemetry.AuditEvent
}

func newCapturePublisher() *capturePublisher {
	return &capturePublisher{events: make(chan telemetry.AuditEvent, 4)}
}

func (p *capturePublisher) Publish(ev telemetry.AuditEvent) bool {
	select {
	case p.events <- ev:
		return true
	default:
		return false
	}
}

func (p *capturePublisher) Dropped() uint64 { return 0 }

func (p *capturePublisher) next(t *testing.T) telemetry.AuditEvent {
	t.Helper()
	select {
	case ev := <-p.events:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for telemetry event")
		return telemetry.AuditEvent{}
	}
}

func chatTestRepo() *mocks.MockRepository {
	return &mocks.MockRepository{
		SearchSimilarChunksfunc: func(context.Context, string, string, string, int, float64) ([]dbmodels.RetrievedChunk, error) {
			return []dbmodels.RetrievedChunk{{
				ChunkID:    "chunk-1",
				DocID:      "doc-1",
				ChunkIndex: 0,
				Content:    "The capital is Paris.",
				Metadata:   datatypes.JSON(`{"filename":"doc.pdf"}`),
				Similarity: 0.9,
			}}, nil
		},
	}
}

func newChatApp(t *testing.T, chatHandler http.HandlerFunc, pub telemetry.Publisher) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/embed":
			_, _ = w.Write([]byte(`{"embeddings":[[0.1,0.2,0.3]]}`))
		case "/api/chat":
			chatHandler(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client := ollama.New(srv.URL, "test-model", "", "test-embed", "30m", 128, 64, 1, chatTestRepo(), internalogger.Nop())
	docHandler := handlers.NewDocumentHandler(&mocks.MockDocumentService{}, internalogger.Nop(), client, pub)
	app := fiber.New()
	docHandler.Register(app.Group("/api/v1"), withTenant)
	return app
}

func TestHandleChat_PublishesOKTelemetryEvent(t *testing.T) {
	pub := newCapturePublisher()
	app := newChatApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"message":{"content":"Paris"},"done":true,` +
			`"total_duration":3000000,"load_duration":1000000,` +
			`"prompt_eval_count":12,"prompt_eval_cached_count":4,"prompt_eval_duration":1000000,` +
			`"eval_count":3,"eval_duration":1000000,"done_reason":"stop"}`))
	}, pub)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/chat",
		`{"question":"Summarize the document","question_type":"summarization"}`)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Fatal("expected X-Request-ID response header")
	}

	ev := pub.next(t)
	if ev.RequestID == "" || ev.RequestID != resp.Header.Get("X-Request-ID") {
		t.Fatalf("request_id mismatch: event=%q header=%q", ev.RequestID, resp.Header.Get("X-Request-ID"))
	}
	if ev.QuestionType != telemetry.QuestionTypeSummarization {
		t.Fatalf("expected summarization, got %q", ev.QuestionType)
	}
	if ev.Model != "test-model" || ev.Status != telemetry.StatusOK {
		t.Fatalf("unexpected model/status: %+v", ev)
	}
	if ev.PromptTokens != 12 || ev.CachedPromptTokens != 4 || ev.CompletionTokens != 3 || ev.TotalTokens != 15 {
		t.Fatalf("unexpected tokens: %+v", ev)
	}
	if ev.OllamaTotalMS != 3 || ev.OllamaLoadMS != 1 || ev.PromptEvalMS != 1 || ev.EvalMS != 1 {
		t.Fatalf("unexpected ollama durations: %+v", ev)
	}
	if ev.RetrievalMS < 0 || ev.RagTotalMS < 0 {
		t.Fatalf("unexpected negative latencies: %+v", ev)
	}
}

func TestHandleChatStream_ErroredStreamPublishesErrorEvent(t *testing.T) {
	pub := newCapturePublisher()
	app := newChatApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"message":{"content":"partial"},"done":false}` + "\n"))
		_, _ = w.Write([]byte(`{"error":"model crashed"}` + "\n"))
	}, pub)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/chat/stream",
		`{"question":"What is the capital?"}`)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200 stream, got %d (%s)", resp.StatusCode, body)
	}

	ev := pub.next(t)
	if ev.Status != telemetry.StatusError {
		t.Fatalf("expected error status, got %+v", ev)
	}
	if ev.RequestID == "" || ev.Model != "test-model" || ev.QuestionType == "" {
		t.Fatalf("missing event fields: %+v", ev)
	}
	if ev.RagTotalMS < 0 {
		t.Fatalf("expected non-negative rag_total_ms, got %v", ev.RagTotalMS)
	}
}

// Ensure the handler reports question_type derived from the question when omitted.
func TestHandleChat_ClassifiesQuestionType(t *testing.T) {
	pub := newCapturePublisher()
	app := newChatApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"message":{"content":"ok"},"done":true,"prompt_eval_count":1,"eval_count":1}`))
	}, pub)

	resp, body := perform(t, app, http.MethodPost, "/api/v1/chat",
		`{"question":"Compare the two sections and explain the difference"}`)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", resp.StatusCode, body)
	}
	ev := pub.next(t)
	if ev.QuestionType != telemetry.QuestionTypeMultiHop {
		t.Fatalf("expected multi_hop, got %q", ev.QuestionType)
	}
	// Decode response just to make sure it is still valid JSON.
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("invalid response json: %v", err)
	}
}
