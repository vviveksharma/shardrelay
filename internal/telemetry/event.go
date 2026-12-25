package telemetry

import (
	"context"
	"math"
	"sync"
	"time"
)

// Audit statuses persisted in rag_audit_logs.
const (
	StatusOK      = "ok"
	StatusAborted = "aborted"
	StatusError   = "error"
)

// OllamaMetrics carries the token and duration numbers extracted from an
// Ollama response (or its final streamed chunk).
type OllamaMetrics struct {
	Model              string
	TotalMS            float64
	LoadMS             float64
	PromptEvalMS       float64
	EvalMS             float64
	PromptTokens       int
	CachedPromptTokens int
	CompletionTokens   int
	TotalTokens        int
}

// AuditEvent is the telemetry payload published to the audit queue and stored
// in rag_audit_logs.
type AuditEvent struct {
	RequestID          string    `json:"request_id"`
	QuestionType       string    `json:"question_type"`
	Model              string    `json:"model"`
	Status             string    `json:"status"`
	RetrievalMS        float64   `json:"retrieval_ms"`
	OllamaTotalMS      float64   `json:"ollama_total_ms"`
	OllamaLoadMS       float64   `json:"ollama_load_ms"`
	PromptEvalMS       float64   `json:"prompt_eval_ms"`
	EvalMS             float64   `json:"eval_ms"`
	RagTotalMS         float64   `json:"rag_total_ms"`
	PromptTokens       int       `json:"prompt_tokens"`
	CachedPromptTokens int       `json:"cached_prompt_tokens"`
	CompletionTokens   int       `json:"completion_tokens"`
	TotalTokens        int       `json:"total_tokens"`
	CreatedAt          time.Time `json:"created_at,omitempty"`
}

// Recorder collects stage timings and token metrics for one RAG request.
// It is safe for concurrent use because stream callbacks may run on another goroutine.
type Recorder struct {
	mu           sync.Mutex
	RequestID    string
	QuestionType string
	model        string
	retrievalMS  float64
	ollama       OllamaMetrics
}

// NewRecorder creates a recorder for one request.
func NewRecorder(requestID, questionType string) *Recorder {
	if questionType == "" {
		questionType = QuestionTypeFactual
	}
	return &Recorder{RequestID: requestID, QuestionType: questionType}
}

// SetModel records the Ollama model that served the request.
func (r *Recorder) SetModel(model string) {
	if r == nil || model == "" {
		return
	}
	r.mu.Lock()
	r.model = model
	r.mu.Unlock()
}

// SetRetrievalMS records the retrieval stage duration in milliseconds.
func (r *Recorder) SetRetrievalMS(ms float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.retrievalMS = roundMS(ms)
	r.mu.Unlock()
}

// SetOllamaMetrics records the token and duration numbers from Ollama.
func (r *Recorder) SetOllamaMetrics(m OllamaMetrics) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if m.Model != "" {
		r.model = m.Model
	}
	r.ollama = OllamaMetrics{
		Model:              m.Model,
		TotalMS:            roundMS(m.TotalMS),
		LoadMS:             roundMS(m.LoadMS),
		PromptEvalMS:       roundMS(m.PromptEvalMS),
		EvalMS:             roundMS(m.EvalMS),
		PromptTokens:       m.PromptTokens,
		CachedPromptTokens: m.CachedPromptTokens,
		CompletionTokens:   m.CompletionTokens,
		TotalTokens:        m.TotalTokens,
	}
	r.mu.Unlock()
}

// Event builds the audit event for a terminal request status.
func (r *Recorder) Event(status string, ragTotal time.Duration) AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()

	model := r.model
	if model == "" {
		model = "unknown"
	}
	return AuditEvent{
		RequestID:          r.RequestID,
		QuestionType:       r.QuestionType,
		Model:              model,
		Status:             status,
		RetrievalMS:        r.retrievalMS,
		OllamaTotalMS:      r.ollama.TotalMS,
		OllamaLoadMS:       r.ollama.LoadMS,
		PromptEvalMS:       r.ollama.PromptEvalMS,
		EvalMS:             r.ollama.EvalMS,
		RagTotalMS:         roundMS(float64(ragTotal) / 1e6),
		PromptTokens:       r.ollama.PromptTokens,
		CachedPromptTokens: r.ollama.CachedPromptTokens,
		CompletionTokens:   r.ollama.CompletionTokens,
		TotalTokens:        r.ollama.TotalTokens,
		CreatedAt:          time.Now().UTC(),
	}
}

// roundMS keeps float columns readable without losing sub-millisecond precision.
func roundMS(ms float64) float64 {
	return math.Round(ms*1000) / 1000
}

// RecordModel records the model on the context's recorder, if present.
func RecordModel(ctx context.Context, model string) {
	if rec := RecorderFromContext(ctx); rec != nil {
		rec.SetModel(model)
	}
}

// RecordRetrievalMS records the retrieval stage timing on the context's recorder.
func RecordRetrievalMS(ctx context.Context, ms float64) {
	if rec := RecorderFromContext(ctx); rec != nil {
		rec.SetRetrievalMS(ms)
	}
}

// RecordOllamaMetrics records Ollama token/duration metrics on the context's recorder.
func RecordOllamaMetrics(ctx context.Context, model string, m OllamaMetrics) {
	rec := RecorderFromContext(ctx)
	if rec == nil {
		return
	}
	if m.Model == "" {
		m.Model = model
	}
	rec.SetOllamaMetrics(m)
}
