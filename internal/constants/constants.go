package constants

import "time"

// Document indexing statuses.
const (
	StatusPending    = "PENDING"
	StatusProcessing = "PROCESSING"
	StatusIndexed    = "INDEXED"
	StatusFailed     = "FAILED"
)

// DefaultNamespace is used when a caller does not provide a namespace.
const DefaultNamespace = "default"

// PresignExpiry is how long an S3 upload URL stays valid.
const PresignExpiry = 15 * time.Minute

// Ollama defaults.
const (
	DefaultOllamaBaseURL = "http://localhost:11434"
	DefaultChatModel     = "qwen2.5:3b-instruct"
	DefaultEmbedModel    = "nomic-embed-text"
	OllamaWelcomePrompt  = "Reply with exactly: welcome to sharedrelay"
	MaxConcurrent        = "2"
	// Generation budgets in tokens: room for a full answer on the main model, less on the fast tier.
	DefaultNumPredict     = "768"
	DefaultNumPredictFast = "384"
	// OllamaKeepAlive keeps the model and its KV cache resident; a reload costs ~840ms.
	OllamaKeepAlive = "30m"
)
