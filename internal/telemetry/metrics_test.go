package telemetry

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestMetricsStore_QueryRAGMetrics(t *testing.T) {
	db, mock := newMockDB(t)
	store := NewMetricsStore(db, nil)

	since := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT.*percentile_cont\(0\.50\).*percentile_cont\(0\.90\).*percentile_cont\(0\.95\).*FROM rag_audit_logs.*WHERE created_at >= \$1 AND question_type = \$2 AND status = \$3.*GROUP BY question_type`).
		WithArgs(since, "factual", "ok").
		WillReturnRows(sqlmock.NewRows([]string{
			"question_type", "count", "error_count",
			"rag_p50", "rag_p90", "rag_p95",
			"ollama_p50", "ollama_p90", "ollama_p95",
			"retrieval_p50", "retrieval_p90", "retrieval_p95",
			"avg_prompt", "avg_completion", "total_p50", "total_p90", "total_p95",
		}).AddRow(
			"factual", 10, 0,
			100.0, 200.0, 250.0,
			80.0, 180.0, 230.0,
			5.0, 10.0, 12.0,
			30.0, 40.0, 70.0, 90.0, 110.0,
		))

	got, err := store.QueryRAGMetrics(context.Background(), MetricsFilter{
		Since:        since,
		QuestionType: "factual",
		Status:       "ok",
	})
	if err != nil {
		t.Fatalf("query metrics: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 group, got %d", len(got))
	}
	g := got[0]
	if g.QuestionType != "factual" || g.Count != 10 || g.ErrorCount != 0 {
		t.Fatalf("unexpected group header: %+v", g)
	}
	if g.RagLatencyMS.P50 != 100 || g.RagLatencyMS.P90 != 200 || g.RagLatencyMS.P95 != 250 {
		t.Fatalf("unexpected rag latency: %+v", g.RagLatencyMS)
	}
	if g.OllamaLatencyMS.P50 != 80 || g.OllamaLatencyMS.P90 != 180 || g.OllamaLatencyMS.P95 != 230 {
		t.Fatalf("unexpected ollama latency: %+v", g.OllamaLatencyMS)
	}
	if g.RetrievalLatency.P50 != 5 || g.RetrievalLatency.P90 != 10 || g.RetrievalLatency.P95 != 12 {
		t.Fatalf("unexpected retrieval latency: %+v", g.RetrievalLatency)
	}
	if g.Tokens.AvgPrompt != 30 || g.Tokens.AvgCompletion != 40 ||
		g.Tokens.P50Total != 70 || g.Tokens.P90Total != 90 || g.Tokens.P95Total != 110 {
		t.Fatalf("unexpected token breakdown: %+v", g.Tokens)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sql expectations: %v", err)
	}
}

func TestMetricsStore_StatusAllOmitsStatusFilter(t *testing.T) {
	db, mock := newMockDB(t)
	store := NewMetricsStore(db, nil)

	since := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`WHERE created_at >= \$1 GROUP BY question_type ORDER BY question_type`).
		WithArgs(since).
		WillReturnRows(sqlmock.NewRows([]string{
			"question_type", "count", "error_count",
			"rag_p50", "rag_p90", "rag_p95",
			"ollama_p50", "ollama_p90", "ollama_p95",
			"retrieval_p50", "retrieval_p90", "retrieval_p95",
			"avg_prompt", "avg_completion", "total_p50", "total_p90", "total_p95",
		}))

	if _, err := store.QueryRAGMetrics(context.Background(), MetricsFilter{Since: since, Status: "all"}); err != nil {
		t.Fatalf("query metrics: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sql expectations: %v", err)
	}
}
