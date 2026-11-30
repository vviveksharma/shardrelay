package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	logger "github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"golang.org/x/sync/semaphore"
)

// Client is a minimal Ollama HTTP client.
type Client struct {
	baseURL        string
	chatModel      string
	fastModel      string
	embedModel     string
	keepAlive      string
	numPredict     int
	numPredictFast int
	http           *http.Client
	Sem            *semaphore.Weighted
	RepoLayer      repository.IRepository
	log            *logger.Logger
}

// ContextWindow is the num_ctx requested from Ollama; prompt and generated tokens share it.
const ContextWindow = 4096

// New builds a client; empty fastModel disables routing.
func New(baseURL, chatModel, fastModel, embedModel, keepAlive string, numPredict, numPredictFast int, maxConcurrent int64, repo repository.IRepository, log *logger.Logger) *Client {
	return &Client{
		baseURL:        strings.TrimRight(baseURL, "/"),
		chatModel:      chatModel,
		fastModel:      strings.TrimSpace(fastModel),
		embedModel:     embedModel,
		keepAlive:      keepAlive,
		numPredict:     numPredict,
		numPredictFast: numPredictFast,
		http:           &http.Client{Timeout: 2 * time.Minute},
		Sem:            semaphore.NewWeighted(maxConcurrent),
		RepoLayer:      repo,
		log:            logger.OrNop(log),
	}
}

// numPredictFor returns the tier's configured budget, smaller for the fast model.
func (c *Client) numPredictFor(model string) int {
	if c.fastModel != "" && c.fastModel != c.chatModel && model == c.fastModel {
		return c.numPredictFast
	}
	return c.numPredict
}

// promptBytesPerToken is conservative (measured ~4.2) so the prompt is over-estimated, never under.
const promptBytesPerToken = 3.5

// minGenerationBudget is the smallest useful answer before we warn about the prompt size.
const minGenerationBudget = 64

// estimatePromptTokens approximates prompt tokens from byte size plus chat-template overhead.
func estimatePromptTokens(systemPrompt, userPrompt string) int {
	bytes := len(systemPrompt) + len(userPrompt)
	return int(float64(bytes)/promptBytesPerToken) + 16
}

// generationBudget caps the tier budget by what num_ctx has left after the prompt.
func (c *Client) generationBudget(model, systemPrompt, userPrompt string) int {
	budget := c.numPredictFor(model)
	promptTokens := estimatePromptTokens(systemPrompt, userPrompt)
	remaining := ContextWindow - promptTokens - 16

	if remaining < minGenerationBudget {
		c.log.Warn("ollama: prompt nearly fills num_ctx; generation budget squeezed",
			"model", model,
			"prompt_tokens_estimate", promptTokens,
			"num_ctx", ContextWindow,
			"remaining_tokens", remaining,
		)
		if remaining < 1 {
			remaining = 1
		}
	}

	if budget > remaining {
		c.log.Debug("ollama: generation budget reduced to fit num_ctx",
			"model", model,
			"configured_num_predict", budget,
			"effective_num_predict", remaining,
			"prompt_tokens_estimate", promptTokens,
		)
		return remaining
	}
	return budget
}

// Routing thresholds: only short, single-part lookups go to the fast model.
const (
	routingMaxWords = 12
	routingMinWords = 2
)

// complexCues mark questions that need synthesis and therefore the main model.
var complexCues = []string{
	"compare", "contrast", "difference", "vs.", "versus",
	"why", "explain", "summar", "analy", "evaluat", "critique",
	"trade-off", "tradeoff", "design", "architect", "implement",
	"derive", "prove", "step by step", "in detail", "walk me",
	"how does", "how do", "implications", "consequences", "recommend",
}

// chooseModel picks the model for a question and returns a loggable reason.
func (c *Client) chooseModel(question string) (model, reason string) {
	if c.fastModel == "" || c.fastModel == c.chatModel {
		return c.chatModel, "routing disabled"
	}

	q := strings.ToLower(strings.TrimSpace(question))
	if words := len(strings.Fields(q)); words > routingMaxWords {
		return c.chatModel, "long question"
	} else if words < routingMinWords {
		return c.chatModel, "too short to classify"
	}
	if strings.Count(q, "?") > 1 {
		return c.chatModel, "multi-part question"
	}
	for _, cue := range complexCues {
		if strings.Contains(q, cue) {
			return c.chatModel, "complex cue: " + cue
		}
	}

	return c.fastModel, "short lookup"
}

type generateRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type generateResponse struct {
	Response string `json:"response"`
	Error    string `json:"error"`
}

// Generate sends a one-shot prompt to the configured chat model.
func (c *Client) Generate(ctx context.Context, prompt string) (string, error) {
	body, err := json.Marshal(generateRequest{
		Model:  c.chatModel,
		Prompt: prompt,
		Stream: false,
	})
	if err != nil {
		return "", fmt.Errorf("encode generate request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build generate request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("call ollama: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("ollama returned %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}

	var out generateResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode generate response: %w", err)
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}

	return out.Response, nil
}

func (c *Client) GenerateEmbeddings(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	reqBody, err := json.Marshal(contracts.EmbedRequest{
		Model: c.embedModel,
		Input: texts,
	})
	if err != nil {
		return nil, fmt.Errorf("encode embed request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/embed", bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("build embed request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call ollama embed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("ollama embed returned %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}

	var result contracts.EmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode embed response: %w", err)
	}
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	if len(result.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embedding count mismatch: got %d, want %d", len(result.Embeddings), len(texts))
	}

	return result.Embeddings, nil
}

// GenerateEmbedding embeds a single string (useful for query-time search).
func (c *Client) GenerateEmbedding(ctx context.Context, text string) ([]float32, error) {
	vecs, err := c.GenerateEmbeddings(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

func formatVector(vec []float32) string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, v := range vec {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(v), 'f', -1, 32))
	}
	sb.WriteByte(']')
	return sb.String()
}

// noContextAnswer is returned when retrieval finds nothing above the threshold.
const noContextAnswer = "I couldn't find relevant information in the uploaded documents to answer that."

// preparedQuery is the retrieval half of an answer, shared by both chat paths.
type preparedQuery struct {
	systemPrompt string
	userPrompt   string
	citations    []contracts.Citation
}

// StreamCallbacks receives citations once then token deltas; an error aborts generation.
type StreamCallbacks struct {
	OnCitations func(citations []contracts.Citation) error
	OnToken     func(delta string) error
}

func (s *Client) AnswerQuestion(ctx context.Context, req contracts.QueryRequest) (*contracts.QueryResponse, error) {
	prepared, err := s.prepareAnswer(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(prepared.citations) == 0 {
		return &contracts.QueryResponse{
			Answer:    noContextAnswer,
			Citations: []contracts.Citation{},
		}, nil
	}

	// 4. Call Ollama /api/chat with the routed model
	answer, err := s.callOllamaChat(ctx, s.route(req.Question), prepared.systemPrompt, prepared.userPrompt)
	if err != nil {
		return nil, fmt.Errorf("ollama generation: %w", err)
	}

	return &contracts.QueryResponse{
		Answer:    answer,
		Citations: prepared.citations,
	}, nil
}

// AnswerQuestionStream is AnswerQuestion with token-by-token delivery via cb.
func (s *Client) AnswerQuestionStream(ctx context.Context, req contracts.QueryRequest, cb StreamCallbacks) (*contracts.QueryResponse, error) {
	prepared, err := s.prepareAnswer(ctx, req)
	if err != nil {
		return nil, err
	}

	if len(prepared.citations) == 0 {
		if cb.OnCitations != nil {
			if err := cb.OnCitations([]contracts.Citation{}); err != nil {
				return nil, err
			}
		}
		if cb.OnToken != nil {
			if err := cb.OnToken(noContextAnswer); err != nil {
				return nil, err
			}
		}
		return &contracts.QueryResponse{Answer: noContextAnswer, Citations: []contracts.Citation{}}, nil
	}

	if cb.OnCitations != nil {
		if err := cb.OnCitations(prepared.citations); err != nil {
			return nil, err
		}
	}

	answer, err := s.callOllamaChatStream(ctx, s.route(req.Question), prepared.systemPrompt, prepared.userPrompt, cb.OnToken)
	if err != nil {
		return nil, fmt.Errorf("ollama generation: %w", err)
	}

	return &contracts.QueryResponse{Answer: answer, Citations: prepared.citations}, nil
}

// route logs and returns the model chosen for this question.
func (s *Client) route(question string) string {
	model, reason := s.chooseModel(question)
	s.log.Debug("ollama: model routed", "model", model, "reason", reason)
	return model
}

// prepareAnswer embeds, retrieves and builds the prompt; no citations means no match.
func (s *Client) prepareAnswer(ctx context.Context, req contracts.QueryRequest) (*preparedQuery, error) {
	req.Question = strings.TrimSpace(req.Question)
	req.DocID = strings.TrimSpace(req.DocID)
	if req.Question == "" {
		return nil, errors.New("question is required")
	}
	if req.TopK <= 0 {
		req.TopK = 3
	} else if req.TopK > 15 {
		req.TopK = 15
	}

	// 1. Embed the user's question with configured embedModel
	vectors, err := s.GenerateEmbedding(ctx, req.Question)
	if err != nil {
		return nil, fmt.Errorf("embed query: %w", err)
	}
	queryVecStr := formatVector(vectors)

	// 2. Retrieve top-K matching chunks
	chunks, err := s.RepoLayer.SearchSimilarChunks(ctx, queryVecStr, req.DocID, req.TopK, 0.45)
	if err != nil {
		return nil, fmt.Errorf("vector search: %w", err)
	}
	if len(chunks) == 0 {
		return &preparedQuery{citations: []contracts.Citation{}}, nil
	}

	// 3. Format context blocks + collect citations
	var contextBuilder strings.Builder
	citations := make([]contracts.Citation, 0, len(chunks))

	for i, c := range chunks {
		var meta contracts.ChunkMetadata
		_ = json.Unmarshal(c.Metadata, &meta)

		fmt.Fprintf(&contextBuilder, "[Source %d | %s | chunk %d]\n%s\n\n",
			i+1, meta.Filename, c.ChunkIndex, c.Content)

		citations = append(citations, contracts.Citation{
			DocID:      c.DocID,
			ChunkIndex: c.ChunkIndex,
			Filename:   meta.Filename,
			Similarity: math.Round(c.Similarity*1000) / 1000,
		})
	}

	systemPrompt := `You are a precise technical assistant. Answer the user's question using ONLY the provided context blocks.
Rules:
- Cite sources inline using [Source N] whenever you state a fact from the context.
- If the context does not contain enough information to answer the question, explicitly say you do not have enough information in the documents.
- Do not invent facts or extrapolate beyond the provided text.`

	userPrompt := fmt.Sprintf("Context:\n%s\nQuestion: %s", contextBuilder.String(), req.Question)

	return &preparedQuery{
		systemPrompt: systemPrompt,
		userPrompt:   userPrompt,
		citations:    citations,
	}, nil
}

type ollamaChatReq struct {
	Model     string              `json:"model"`
	Messages  []ollamaChatMessage `json:"messages"`
	Stream    bool                `json:"stream"`
	Options   map[string]any      `json:"options,omitempty"`
	KeepAlive string              `json:"keep_alive,omitempty"`
}

type ollamaChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatTimings are Ollama's counters; a small PromptEvalDuration means a KV-cache hit.
type chatTimings struct {
	TotalDuration      int64  `json:"total_duration"`
	LoadDuration       int64  `json:"load_duration"`
	PromptEvalCount    int    `json:"prompt_eval_count"`
	PromptEvalDuration int64  `json:"prompt_eval_duration"`
	EvalCount          int    `json:"eval_count"`
	EvalDuration       int64  `json:"eval_duration"`
	DoneReason         string `json:"done_reason"`
}

type ollamaChatResp struct {
	Message ollamaChatMessage `json:"message"`
	chatTimings
}

// ollamaChatStreamResp is one NDJSON line; timings appear on the final line only.
type ollamaChatStreamResp struct {
	Message ollamaChatMessage `json:"message"`
	Done    bool              `json:"done"`
	Error   string            `json:"error"`
	chatTimings
}

// prefillCacheHitTPS separates cached (~16k tok/s) from cold (~500 tok/s) prefill.
const prefillCacheHitTPS = 2000

func ms(nanos int64) float64 {
	return math.Round(float64(nanos) / 1e6)
}

// logChatTimings records prefill/generation throughput for every request.
func (c *Client) logChatTimings(model string, numPredict int, t chatTimings, elapsed time.Duration) {
	prefillMS := float64(t.PromptEvalDuration) / 1e6
	genMS := float64(t.EvalDuration) / 1e6

	prefillTPS := 0.0
	if prefillMS > 0 {
		prefillTPS = float64(t.PromptEvalCount) / (prefillMS / 1000)
	}
	genTPS := 0.0
	if genMS > 0 {
		genTPS = float64(t.EvalCount) / (genMS / 1000)
	}

	c.log.Info("ollama: chat timings",
		"model", model,
		"num_predict", numPredict,
		"prefix_cached", t.PromptEvalCount > 0 && prefillTPS >= prefillCacheHitTPS,
		"prefill_tokens", t.PromptEvalCount,
		"prefill_ms", ms(t.PromptEvalDuration),
		"prefill_tokens_per_sec", math.Round(prefillTPS),
		"gen_tokens", t.EvalCount,
		"gen_ms", ms(t.EvalDuration),
		"tokens_per_sec", math.Round(genTPS),
		"load_ms", ms(t.LoadDuration),
		"total_ms", ms(t.TotalDuration),
		"done_reason", t.DoneReason,
		"elapsed_ms", elapsed.Milliseconds(),
	)

	if t.DoneReason == "length" {
		c.log.Warn("ollama: answer truncated at num_predict", "model", model, "num_predict", numPredict, "gen_tokens", t.EvalCount)
	}
}

// chatPayload builds the request with the exact numPredict that gets logged.
func (c *Client) chatPayload(model string, numPredict int, systemPrompt, userPrompt string, stream bool) ollamaChatReq {
	return ollamaChatReq{
		Model:     model,
		Stream:    stream,
		KeepAlive: c.keepAlive,
		Options: map[string]any{
			"temperature": 0.1,
			"num_ctx":     ContextWindow,
			"num_predict": numPredict,
			"num_thread":  runtime.NumCPU(),
		},
		Messages: []ollamaChatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
	}
}

// callOllamaChatStream decodes the NDJSON stream, forwards deltas and returns the full answer.
func (s *Client) callOllamaChatStream(ctx context.Context, model, systemPrompt, userPrompt string, onToken func(string) error) (string, error) {
	started := time.Now()
	numPredict := s.generationBudget(model, systemPrompt, userPrompt)
	body, err := json.Marshal(s.chatPayload(model, numPredict, systemPrompt, userPrompt, true))
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama status %d: %s", resp.StatusCode, string(errBody))
	}

	var (
		full    strings.Builder
		timings chatTimings
	)
	dec := json.NewDecoder(resp.Body)
	for {
		var chunk ollamaChatStreamResp
		if err := dec.Decode(&chunk); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
		if chunk.Error != "" {
			return "", errors.New(chunk.Error)
		}

		if chunk.Message.Content != "" {
			full.WriteString(chunk.Message.Content)
			if onToken != nil {
				if err := onToken(chunk.Message.Content); err != nil {
					return full.String(), err
				}
			}
		}
		if chunk.Done {
			timings = chunk.chatTimings
			break
		}
	}

	s.logChatTimings(model, numPredict, timings, time.Since(started))
	return full.String(), nil
}

func (s *Client) callOllamaChat(ctx context.Context, model, systemPrompt, userPrompt string) (string, error) {
	started := time.Now()
	numPredict := s.generationBudget(model, systemPrompt, userPrompt)
	payload := s.chatPayload(model, numPredict, systemPrompt, userPrompt, false)

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama status %d: %s", resp.StatusCode, string(errBody))
	}

	var parsed ollamaChatResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}

	s.logChatTimings(model, numPredict, parsed.chatTimings, time.Since(started))
	return parsed.Message.Content, nil
}
