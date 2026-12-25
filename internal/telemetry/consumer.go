package telemetry

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"gorm.io/gorm"
)

// Consumer batch defaults: flush at 100 events or every second, whichever is first.
const (
	DefaultBatchSize               = 100
	DefaultFlushInterval           = time.Second
	auditReceiveMaxMessages        = 10
	auditReceiveWaitSeconds        = 20
	auditVisibilityTimeoutSeconds  = 60
	auditLogColumnsCount           = 14
	auditLogInsertPrefix           = `INSERT INTO rag_audit_logs (request_id, question_type, model, status, retrieval_ms, ollama_total_ms, ollama_load_ms, prompt_eval_ms, eval_ms, rag_total_ms, prompt_tokens, cached_prompt_tokens, completion_tokens, total_tokens) VALUES `
	auditLogConflictSuffix         = ` ON CONFLICT (request_id) DO NOTHING`
)

// SQSClient is the subset of the AWS SQS client used by the audit pipeline.
type SQSClient interface {
	SendMessage(ctx context.Context, params *sqs.SendMessageInput, optFns ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
	ReceiveMessage(ctx context.Context, params *sqs.ReceiveMessageInput, optFns ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error)
	DeleteMessageBatch(ctx context.Context, params *sqs.DeleteMessageBatchInput, optFns ...func(*sqs.Options)) (*sqs.DeleteMessageBatchOutput, error)
}

// SQSAuditPublisher publishes telemetry to the existing audit-log-queue SQS
// queue. Handler calls only touch a bounded in-memory buffer so a slow broker
// can never add latency to the RAG response; Run drains that buffer to SQS.
type SQSAuditPublisher struct {
	client   SQSClient
	queueURL string
	queue    *AuditQueue
	log      *logger.Logger
	failed   awsFailedCounter
}

type awsFailedCounter struct {
	mu sync.Mutex
	n  uint64
}

func (c *awsFailedCounter) inc() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return c.n
}

func (c *awsFailedCounter) load() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// NewSQSAuditPublisher builds a non-blocking publisher backed by SQS.
func NewSQSAuditPublisher(client SQSClient, queueURL string, bufferCapacity int, log *logger.Logger) *SQSAuditPublisher {
	return &SQSAuditPublisher{
		client:   client,
		queueURL: queueURL,
		queue:    NewAuditQueue(bufferCapacity, log),
		log:      logger.OrNop(log),
	}
}

// Publish enqueues into the local buffer without blocking; full buffers drop.
func (p *SQSAuditPublisher) Publish(event AuditEvent) bool {
	return p.queue.Publish(event)
}

// Dropped returns local buffer drops plus failed SQS sends.
func (p *SQSAuditPublisher) Dropped() uint64 {
	return p.queue.Dropped() + p.failed.load()
}

// FailedSends returns the number of events that could not be sent to SQS.
func (p *SQSAuditPublisher) FailedSends() uint64 {
	return p.failed.load()
}

// Close closes the local buffer; safe to call more than once.
func (p *SQSAuditPublisher) Close() {
	p.queue.Close()
}

// Run sends buffered events to audit-log-queue until ctx is canceled or the
// local buffer is closed. On shutdown it drains what is already buffered.
func (p *SQSAuditPublisher) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			p.drainAndSend()
			return nil
		case event, ok := <-p.queue.Channel():
			if !ok {
				return nil
			}
			p.send(ctx, event)
		}
	}
}

func (p *SQSAuditPublisher) drainAndSend() {
	for {
		select {
		case event, ok := <-p.queue.Channel():
			if !ok {
				return
			}
			sendCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			p.send(sendCtx, event)
			cancel()
		default:
			return
		}
	}
}

func (p *SQSAuditPublisher) send(ctx context.Context, event AuditEvent) {
	if p.client == nil || p.queueURL == "" {
		n := p.failed.inc()
		p.log.Error("telemetry: audit queue not configured; dropping event",
			"request_id", event.RequestID, "failed_total", n)
		return
	}
	body, err := json.Marshal(event)
	if err != nil {
		n := p.failed.inc()
		p.log.Error("telemetry: encode audit event failed",
			"request_id", event.RequestID, "error", err, "failed_total", n)
		return
	}
	_, err = p.client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:    aws.String(p.queueURL),
		MessageBody: aws.String(string(body)),
	})
	if err != nil {
		n := p.failed.inc()
		p.log.Error("telemetry: publish to audit-queue failed; dropping event",
			"request_id", event.RequestID, "error", err, "failed_total", n)
		return
	}
	p.log.Debug("telemetry: published audit event", "request_id", event.RequestID, "status", event.Status)
}

// receivedAudit is one SQS message and its receipt handle.
type receivedAudit struct {
	event         AuditEvent
	receiptHandle string
	valid         bool
}

// SQSBatchConsumer polls audit-log-queue, batches telemetry events and upserts
// them idempotently into rag_audit_logs. Messages are deleted only after the
// database flush succeeds.
type SQSBatchConsumer struct {
	client        SQSClient
	queueURL      string
	db            *gorm.DB
	batchSize     int
	flushInterval time.Duration
	log           *logger.Logger

	mu   sync.Mutex
	buf  []receivedAudit
	seen map[string]struct{}
}

// NewSQSBatchConsumer builds a consumer over the audit-log-queue.
func NewSQSBatchConsumer(client SQSClient, queueURL string, db *gorm.DB, batchSize int, flushInterval time.Duration, log *logger.Logger) *SQSBatchConsumer {
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	if flushInterval <= 0 {
		flushInterval = DefaultFlushInterval
	}
	return &SQSBatchConsumer{
		client:        client,
		queueURL:      queueURL,
		db:            db,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		log:           logger.OrNop(log),
		seen:          make(map[string]struct{}),
	}
}

// Run polls until ctx is canceled or the poller stops, then flushes whatever
// is buffered before returning.
func (c *SQSBatchConsumer) Run(ctx context.Context) error {
	pollCtx, cancelPoll := context.WithCancel(ctx)
	defer cancelPoll()

	msgs := make(chan []receivedAudit, 4)
	pollDone := make(chan struct{})
	go func() {
		defer close(pollDone)
		defer close(msgs)
		c.poll(pollCtx, msgs)
	}()

	ticker := time.NewTicker(c.flushInterval)
	defer ticker.Stop()

	var finalErr error
	for {
		select {
		case <-ctx.Done():
			cancelPoll()
			<-pollDone
			finalErr = c.Flush(context.Background())
			return finalErr
		case batch, ok := <-msgs:
			if !ok {
				return c.Flush(context.Background())
			}
			for _, msg := range batch {
				c.buf = append(c.buf, msg)
			}
			if c.Pending() >= c.batchSize {
				if err := c.Flush(ctx); err != nil {
					c.log.Error("telemetry: batch flush failed", "error", err)
				}
			}
		case <-ticker.C:
			if c.Pending() > 0 {
				if err := c.Flush(ctx); err != nil {
					c.log.Error("telemetry: timer flush failed", "error", err)
				}
			}
		}
	}
}

func (c *SQSBatchConsumer) poll(ctx context.Context, out chan<- []receivedAudit) {
	for {
		if ctx.Err() != nil {
			return
		}
		resp, err := c.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(c.queueURL),
			MaxNumberOfMessages: auditReceiveMaxMessages,
			WaitTimeSeconds:     auditReceiveWaitSeconds,
			VisibilityTimeout:   auditVisibilityTimeoutSeconds,
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Error("telemetry: receive from audit-queue failed", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if len(resp.Messages) == 0 {
			continue
		}

		batch := make([]receivedAudit, 0, len(resp.Messages))
		for _, msg := range resp.Messages {
			batch = append(batch, parseAuditMessage(msg))
		}
		select {
		case out <- batch:
		case <-ctx.Done():
			return
		}
	}
}

// parseAuditMessage decodes a telemetry event; SNS/S3 fan-out messages are
// marked invalid so they are discarded rather than poisoning the batch.
func parseAuditMessage(msg types.Message) receivedAudit {
	item := receivedAudit{receiptHandle: aws.ToString(msg.ReceiptHandle)}
	body := aws.ToString(msg.Body)
	if body == "" {
		return item
	}
	var envelope struct {
		TopicArn string `json:"TopicArn"`
		Type     string `json:"Type"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err == nil && envelope.TopicArn != "" && envelope.Type != "" {
		return item
	}
	var event AuditEvent
	if err := json.Unmarshal([]byte(body), &event); err != nil || event.RequestID == "" {
		return item
	}
	item.event = event
	item.valid = true
	return item
}

// Pending returns the number of buffered, unflushed messages.
func (c *SQSBatchConsumer) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.buf)
}

// addBuffer is only used by tests that inject received messages directly.
func (c *SQSBatchConsumer) addBuffer(messages ...receivedAudit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf = append(c.buf, messages...)
}

// Flush upserts all buffered valid events in one multi-row statement, then
// deletes their SQS messages. On DB failure the buffer is restored so a later
// flush retries; SQS redelivery is also safe because inserts are idempotent.
func (c *SQSBatchConsumer) Flush(ctx context.Context) error {
	c.mu.Lock()
	if len(c.buf) == 0 {
		c.mu.Unlock()
		return nil
	}
	batch := c.buf
	c.buf = nil
	c.seen = make(map[string]struct{})
	c.mu.Unlock()

	events := make([]AuditEvent, 0, len(batch))
	var receipts []string
	for _, msg := range batch {
		if msg.receiptHandle != "" {
			receipts = append(receipts, msg.receiptHandle)
		}
		if !msg.valid {
			continue
		}
		if _, dup := c.seen[msg.event.RequestID]; dup {
			continue
		}
		c.seen[msg.event.RequestID] = struct{}{}
		events = append(events, msg.event)
	}

	if len(events) > 0 {
		if err := c.insert(ctx, events); err != nil {
			c.mu.Lock()
			c.buf = append(batch, c.buf...)
			c.mu.Unlock()
			return err
		}
	}
	c.deleteReceipts(ctx, receipts)
	c.log.Debug("telemetry: flushed audit batch", "events", len(events), "messages", len(batch))
	return nil
}

func (c *SQSBatchConsumer) deleteReceipts(ctx context.Context, receipts []string) {
	if len(receipts) == 0 {
		return
	}
	if c.client == nil || c.queueURL == "" {
		return
	}
	const maxDeleteBatch = 10
	for start := 0; start < len(receipts); start += maxDeleteBatch {
		end := start + maxDeleteBatch
		if end > len(receipts) {
			end = len(receipts)
		}
		chunk := receipts[start:end]
		entries := make([]types.DeleteMessageBatchRequestEntry, 0, len(chunk))
		for i, handle := range chunk {
			entries = append(entries, types.DeleteMessageBatchRequestEntry{
				Id:            aws.String(strconv.Itoa(i)),
				ReceiptHandle: aws.String(handle),
			})
		}
		if _, err := c.client.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{
			QueueUrl: aws.String(c.queueURL),
			Entries:  entries,
		}); err != nil {
			// Inserts are idempotent, so a redelivered message is harmless.
			c.log.Warn("telemetry: delete audit-queue messages failed", "error", err, "messages", len(entries))
		}
	}
}

func (c *SQSBatchConsumer) insert(ctx context.Context, batch []AuditEvent) error {
	if c.db == nil {
		return nil
	}
	rows := make([]string, 0, len(batch))
	args := make([]any, 0, len(batch)*auditLogColumnsCount)
	for _, ev := range batch {
		rows = append(rows, "(?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		args = append(args,
			ev.RequestID,
			ev.QuestionType,
			ev.Model,
			ev.Status,
			ev.RetrievalMS,
			ev.OllamaTotalMS,
			ev.OllamaLoadMS,
			ev.PromptEvalMS,
			ev.EvalMS,
			ev.RagTotalMS,
			ev.PromptTokens,
			ev.CachedPromptTokens,
			ev.CompletionTokens,
			ev.TotalTokens,
		)
	}
	query := auditLogInsertPrefix + strings.Join(rows, ",") + auditLogConflictSuffix
	return c.db.WithContext(ctx).Exec(query, args...).Error
}
