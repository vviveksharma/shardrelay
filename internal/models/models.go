package contracts

import (
	"net/http"
	"time"
)

type ErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type CreateDocumentRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Namespace   string `json:"namespace,omitempty"`
}

type PresignedUploadInfo struct {
	Method           string      `json:"method"`
	URL              string      `json:"url"`
	Headers          http.Header `json:"headers"`
	ExpiresInSeconds int         `json:"expires_in_seconds"`
}

type CreateDocumentResponse struct {
	DocID     string              `json:"doc_id"`
	Filename  string              `json:"filename"`
	Namespace string              `json:"namespace"`
	Status    string              `json:"status"`
	Upload    PresignedUploadInfo `json:"upload"`
}

type DocumentResponse struct {
	DocID        string    `json:"doc_id"`
	Filename     string    `json:"filename"`
	Namespace    string    `json:"namespace"`
	S3Key        string    `json:"s3_key"`
	Status       string    `json:"status"`
	ChunkCount   int       `json:"chunk_count"`
	ErrorMessage *string   `json:"error_message"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ListDocumentsResponse struct {
	Documents []DocumentResponse `json:"documents"`
	Total     int                `json:"total"`
}

// RAG / chat contracts (previously in internal/ollama).

type QueryRequest struct {
	Question string `json:"question"`
	DocID    string `json:"doc_id,omitempty"` // optional filter
	TopK     int    `json:"top_k,omitempty"`
}

type Citation struct {
	DocID      string  `json:"doc_id"`
	ChunkIndex int     `json:"chunk_index"`
	Filename   string  `json:"filename"`
	Similarity float64 `json:"similarity"`
}

type QueryResponse struct {
	Answer    string     `json:"answer"`
	Citations []Citation `json:"citations"`
}

type EmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type EmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Error      string      `json:"error"`
}

type SNSEnvelope struct {
	Type      string `json:"Type"`
	MessageId string `json:"MessageId"`
	TopicArn  string `json:"TopicArn"`
	Message   string `json:"Message"` // Your actual payload is inside this string
}

type S3Event struct {
	Event   string `json:"Event"` // Present on s3:TestEvent
	Records []struct {
		EventName string `json:"eventName"`
		S3        struct {
			Bucket struct {
				Name string `json:"name"`
			} `json:"bucket"`
			Object struct {
				Key  string `json:"key"`
				Size int64  `json:"size"`
			} `json:"object"`
		} `json:"s3"`
	} `json:"Records"`
}

// DocumentFilter narrows a documents listing.
type DocumentFilter struct {
	Namespace string
	Status    string
}

type ChunkMetadata struct {
	Filename   string `json:"filename"`
	Namespace  string `json:"namespace"`
	PageNumber int    `json:"page_number,omitempty"`
	Section    string `json:"section,omitempty"`
	CharStart  int    `json:"char_start"`
	CharEnd    int    `json:"char_end"`
	EmbedModel string `json:"embed_model"`
}
