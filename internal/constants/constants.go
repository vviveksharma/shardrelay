package constants

import "time"

// Document indexing statuses.
const (
	StatusPending    = "PENDING"
	StatusProcessing = "PROCESSING"
	StatusIndexed    = "INDEXED"
	StatusFailed     = "FAILED"
	// StatusNeedsReview means extraction produced empty or garbled text.
	StatusNeedsReview = "needs_review"
)

// DefaultNamespace is used when a caller does not provide a namespace.
const DefaultNamespace = "default"

// PresignExpiry is how long an S3 upload URL stays valid.
const PresignExpiry = 15 * time.Minute

// Tenancy / auth defaults.
const (
	// TenantSessionTTL is how long a login JWT and its session row stay valid.
	TenantSessionTTL = 24 * time.Hour
	// APIKeyHeader is the header every document request must carry.
	APIKeyHeader = "X-API-Key"
	// TenantIDLocalKey is the fiber Locals key set by the auth middleware.
	TenantIDLocalKey = "tenant_id"
	// DefaultJWTSecret is only used when JWT_SECRET is not configured (local dev).
	DefaultJWTSecret = "shardrelay-dev-jwt-secret"
	// SessionCleanupInterval is how often expired/revoked sessions are purged.
	SessionCleanupInterval = 4 * time.Hour
)

// HTTP server and abuse limits.
const (
	// ServerReadTimeout bounds how long a client may take to send a full request.
	ServerReadTimeout = 10 * time.Second
	// ServerWriteTimeout is above the 2-minute SSE chat stream deadline so
	// streamed answers are not cut off.
	ServerWriteTimeout = 5 * time.Minute
	// ServerIdleTimeout closes idle keep-alive connections.
	ServerIdleTimeout = 60 * time.Second
	// MaxRequestBodyBytes caps JSON request bodies. Uploads never pass through
	// the API, they go straight to S3 via a presigned URL.
	MaxRequestBodyBytes = 1 << 20 // 1 MiB
	// AuthRateLimitMax is how many credential attempts one client IP may make
	// inside AuthRateLimitWindow before receiving 429. This guards the bcrypt
	// work done by login and API-key rotation.
	AuthRateLimitMax    = 10
	AuthRateLimitWindow = time.Minute
)

// Ollama defaults.
const (
	DefaultOllamaBaseURL = "http://localhost:11434"
	DefaultChatModel     = "llama3.1:8b"
	DefaultFastModel     = "qwen2.5:3b-instruct"
	DefaultEmbedModel    = "nomic-embed-text:latest"
	OllamaWelcomePrompt  = "Reply with exactly: welcome to sharedrelay"
	MaxConcurrent        = "1"
	// Generation budgets in tokens: room for a full answer on the main model, less on the fast tier.
	DefaultNumPredict     = "240"
	DefaultNumPredictFast = "90"
	// OllamaKeepAlive keeps the model and its KV cache resident; a reload costs ~840ms.
	OllamaKeepAlive = "30m"
)
