package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	fiberlogger "github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/joho/godotenv"
	"github.com/vviveksharma/shardrelay/aws"
	db "github.com/vviveksharma/shardrelay/db"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	"github.com/vviveksharma/shardrelay/internal/health"
	"github.com/vviveksharma/shardrelay/internal/jobs"
	logger "github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/middleware"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/internal/service"
	"github.com/vviveksharma/shardrelay/internal/telemetry"
	"github.com/vviveksharma/shardrelay/internal/workers"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, relying on system environment variables")
	}

	appLogger := logger.New(envOr("LOG_LEVEL", "info"))
	appLogger.Info("starting shardrelay", "log_level", envOr("LOG_LEVEL", "info"))

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	database := db.Connect()
	awsClients := aws.Connect(ctx, appLogger)
	maxConcurrent := envOr("MAX_CONCURRENT", constants.MaxConcurrent)
	num, err := strconv.ParseInt(maxConcurrent, 10, 64)
	if err != nil {
		log.Fatalf("conversion failed: %v", err)
	}
	appLogger.Info("dependencies ready", "rag_queue_url", awsClients.RAGQueueURL, "audit_queue_url", awsClients.AuditQueueURL)

	// Ollama connection request: greet on startup when the model is available.
	ollamaBaseURL := envOr("OLLAMA_BASE_URL", constants.DefaultOllamaBaseURL)
	chatModel := envOr("CHAT_MODEL", constants.DefaultChatModel)
	embedModels := envOr("EMBED_MODEL", constants.DefaultEmbedModel)
	keepAlive := envOr("OLLAMA_KEEP_ALIVE", constants.OllamaKeepAlive)
	// CHAT_MODEL_FAST routes short lookups; empty (or equal to CHAT_MODEL) disables routing.
	fastModel := strings.TrimSpace(envOr("CHAT_MODEL_FAST", constants.DefaultFastModel))
	if strings.TrimSpace(os.Getenv("CHAT_MODEL_FAST")) == "" {
		if _, ok := os.LookupEnv("CHAT_MODEL_FAST"); ok {
			fastModel = "" // explicitly set to empty disables routing
		}
	}
	numPredict := envIntOr(appLogger, "NUM_PREDICT", constants.DefaultNumPredict)
	numPredictFast := envIntOr(appLogger, "NUM_PREDICT_FAST", constants.DefaultNumPredictFast)
	if numPredict >= ollama.ContextWindow {
		appLogger.Warn("NUM_PREDICT leaves no room for the prompt inside num_ctx", "num_predict", numPredict, "num_ctx", ollama.ContextWindow)
	}
	if numPredictFast >= ollama.ContextWindow {
		appLogger.Warn("NUM_PREDICT_FAST leaves no room for the prompt inside num_ctx", "num_predict_fast", numPredictFast, "num_ctx", ollama.ContextWindow)
	}
	// Dependency injection: repository -> service -> handler.
	docRepo := repository.NewRepository(database, appLogger)
	tenantRepo := repository.NewTenantRepository(database, appLogger)
	sessionRepo := repository.NewTenantSessionRepository(database, appLogger)
	ollamaClient := ollama.New(ollamaBaseURL, chatModel, fastModel, embedModels, keepAlive, numPredict, numPredictFast, num, docRepo, appLogger)
	if v := strings.TrimSpace(os.Getenv("OLLAMA_NUM_THREAD")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			ollamaClient.NumThread = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("OLLAMA_THINK")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			ollamaClient.Think = &b
		}
	}
	routing := "disabled"
	if fastModel != "" && fastModel != chatModel {
		routing = fastModel
	}
	appLogger.Info("ollama client configured", "chat_model", chatModel, "fast_model", routing, "embed_model", embedModels, "keep_alive", keepAlive, "num_predict", numPredict, "num_predict_fast", numPredictFast)

	welcomeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	welcome, err := ollamaClient.Generate(welcomeCtx, constants.OllamaWelcomePrompt)
	cancel()
	if err != nil {
		appLogger.Warn("ollama unavailable at startup", "base_url", ollamaBaseURL, "model", chatModel, "error", err)
	} else {
		appLogger.Info("ollama ready", "model", chatModel, "reply", strings.TrimSpace(welcome))
	}

	//   docSvc := service.NewDocumentService(docRepo, awsClients)
	docSvc := service.NewDocumentService(docRepo, awsClients, appLogger)

	// Audit telemetry: request handlers publish without blocking into a bounded
	// local buffer; a background goroutine forwards events to audit-log-queue.
	// The batch consumer polls that queue and upserts into rag_audit_logs.
	auditPublisher := telemetry.NewSQSAuditPublisher(awsClients.SQS, awsClients.AuditQueueURL, telemetry.DefaultQueueCapacity, appLogger)
	publisherCtx, cancelPublisher := context.WithCancel(context.Background())
	publisherDone := make(chan struct{})
	go func() {
		defer close(publisherDone)
		if err := auditPublisher.Run(publisherCtx); err != nil {
			appLogger.Error("audit publisher stopped with error", "error", err)
		}
	}()

	auditConsumer := telemetry.NewSQSBatchConsumer(awsClients.SQS, awsClients.AuditQueueURL, database, telemetry.DefaultBatchSize, telemetry.DefaultFlushInterval, appLogger)
	consumerCtx, cancelConsumer := context.WithCancel(context.Background())
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		if err := auditConsumer.Run(consumerCtx); err != nil {
			appLogger.Error("audit consumer stopped with error", "error", err)
		}
	}()

	docHandler := handlers.NewDocumentHandler(docSvc, appLogger, ollamaClient, auditPublisher)

	adminUserNames := envList("ADMIN_USER_NAMES")
	if len(adminUserNames) == 0 {
		appLogger.Warn("ADMIN_USER_NAMES is empty: GET /tenants is disabled for every tenant")
	}
	tenantSvc := service.NewTenantService(
		tenantRepo,
		sessionRepo,
		envOr("JWT_SECRET", constants.DefaultJWTSecret),
		constants.TenantSessionTTL,
		adminUserNames,
		appLogger,
	)
	tenantHandler := handlers.NewTenantHandler(tenantSvc, appLogger)
	healthHandler := handlers.NewHealthHandler(health.New(database, awsClients, ollamaClient), appLogger)
	metricsHandler := handlers.NewMetricsHandler(telemetry.NewMetricsStore(database, appLogger), appLogger)

	// Start 5-worker RAG pool tracked by a WaitGroup
	workerClient := workers.NewRAGWorker(awsClients, ollamaClient, docRepo, appLogger)
	docSvc.SetReindexer(workerClient)
	go workerClient.StartPool(ctx, 5)

	// Purge expired and revoked tenant sessions every few hours.
	go jobs.StartSessionCleanup(ctx, sessionRepo, constants.SessionCleanupInterval, appLogger)

	app := fiber.New(fiber.Config{
		BodyLimit:    constants.MaxRequestBodyBytes,
		ReadTimeout:  constants.ServerReadTimeout,
		WriteTimeout: constants.ServerWriteTimeout,
		IdleTimeout:  constants.ServerIdleTimeout,
	})
	app.Use(fiberlogger.New())

	healthHandler.Register(app)
	metricsHandler.Register(app)

	api := app.Group("/api/v1")

	// Public tenant routes: registration, login and key rotation. All three run
	// bcrypt, so they share the per-IP limiter.
	authLimiter := middleware.AuthRateLimiter(constants.AuthRateLimitMax, constants.AuthRateLimitWindow)
	tenantHandler.RegisterPublic(api, authLimiter)

	// Tenant management routes require a live login session.
	tentantAuth := middleware.JWTAuth(tenantSvc, appLogger)
	tenantHandler.RegisterProtected(api, tentantAuth)

	// Document and chat routes require a per-tenant API key; the middleware
	// stores the tenant id and every query below is scoped to it.
	docHandler.Register(api, middleware.APIKeyAuth(tenantRepo, appLogger))

	port := envOr("PORT", "8080")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		appLogger.Info("http server listening", "port", port)
		defer wg.Done()
		if err := app.Listen(":" + port); err != nil {
			appLogger.Error("http server stopped", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		appLogger.Info("shutdown signal received")
		_ = app.Shutdown()
	}()
	wg.Wait()

	// Drain buffered events to audit-queue, then flush the consumer's DB batch.
	cancelPublisher()
	<-publisherDone
	cancelConsumer()
	<-consumerDone
}

// envList splits a comma-separated environment variable into trimmed values.
func envList(key string) []string {
	raw := os.Getenv(key)
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			values = append(values, part)
		}
	}
	return values
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

// envIntOr parses a positive integer env var and fails fast on an invalid value.
func envIntOr(appLog *logger.Logger, key, fallback string) int {
	raw := envOr(key, fallback)
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		appLog.Error("invalid integer environment variable", "key", key, "value", raw)
		log.Fatalf("%s must be a positive integer, got %q", key, raw)
	}
	return n
}
