package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vviveksharma/shardrelay/internal/telemetry"
)

func newTestClient(baseURL string) *Client {
	return New(baseURL, "test-model", "", "test-embed", "30m", 128, 64, 1, nil, nil)
}

func TestCallOllamaChatStream_ForwardsImmediatelyAndExtractsMetrics(t *testing.T) {
	firstChunkSent := make(chan struct{})
	releaseRest := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.NotFound(w, r)
			return
		}
		var payload ollamaChatReq
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if !payload.Stream {
			t.Errorf("expected stream=true")
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("response writer does not support flushing")
			return
		}
		// First delta is flushed immediately; the rest is withheld until the test
		// confirms the first token reached the callback.
		_, _ = w.Write([]byte(`{"message":{"content":"hel"},"done":false}` + "\n"))
		flusher.Flush()
		close(firstChunkSent)
		select {
		case <-releaseRest:
		case <-r.Context().Done():
			return
		}

		_, _ = w.Write([]byte(`{"message":{"content":"lo"},"done":false}` + "\n"))
		flusher.Flush()
		_, _ = w.Write([]byte(`{"message":{"content":""},"done":true,` +
			`"total_duration":2000000,"load_duration":1000000,` +
			`"prompt_eval_count":10,"prompt_eval_cached_count":3,"prompt_eval_duration":500000,` +
			`"eval_count":5,"eval_duration":1500000,"done_reason":"stop"}` + "\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	client := newTestClient(srv.URL)
	rec := telemetry.NewRecorder("req-stream-1", telemetry.QuestionTypeFactual)
	ctx := telemetry.WithCapture(context.Background(), rec)

	firstToken := make(chan string, 1)
	done := make(chan error, 1)
	var answer string
	go func() {
		var tokens []string
		var err error
		answer, err = client.callOllamaChatStream(ctx, "test-model", "sys", "user", "", "", func(delta string) error {
			tokens = append(tokens, delta)
			if delta == "hel" {
				firstToken <- delta
			}
			return nil
		})
		if err == nil && strings.Join(tokens, "") != answer {
			err = errors.New("streamed deltas did not match full answer")
		}
		done <- err
	}()

	select {
	case tok := <-firstToken:
		if tok != "hel" {
			t.Fatalf("unexpected first token %q", tok)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first streaming chunk was buffered instead of forwarded immediately")
	}
	<-firstChunkSent
	close(releaseRest)

	if err := <-done; err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	if answer != "hello" {
		t.Fatalf("expected hello, got %q", answer)
	}

	rec.SetModel("test-model") // as AnswerQuestionStream does before the client call
	ev := rec.Event(telemetry.StatusOK, 12*time.Millisecond)
	if ev.RequestID != "req-stream-1" || ev.QuestionType != telemetry.QuestionTypeFactual {
		t.Fatalf("context fields missing on event: %+v", ev)
	}
	if ev.PromptTokens != 10 || ev.CachedPromptTokens != 3 || ev.CompletionTokens != 5 || ev.TotalTokens != 15 {
		t.Fatalf("unexpected token metrics: %+v", ev)
	}
	if ev.OllamaTotalMS != 2 || ev.OllamaLoadMS != 1 || ev.PromptEvalMS != 0.5 || ev.EvalMS != 1.5 {
		t.Fatalf("unexpected duration metrics: %+v", ev)
	}
	if ev.RagTotalMS != 12 {
		t.Fatalf("expected rag_total_ms 12, got %v", ev.RagTotalMS)
	}
}

func TestCallOllamaChatStream_ErrorStreamStillProducesEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte(`{"message":{"content":"partial"},"done":false}` + "\n"))
		flusher.Flush()
		_, _ = w.Write([]byte(`{"error":"model crashed"}` + "\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	client := newTestClient(srv.URL)
	rec := telemetry.NewRecorder("req-stream-err", telemetry.QuestionTypeMultiHop)
	ctx := telemetry.WithCapture(context.Background(), rec)
	telemetry.RecordModel(ctx, "test-model")

	_, err := client.callOllamaChatStream(ctx, "test-model", "sys", "user", "", "", func(string) error { return nil })
	if err == nil {
		t.Fatal("expected an error from the failing stream")
	}

	ev := rec.Event(telemetry.StatusError, 5*time.Millisecond)
	if ev.Status != telemetry.StatusError || ev.Model != "test-model" {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.PromptTokens != 0 || ev.CompletionTokens != 0 || ev.TotalTokens != 0 {
		t.Fatalf("expected zero tokens on failed stream, got %+v", ev)
	}
	if ev.RagTotalMS != 5 {
		t.Fatalf("expected elapsed rag_total_ms 5, got %v", ev.RagTotalMS)
	}
}

func TestCallOllamaChatStream_CanceledProducesAbortedEvent(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		_, _ = w.Write([]byte(`{"message":{"content":"partial"},"done":false}` + "\n"))
		flusher.Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	client := newTestClient(srv.URL)
	rec := telemetry.NewRecorder("req-stream-abort", telemetry.QuestionTypeSummarization)
	ctx, cancel := context.WithCancel(telemetry.WithCapture(context.Background(), rec))
	telemetry.RecordModel(ctx, "test-model")

	done := make(chan error, 1)
	go func() {
		_, err := client.callOllamaChatStream(ctx, "test-model", "sys", "user", "", "", func(string) error { return nil })
		done <- err
	}()
	<-started
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected canceled stream to return an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled stream did not return")
	}

	ev := rec.Event(telemetry.StatusAborted, 3*time.Millisecond)
	if ev.Status != telemetry.StatusAborted || ev.RagTotalMS != 3 {
		t.Fatalf("unexpected aborted event: %+v", ev)
	}
}

func TestCallOllamaChat_NonStreamingExtractsMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"message":{"content":"answer"},"done":true,` +
			`"total_duration":4000000,"load_duration":500000,` +
			`"prompt_eval_count":20,"prompt_eval_cached_count":7,"prompt_eval_duration":2000000,` +
			`"eval_count":8,"eval_duration":2500000,"done_reason":"stop"}`))
	}))
	defer srv.Close()

	client := newTestClient(srv.URL)
	rec := telemetry.NewRecorder("req-nonstream", telemetry.QuestionTypeOutOfScope)
	ctx := telemetry.WithCapture(context.Background(), rec)

	ans, err := client.callOllamaChat(ctx, "test-model", "sys", "user", "", "")
	if err != nil {
		t.Fatalf("non-streaming chat failed: %v", err)
	}
	if ans != "answer" {
		t.Fatalf("expected answer, got %q", ans)
	}

	ev := rec.Event(telemetry.StatusOK, time.Millisecond)
	if ev.PromptTokens != 20 || ev.CachedPromptTokens != 7 || ev.CompletionTokens != 8 || ev.TotalTokens != 28 {
		t.Fatalf("unexpected token metrics: %+v", ev)
	}
	if ev.OllamaTotalMS != 4 || ev.OllamaLoadMS != 0.5 || ev.PromptEvalMS != 2 || ev.EvalMS != 2.5 {
		t.Fatalf("unexpected duration metrics: %+v", ev)
	}
}

func TestCallOllamaChat_ErrorPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer srv.Close()

	client := newTestClient(srv.URL)
	if _, err := client.callOllamaChat(context.Background(), "test-model", "sys", "user", "", ""); err == nil {
		t.Fatal("expected error payload to fail")
	}
}
