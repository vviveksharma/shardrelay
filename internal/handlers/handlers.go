package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/debug"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/service"
	"github.com/vviveksharma/shardrelay/internal/telemetry"
)

// DocumentHandler exposes the document CRUD endpoints.
type DocumentHandler struct {
	svc          service.IDocument
	log          *logger.Logger
	ollamaClient *ollama.Client
	publisher    telemetry.Publisher
}

// NewDocumentHandler injects the document service and an optional audit publisher.
func NewDocumentHandler(svc service.IDocument, log *logger.Logger, ollamaClient *ollama.Client, publishers ...telemetry.Publisher) *DocumentHandler {
	h := &DocumentHandler{svc: svc, log: logger.OrNop(log), ollamaClient: ollamaClient}
	if len(publishers) > 0 {
		h.publisher = publishers[0]
	}
	return h
}

// publishAudit asynchronously enqueues the request's telemetry event.
func (h *DocumentHandler) publishAudit(rec *telemetry.Recorder, status string, started time.Time) {
	if h.publisher == nil || rec == nil {
		return
	}
	h.publisher.Publish(rec.Event(status, time.Since(started)))
}

// Register mounts the document routes on the given router. The provided
// middleware (normally APIKeyAuth) runs first and supplies the tenant id.
func (h *DocumentHandler) Register(router fiber.Router, mw ...fiber.Handler) {
	post := func(path string, handler fiber.Handler) { registerRoute(router.Post, path, mw, handler) }
	get := func(path string, handler fiber.Handler) { registerRoute(router.Get, path, mw, handler) }

	post("/documents", h.CreateDocument)
	get("/documents", h.ListDocuments)
	get("/documents/:id", h.GetDocument)
	registerRoute(router.Delete, "/documents/:id", mw, h.DeleteDocument)
	post("/documents/:id/reingest", h.ReingestDocument)
	post("/chat", h.HandleChat)
	post("/chat/stream", h.HandleChatStream)
}

// registerRoute adapts an optional middleware chain to fiber v3's
// (path, handler, handlers...) registration signature.
func registerRoute(
	register func(path string, handler any, handlers ...any) fiber.Router,
	path string,
	mw []fiber.Handler,
	handler fiber.Handler,
) {
	if len(mw) == 0 {
		register(path, handler)
		return
	}

	rest := make([]any, 0, len(mw)-1+1)
	for _, m := range mw[1:] {
		rest = append(rest, m)
	}
	rest = append(rest, handler)
	register(path, mw[0], rest...)
}

// validateQueryRequest normalises the payload and returns a client-facing error message.
func validateQueryRequest(req *contracts.QueryRequest) string {
	req.Question = strings.TrimSpace(req.Question)
	req.DocID = strings.TrimSpace(req.DocID)
	if req.Question == "" {
		return "question is required"
	}
	if req.DocID != "" {
		if _, err := uuid.Parse(req.DocID); err != nil {
			return "doc_id must be a valid UUID"
		}
	}
	return ""
}

func (h *DocumentHandler) HandleChat(c fiber.Ctx) error {
	started := time.Now()
	requestID := uuid.NewString()
	c.Set("X-Request-ID", requestID)

	var req contracts.QueryRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "invalid request payload",
		})
	}

	if msg := validateQueryRequest(&req); msg != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": msg})
	}

	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	req.TenantID = tenantID

	questionType := strings.TrimSpace(req.QuestionType)
	if questionType == "" {
		questionType = telemetry.ClassifyQuestionType(req.Question)
	}
	recorder := telemetry.NewRecorder(requestID, questionType)
	ctx := telemetry.WithCapture(c.Context(), recorder)

	// #region agent log
	debug.Log("B", "handlers/handlers.go:HandleChat", "chat request", map[string]any{
		"tenant_id": tenantID,
		"doc_id":    req.DocID,
		"top_k":     req.TopK,
	})
	// #endregion

	resp, err := h.ollamaClient.AnswerQuestion(ctx, req)
	if err != nil {
		h.publishAudit(recorder, telemetry.StatusError, started)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": err.Error(),
		})
	}

	writeErr := c.Status(fiber.StatusOK).JSON(resp)
	h.publishAudit(recorder, telemetry.StatusOK, started)
	return writeErr
}

// chatStreamTimeout bounds one streamed answer, matching the Ollama client timeout.
const chatStreamTimeout = 2 * time.Minute

// HandleChatStream streams SSE events in order: citations, token..., done or error.
func (h *DocumentHandler) HandleChatStream(c fiber.Ctx) error {
	started := time.Now()
	requestID := uuid.NewString()
	c.Set("X-Request-ID", requestID)

	var req contracts.QueryRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "invalid request payload",
		})
	}

	if msg := validateQueryRequest(&req); msg != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": msg})
	}

	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	req.TenantID = tenantID

	questionType := strings.TrimSpace(req.QuestionType)
	if questionType == "" {
		questionType = telemetry.ClassifyQuestionType(req.Question)
	}
	recorder := telemetry.NewRecorder(requestID, questionType)
	// The stream writer runs on its own goroutine after this handler returns, so
	// the telemetry context is rooted in Background rather than the recycled Fiber ctx.
	reqCtx := telemetry.WithCapture(context.Background(), recorder)

	client := h.ollamaClient
	log := h.log

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no")

	return c.SendStreamWriter(func(w *bufio.Writer) {
		ctx, cancel := context.WithTimeout(reqCtx, chatStreamTimeout)
		defer cancel()
		aborted := false

		emit := func(event string, payload any) error {
			body, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body); err != nil {
				aborted = true
				return err
			}
			if err := w.Flush(); err != nil {
				aborted = true
				return err
			}
			return nil
		}

		log.Debug("handler: chat stream request", "question_len", len(req.Question), "doc_id", req.DocID, "top_k", req.TopK)

		resp, err := client.AnswerQuestionStream(ctx, req, ollama.StreamCallbacks{
			OnCitations: func(citations []contracts.Citation) error {
				return emit("citations", citations)
			},
			OnToken: func(delta string) error {
				return emit("token", fiber.Map{"delta": delta})
			},
		})
		if err != nil {
			status := telemetry.StatusError
			if aborted || errors.Is(err, context.Canceled) {
				status = telemetry.StatusAborted
			}
			log.Warn("handler: chat stream failed", "error", err, "elapsed_ms", time.Since(started).Milliseconds())
			_ = emit("error", contracts.ErrorDetail{Code: "INTERNAL_ERROR", Message: err.Error()})
			h.publishAudit(recorder, status, started)
			return
		}

		log.Info("handler: chat stream completed", "answer_len", len(resp.Answer), "citations", len(resp.Citations), "elapsed_ms", time.Since(started).Milliseconds())
		_ = emit("done", resp)
		h.publishAudit(recorder, telemetry.StatusOK, started)
	})
}

// CreateDocument handles POST /documents.
func (h *DocumentHandler) CreateDocument(c fiber.Ctx) error {
	var req contracts.CreateDocumentRequest
	if err := c.Bind().Body(&req); err != nil {
		h.log.Warn("handler: create document invalid body", "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body")
	}
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	h.log.Debug("handler: create document request", "tenant_id", tenantID, "filename", req.Filename, "content_type", req.ContentType, "namespace", req.Namespace)

	resp, err := h.svc.CreateDocument(c.Context(), tenantID, req)
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	h.log.Info("handler: create document responded", "doc_id", resp.DocID, "status", resp.Status)
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// ListDocuments handles GET /documents.
func (h *DocumentHandler) ListDocuments(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	h.log.Debug("handler: list documents request", "tenant_id", tenantID, "namespace", c.Query("namespace"), "status", c.Query("status"))
	resp, err := h.svc.ListDocuments(c.Context(), tenantID, c.Query("namespace"), c.Query("status"))
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	return c.Status(fiber.StatusOK).JSON(resp)
}

// GetDocument handles GET /documents/:id.
func (h *DocumentHandler) GetDocument(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	h.log.Debug("handler: get document request", "tenant_id", tenantID, "doc_id", c.Params("id"))
	resp, err := h.svc.GetDocument(c.Context(), tenantID, c.Params("id"))
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	return c.Status(fiber.StatusOK).JSON(resp)
}

// DeleteDocument handles DELETE /documents/:id.
func (h *DocumentHandler) DeleteDocument(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	docID := c.Params("id")
	h.log.Debug("handler: delete document request", "tenant_id", tenantID, "doc_id", docID)
	if err := h.svc.DeleteDocument(c.Context(), tenantID, docID); err != nil {
		return handleServiceError(c, h.log, err)
	}

	h.log.Info("handler: delete document responded", "doc_id", docID)
	return c.SendStatus(fiber.StatusNoContent)
}

// ReingestDocument handles POST /documents/:id/reingest and replaces all chunks.
func (h *DocumentHandler) ReingestDocument(c fiber.Ctx) error {
	tenantID, ok := tenantFromLocals(c)
	if !ok {
		return sendError(c, fiber.StatusUnauthorized, "UNAUTHORIZED", "tenant context missing")
	}
	docID := c.Params("id")
	h.log.Debug("handler: reingest document request", "tenant_id", tenantID, "doc_id", docID)
	resp, err := h.svc.ReingestDocument(c.Context(), tenantID, docID)
	if err != nil {
		return handleServiceError(c, h.log, err)
	}
	h.log.Info("handler: reingest document responded", "doc_id", docID)
	return c.Status(fiber.StatusAccepted).JSON(resp)
}

func sendError(c fiber.Ctx, status int, code, message string) error {
	return c.Status(status).JSON(contracts.ErrorResponse{
		Error: contracts.ErrorDetail{
			Code:    code,
			Message: message,
		},
	})
}

func handleServiceError(c fiber.Ctx, log *logger.Logger, err error) error {
	switch {
	case errors.Is(err, service.ErrInvalidRequest):
		log.Warn("handler: invalid request", "method", c.Method(), "path", c.Path(), "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", err.Error())
	case errors.Is(err, service.ErrNotFound):
		log.Warn("handler: resource not found", "method", c.Method(), "path", c.Path(), "error", err)
		return sendError(c, fiber.StatusNotFound, "NOT_FOUND", "document not found")
	default:
		log.Error("handler: internal error", "method", c.Method(), "path", c.Path(), "error", err)
		return sendError(c, fiber.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
}
