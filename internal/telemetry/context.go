package telemetry

import (
	"context"
	"strings"
)

// Question type labels used by the audit log and metrics endpoint.
const (
	QuestionTypeFactual       = "factual"
	QuestionTypeMultiHop      = "multi_hop"
	QuestionTypeSummarization = "summarization"
	QuestionTypeOutOfScope    = "out_of_scope"
)

type ctxKey int

const (
	requestIDKey ctxKey = iota
	questionTypeKey
	recorderKey
)

// WithRequestID stores the unique request id in the context.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDKey, requestID)
}

// RequestIDFromContext returns the request id stored in ctx, if any.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

// WithQuestionType stores the question type label in the context.
func WithQuestionType(ctx context.Context, questionType string) context.Context {
	return context.WithValue(ctx, questionTypeKey, questionType)
}

// QuestionTypeFromContext returns the question type stored in ctx, if any.
func QuestionTypeFromContext(ctx context.Context) string {
	qt, _ := ctx.Value(questionTypeKey).(string)
	return qt
}

// WithRecorder stores the per-request telemetry recorder in the context.
func WithRecorder(ctx context.Context, rec *Recorder) context.Context {
	return context.WithValue(ctx, recorderKey, rec)
}

// RecorderFromContext returns the recorder stored in ctx, or nil.
func RecorderFromContext(ctx context.Context) *Recorder {
	rec, _ := ctx.Value(recorderKey).(*Recorder)
	return rec
}

// WithCapture attaches the request id, question type and recorder to one context.
func WithCapture(ctx context.Context, rec *Recorder) context.Context {
	ctx = WithRequestID(ctx, rec.RequestID)
	ctx = WithQuestionType(ctx, rec.QuestionType)
	return WithRecorder(ctx, rec)
}

// ClassifyQuestionType derives a coarse question_type label from the question.
// Callers may also supply an explicit label, which takes precedence.
func ClassifyQuestionType(question string) string {
	q := strings.ToLower(strings.TrimSpace(question))
	if q == "" {
		return QuestionTypeFactual
	}

	outOfScopeCues := []string{
		"out of scope", "out-of-scope", "outside the document", "not in the document",
		"unrelated", "irrelevant", "stock price", "weather forecast", "tell me a joke",
	}
	for _, cue := range outOfScopeCues {
		if strings.Contains(q, cue) {
			return QuestionTypeOutOfScope
		}
	}

	summarizationCues := []string{
		"summarize", "summarise", "summary", "overview", "recap", "tl;dr",
		"list all", "list every", "key points", "main points",
	}
	for _, cue := range summarizationCues {
		if strings.Contains(q, cue) {
			return QuestionTypeSummarization
		}
	}

	multiHopCues := []string{
		"compare", "contrast", "difference between", "versus", " vs ", "vs.",
		"relationship between", "how does", "how do", "why ", "why?",
		"explain", "across all", "both ", "between ", "trade-off", "tradeoff",
	}
	for _, cue := range multiHopCues {
		if strings.Contains(q, cue) {
			return QuestionTypeMultiHop
		}
	}

	return QuestionTypeFactual
}
