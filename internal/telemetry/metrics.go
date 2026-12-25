package telemetry

import (
	"context"
	"time"

	"github.com/vviveksharma/shardrelay/internal/logger"
	"gorm.io/gorm"
)

// LatencyMetrics is a latency percentile summary in milliseconds.
type LatencyMetrics struct {
	P50 float64 `json:"p50"`
	P90 float64 `json:"p90"`
	P95 float64 `json:"p95"`
}

// TokenMetrics summarizes token usage for one question type.
type TokenMetrics struct {
	AvgPrompt     float64 `json:"avg_prompt"`
	AvgCompletion float64 `json:"avg_completion"`
	P50Total      float64 `json:"p50_total"`
	P90Total      float64 `json:"p90_total"`
	P95Total      float64 `json:"p95_total"`
}

// QuestionTypeMetrics is one row of the GET /metrics/rag response.
type QuestionTypeMetrics struct {
	QuestionType     string         `json:"question_type"`
	Count            int64          `json:"count"`
	ErrorCount       int64          `json:"error_count"`
	RagLatencyMS     LatencyMetrics `json:"rag_latency_ms"`
	OllamaLatencyMS  LatencyMetrics `json:"ollama_latency_ms"`
	RetrievalLatency LatencyMetrics `json:"retrieval_latency_ms"`
	Tokens           TokenMetrics   `json:"tokens"`
}

// MetricsFilter narrows the audit log query.
type MetricsFilter struct {
	Since        time.Time
	QuestionType string
	// Status is "ok"/"aborted"/"error", or "all" to include every status.
	Status string
}

// MetricsStore reads aggregated metrics from rag_audit_logs.
type MetricsStore struct {
	db  *gorm.DB
	log *logger.Logger
}

// NewMetricsStore builds a read-only metrics store.
func NewMetricsStore(db *gorm.DB, log *logger.Logger) *MetricsStore {
	return &MetricsStore{db: db, log: logger.OrNop(log)}
}

type metricsRow struct {
	QuestionType  string  `gorm:"column:question_type"`
	Count         int64   `gorm:"column:count"`
	ErrorCount    int64   `gorm:"column:error_count"`
	RagP50        float64 `gorm:"column:rag_p50"`
	RagP90        float64 `gorm:"column:rag_p90"`
	RagP95        float64 `gorm:"column:rag_p95"`
	OllamaP50     float64 `gorm:"column:ollama_p50"`
	OllamaP90     float64 `gorm:"column:ollama_p90"`
	OllamaP95     float64 `gorm:"column:ollama_p95"`
	RetrievalP50  float64 `gorm:"column:retrieval_p50"`
	RetrievalP90  float64 `gorm:"column:retrieval_p90"`
	RetrievalP95  float64 `gorm:"column:retrieval_p95"`
	AvgPrompt     float64 `gorm:"column:avg_prompt"`
	AvgCompletion float64 `gorm:"column:avg_completion"`
	TotalP50      float64 `gorm:"column:total_p50"`
	TotalP90      float64 `gorm:"column:total_p90"`
	TotalP95      float64 `gorm:"column:total_p95"`
}

// QueryRAGMetrics runs the grouped percentile query.
func (s *MetricsStore) QueryRAGMetrics(ctx context.Context, filter MetricsFilter) ([]QuestionTypeMetrics, error) {
	query := `
		SELECT
			question_type,
			COUNT(*) AS count,
			COUNT(*) FILTER (WHERE status <> 'ok') AS error_count,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY rag_total_ms), 0)::double precision AS rag_p50,
			COALESCE(percentile_cont(0.90) WITHIN GROUP (ORDER BY rag_total_ms), 0)::double precision AS rag_p90,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY rag_total_ms), 0)::double precision AS rag_p95,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY ollama_total_ms), 0)::double precision AS ollama_p50,
			COALESCE(percentile_cont(0.90) WITHIN GROUP (ORDER BY ollama_total_ms), 0)::double precision AS ollama_p90,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY ollama_total_ms), 0)::double precision AS ollama_p95,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY retrieval_ms), 0)::double precision AS retrieval_p50,
			COALESCE(percentile_cont(0.90) WITHIN GROUP (ORDER BY retrieval_ms), 0)::double precision AS retrieval_p90,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY retrieval_ms), 0)::double precision AS retrieval_p95,
			COALESCE(AVG(prompt_tokens), 0)::double precision AS avg_prompt,
			COALESCE(AVG(completion_tokens), 0)::double precision AS avg_completion,
			COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY total_tokens), 0)::double precision AS total_p50,
			COALESCE(percentile_cont(0.90) WITHIN GROUP (ORDER BY total_tokens), 0)::double precision AS total_p90,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY total_tokens), 0)::double precision AS total_p95
		FROM rag_audit_logs
		WHERE created_at >= ?`

	args := []any{filter.Since}
	if filter.QuestionType != "" {
		query += ` AND question_type = ?`
		args = append(args, filter.QuestionType)
	}
	if filter.Status != "" && filter.Status != "all" {
		query += ` AND status = ?`
		args = append(args, filter.Status)
	}
	query += ` GROUP BY question_type ORDER BY question_type`

	var rows []metricsRow
	if err := s.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		s.log.Error("telemetry: query rag metrics failed", "error", err)
		return nil, err
	}

	out := make([]QuestionTypeMetrics, 0, len(rows))
	for _, row := range rows {
		out = append(out, QuestionTypeMetrics{
			QuestionType: row.QuestionType,
			Count:        row.Count,
			ErrorCount:   row.ErrorCount,
			RagLatencyMS: LatencyMetrics{P50: row.RagP50, P90: row.RagP90, P95: row.RagP95},
			OllamaLatencyMS: LatencyMetrics{
				P50: row.OllamaP50, P90: row.OllamaP90, P95: row.OllamaP95,
			},
			RetrievalLatency: LatencyMetrics{
				P50: row.RetrievalP50, P90: row.RetrievalP90, P95: row.RetrievalP95,
			},
			Tokens: TokenMetrics{
				AvgPrompt:     row.AvgPrompt,
				AvgCompletion: row.AvgCompletion,
				P50Total:      row.TotalP50,
				P90Total:      row.TotalP90,
				P95Total:      row.TotalP95,
			},
		})
	}
	return out, nil
}
