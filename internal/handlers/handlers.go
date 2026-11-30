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
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/service"
)

// DocumentHandler exposes the document CRUD endpoints.
type DocumentHandler struct {
	svc          service.IDocument
	log          *logger.Logger
	ollamaClient *ollama.Client
}

// NewDocumentHandler injects the document service.
func NewDocumentHandler(svc service.IDocument, log *logger.Logger, ollamaClient *ollama.Client) *DocumentHandler {
	return &DocumentHandler{svc: svc, log: logger.OrNop(log), ollamaClient: ollamaClient}
}

// Register mounts the document routes on the given router.
func (h *DocumentHandler) Register(router fiber.Router) {
	router.Post("/documents", h.CreateDocument)
	router.Get("/documents", h.ListDocuments)
	router.Get("/documents/:id", h.GetDocument)
	router.Delete("/documents/:id", h.DeleteDocument)
	router.Post("/chat", h.HandleChat)
	router.Post("/chat/stream", h.HandleChatStream)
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
	var req contracts.QueryRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "invalid request payload",
		})
	}

	if msg := validateQueryRequest(&req); msg != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": msg})
	}

	resp, err := h.ollamaClient.AnswerQuestion(c.Context(), req)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": err.Error(),
		})
	}

	return c.Status(fiber.StatusOK).JSON(resp)
}

// chatStreamTimeout bounds one streamed answer, matching the Ollama client timeout.
const chatStreamTimeout = 2 * time.Minute

// HandleChatStream streams SSE events in order: citations, token..., done or error.
func (h *DocumentHandler) HandleChatStream(c fiber.Ctx) error {
	var req contracts.QueryRequest
	if err := c.Bind().Body(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "invalid request payload",
		})
	}

	if msg := validateQueryRequest(&req); msg != "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": msg})
	}

	// The stream writer runs on its own goroutine, so capture what the callback needs.
	client := h.ollamaClient
	log := h.log

	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-cache")
	c.Set("Connection", "keep-alive")
	c.Set("X-Accel-Buffering", "no")

	return c.SendStreamWriter(func(w *bufio.Writer) {
		ctx, cancel := context.WithTimeout(context.Background(), chatStreamTimeout)
		defer cancel()

		emit := func(event string, payload any) error {
			body, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body); err != nil {
				return err
			}
			return w.Flush()
		}

		log.Debug("handler: chat stream request", "question_len", len(req.Question), "doc_id", req.DocID, "top_k", req.TopK)
		started := time.Now()

		resp, err := client.AnswerQuestionStream(ctx, req, ollama.StreamCallbacks{
			OnCitations: func(citations []contracts.Citation) error {
				return emit("citations", citations)
			},
			OnToken: func(delta string) error {
				return emit("token", fiber.Map{"delta": delta})
			},
		})
		if err != nil {
			// A write failure means the client went away; nothing to report.
			log.Warn("handler: chat stream failed", "error", err, "elapsed_ms", time.Since(started).Milliseconds())
			_ = emit("error", contracts.ErrorDetail{Code: "INTERNAL_ERROR", Message: err.Error()})
			return
		}

		log.Info("handler: chat stream completed", "answer_len", len(resp.Answer), "citations", len(resp.Citations), "elapsed_ms", time.Since(started).Milliseconds())
		_ = emit("done", resp)
	})
}

// CreateDocument handles POST /documents.
func (h *DocumentHandler) CreateDocument(c fiber.Ctx) error {
	var req contracts.CreateDocumentRequest
	if err := c.Bind().Body(&req); err != nil {
		h.log.Warn("handler: create document invalid body", "error", err)
		return sendError(c, fiber.StatusBadRequest, "INVALID_REQUEST", "invalid JSON body")
	}
	h.log.Debug("handler: create document request", "filename", req.Filename, "content_type", req.ContentType, "namespace", req.Namespace)

	resp, err := h.svc.CreateDocument(c.Context(), req)
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	h.log.Info("handler: create document responded", "doc_id", resp.DocID, "status", resp.Status)
	return c.Status(fiber.StatusCreated).JSON(resp)
}

// ListDocuments handles GET /documents.
func (h *DocumentHandler) ListDocuments(c fiber.Ctx) error {
	h.log.Debug("handler: list documents request", "namespace", c.Query("namespace"), "status", c.Query("status"))
	resp, err := h.svc.ListDocuments(c.Context(), c.Query("namespace"), c.Query("status"))
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	return c.Status(fiber.StatusOK).JSON(resp)
}

// GetDocument handles GET /documents/:id.
func (h *DocumentHandler) GetDocument(c fiber.Ctx) error {
	h.log.Debug("handler: get document request", "doc_id", c.Params("id"))
	resp, err := h.svc.GetDocument(c.Context(), c.Params("id"))
	if err != nil {
		return handleServiceError(c, h.log, err)
	}

	return c.Status(fiber.StatusOK).JSON(resp)
}

// DeleteDocument handles DELETE /documents/:id.
func (h *DocumentHandler) DeleteDocument(c fiber.Ctx) error {
	docID := c.Params("id")
	h.log.Debug("handler: delete document request", "doc_id", docID)
	if err := h.svc.DeleteDocument(c.Context(), docID); err != nil {
		return handleServiceError(c, h.log, err)
	}

	h.log.Info("handler: delete document responded", "doc_id", docID)
	return c.SendStatus(fiber.StatusNoContent)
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
