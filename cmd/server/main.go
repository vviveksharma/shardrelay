package main

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	fiberlogger "github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/joho/godotenv"
	"github.com/vviveksharma/shardrelay/aws"
	db "github.com/vviveksharma/shardrelay/db"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/handlers"
	logger "github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/internal/service"
	"github.com/vviveksharma/shardrelay/internal/workers"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, relying on system environment variables")
	}

	appLogger := logger.New(envOr("LOG_LEVEL", "info"))
	appLogger.Info("starting shardrelay", "log_level", envOr("LOG_LEVEL", "info"))

	ctx := context.Background()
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
	// CHAT_MODEL_FAST is optional: empty (or equal to CHAT_MODEL) disables routing.
	fastModel := strings.TrimSpace(os.Getenv("CHAT_MODEL_FAST"))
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
	ollamaClient := ollama.New(ollamaBaseURL, chatModel, fastModel, embedModels, keepAlive, numPredict, numPredictFast, num, docRepo, appLogger)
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

	docHandler := handlers.NewDocumentHandler(docSvc, appLogger, ollamaClient)

	// Start 5-worker RAG pool tracked by a WaitGroup
	workerClient := workers.NewRAGWorker(awsClients, ollamaClient, docRepo, appLogger)
	go workerClient.StartPool(ctx, 5)

	app := fiber.New()
	app.Use(fiberlogger.New())

	api := app.Group("/api/v1")
	docHandler.Register(api)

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
	wg.Wait()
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
