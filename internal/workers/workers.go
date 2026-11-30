package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/google/uuid"
	"github.com/ledongthuc/pdf"
	awsclient "github.com/vviveksharma/shardrelay/aws"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"gorm.io/datatypes"
)

type RAGWorker struct {
	awsClient     *awsclient.Clients
	ollamaClient  *ollama.Client
	docsRepoLayer repository.IRepository
	log           *logger.Logger
}

func NewRAGWorker(awsClient *awsclient.Clients, ollamaClient *ollama.Client, repo repository.IRepository, log *logger.Logger) *RAGWorker {
	return &RAGWorker{
		awsClient:     awsClient,
		ollamaClient:  ollamaClient,
		docsRepoLayer: repo,
		log:           logger.OrNop(log),
	}
}

// StartPool runs numWorkers concurrent SQS pollers until ctx is canceled.
func (r *RAGWorker) StartPool(ctx context.Context, numWorkers int) {
	var wg sync.WaitGroup
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			wlog := r.log.With("worker", workerID)
			wlog.Info("rag worker started", "queue_url", r.awsClient.RAGQueueURL)
			for {
				select {
				case <-ctx.Done():
					wlog.Info("rag worker shutting down")
					return
				default:
					out, err := r.awsClient.SQS.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
						QueueUrl:            aws.String(r.awsClient.RAGQueueURL),
						MaxNumberOfMessages: 1,
						WaitTimeSeconds:     20,
						VisibilityTimeout:   180,
					})
					if err != nil {
						if ctx.Err() != nil {
							return
						}
						wlog.Error("receive message failed", "error", err)
						continue
					}
					for _, msg := range out.Messages {
						wlog.Debug("received message", "message_id", msg.MessageId)
						if err := r.ProcessMessage(ctx, msg); err != nil {
							wlog.Error("process message failed; will retry after visibility timeout",
								"message_id", msg.MessageId, "error", err)
						}
					}
				}
			}
		}(i + 1)
	}
	wg.Wait()
}

func (r *RAGWorker) ProcessMessage(ctx context.Context, msg types.Message) error {
	if msg.Body == nil {
		r.log.Warn("skipping message with empty body", "message_id", msg.MessageId)
		return nil
	}

	// 1. Unwrap SNS envelope if present; otherwise treat body as raw S3 event JSON
	rawS3Payload := *msg.Body
	var envelope contracts.SNSEnvelope
	if err := json.Unmarshal([]byte(rawS3Payload), &envelope); err == nil && envelope.TopicArn != "" {
		r.log.Debug("unwrapped sns envelope", "message_id", msg.MessageId, "topic_arn", envelope.TopicArn)
		rawS3Payload = envelope.Message
	}
	r.log.Debug("processing message", "message_id", msg.MessageId, "body_bytes", len(*msg.Body))

	// 2. Parse the inner S3 event JSON
	var s3Event contracts.S3Event
	if err := json.Unmarshal([]byte(rawS3Payload), &s3Event); err != nil {
		r.log.Error("unmarshal s3 event failed", "message_id", msg.MessageId, "error", err, "payload_bytes", len(rawS3Payload))
		return fmt.Errorf("unmarshal s3 event: %w (payload=%s)", err, rawS3Payload)
	}

	// 3. Delete S3 test events from SQS immediately so they do not re-queue
	if s3Event.Event == "s3:TestEvent" {
		r.log.Debug("discarding s3 test event", "message_id", msg.MessageId)
		_, err := r.awsClient.SQS.DeleteMessage(ctx, &sqs.DeleteMessageInput{
			QueueUrl:      &r.awsClient.RAGQueueURL,
			ReceiptHandle: msg.ReceiptHandle,
		})
		return err
	}
	if len(s3Event.Records) == 0 {
		r.log.Warn("s3 event contained no records", "message_id", msg.MessageId)
		return fmt.Errorf("s3 event contained 0 records: payload=%s", rawS3Payload)
	}
	r.log.Debug("parsed s3 event", "message_id", msg.MessageId, "records", len(s3Event.Records))

	// 4. Process each S3 record
	for _, record := range s3Event.Records {
		decodedKey, err := url.QueryUnescape(strings.ReplaceAll(record.S3.Object.Key, "+", " "))
		if err != nil {
			return fmt.Errorf("url decode s3 key %q: %w", record.S3.Object.Key, err)
		}
		docID, filename, err := parseS3Key(decodedKey)
		if err != nil {
			r.log.Error("invalid s3 key", "message_id", msg.MessageId, "key", decodedKey, "error", err)
			return err
		}
		r.log.Debug("processing s3 record", "message_id", msg.MessageId, "doc_id", docID,
			"filename", filename, "event", record.EventName, "key", decodedKey)

		pdfBytes, err := r.downloadS3Object(ctx, decodedKey)
		if err != nil {
			r.log.Error("download s3 object failed", "doc_id", docID, "key", decodedKey, "error", err)
			return err
		}
		r.log.Debug("downloaded s3 object", "doc_id", docID, "key", decodedKey, "bytes", len(pdfBytes))

		plainText, err := extractTextFromPDF(pdfBytes)
		if err != nil {
			r.log.Error("extract pdf text failed", "doc_id", docID, "key", decodedKey, "error", err)
			return fmt.Errorf("extract pdf text for %s: %w", docID, err)
		}

		textChunks := chunkText(plainText, 900, 150)
		if len(textChunks) == 0 {
			r.log.Warn("no extractable text in document", "doc_id", docID, "key", decodedKey)
			return fmt.Errorf("no extractable text found in %s", decodedKey)
		}
		r.log.Debug("chunked document text", "doc_id", docID, "chars", len(plainText), "chunks", len(textChunks))

		embeddings, err := r.GenerateEmbedding(ctx, textChunks)
		if err != nil {
			r.log.Error("generate embeddings failed", "doc_id", docID, "chunks", len(textChunks), "error", err)
			return err
		}
		if len(embeddings) != len(textChunks) {
			r.log.Error("embedding count mismatch", "doc_id", docID,
				"embeddings", len(embeddings), "chunks", len(textChunks))
			return fmt.Errorf("embedding count mismatch for %s: got %d embeddings for %d chunks",
				docID, len(embeddings), len(textChunks))
		}

		metaBytes, err := json.Marshal(contracts.ChunkMetadata{
			Filename:   filename,
			EmbedModel: "nomic-embed-text",
		})
		if err != nil {
			return fmt.Errorf("marshal chunk metadata: %w", err)
		}

		dbChunks := make([]dbmodels.DocumentChunk, len(textChunks))
		for i, text := range textChunks {
			dbChunks[i] = dbmodels.DocumentChunk{
				ChunkID:    uuid.NewString(),
				DocID:      docID,
				ChunkIndex: i,
				Content:    text,
				Embedding:  formatVector(embeddings[i]),
				Metadata:   datatypes.JSON(metaBytes),
			}
		}

		// Atomically replace chunks and update document status to INDEXED
		if err := r.docsRepoLayer.SaveIndexedDocument(ctx, docID, dbChunks); err != nil {
			r.log.Error("save indexed document failed", "doc_id", docID, "chunks", len(dbChunks), "key", decodedKey, "error", err)
			return fmt.Errorf("save indexed document %s: %w", docID, err)
		}
		r.log.Info("document indexed", "doc_id", docID, "chunks", len(dbChunks), "key", decodedKey)
	}

	// 5. Delete message from SQS ONLY after Postgres commits
	_, err := r.awsClient.SQS.DeleteMessage(ctx, &sqs.DeleteMessageInput{
		QueueUrl:      &r.awsClient.RAGQueueURL,
		ReceiptHandle: msg.ReceiptHandle,
	})
	if err != nil {
		r.log.Error("delete sqs message failed", "message_id", msg.MessageId, "error", err)
		return err
	}
	r.log.Debug("deleted processed message", "message_id", msg.MessageId)
	return nil
}

// parseS3Key splits uploads/<docID>/<filename>, accepting keys without the uploads/ prefix.
func parseS3Key(key string) (string, string, error) {
	trimmed := strings.TrimPrefix(key, "uploads/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) < 2 {
		return "", "", fmt.Errorf("unexpected s3 key format: %q", key)
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return "", "", fmt.Errorf("s3 key %q does not contain a valid document id: %w", key, err)
	}
	return parts[0], parts[1], nil
}

func (r *RAGWorker) downloadS3Object(ctx context.Context, key string) ([]byte, error) {
	resp, err := r.awsClient.S3.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &r.awsClient.BucketName,
		Key:    &key,
	})
	if err != nil {
		return nil, fmt.Errorf("get s3 object %q: %w", key, err)
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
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

func extractTextFromPDF(data []byte) (string, error) {
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	plainText, err := reader.GetPlainText()
	if err != nil {
		return "", err
	}
	if _, err := buf.ReadFrom(plainText); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

func chunkText(text string, chunkSize, overlap int) []string {
	runes := []rune(text)
	if len(runes) == 0 {
		return nil
	}
	var chunks []string
	step := chunkSize - overlap
	for start := 0; start < len(runes); start += step {
		end := start + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		chunks = append(chunks, string(runes[start:end]))
		if end == len(runes) {
			break
		}
	}
	return chunks
}

func (r *RAGWorker) GenerateEmbedding(ctx context.Context, texts []string) ([][]float32, error) {
	if err := r.ollamaClient.Sem.Acquire(ctx, 1); err != nil {
		return nil, fmt.Errorf("acquire ollama semaphore: %w", err)
	}
	defer r.ollamaClient.Sem.Release(1)

	const batchSize = 25
	all := make([][]float32, 0, len(texts))
	r.log.Debug("generating embeddings", "texts", len(texts), "batch_size", batchSize)
	for start := 0; start < len(texts); start += batchSize {
		end := start + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		embeddings, err := r.ollamaClient.GenerateEmbeddings(ctx, texts[start:end])
		if err != nil {
			r.log.Error("ollama embedding batch failed", "batch_start", start, "batch_end", end, "error", err)
			return nil, err
		}
		all = append(all, embeddings...)
	}
	r.log.Debug("generated embeddings", "texts", len(texts), "embeddings", len(all))
	return all, nil
}
