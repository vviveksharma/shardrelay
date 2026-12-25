package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type fakeSQS struct {
	mu           sync.Mutex
	sendBodies   []string
	sendErr      error
	batches      [][]types.Message
	deleteHandle []string
	deleteErr    error
}

func (f *fakeSQS) SendMessage(_ context.Context, params *sqs.SendMessageInput, _ ...func(*sqs.Options)) (*sqs.SendMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	f.sendBodies = append(f.sendBodies, aws.ToString(params.MessageBody))
	return &sqs.SendMessageOutput{}, nil
}

func (f *fakeSQS) ReceiveMessage(ctx context.Context, _ *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	if len(f.batches) > 0 {
		batch := f.batches[0]
		f.batches = f.batches[1:]
		f.mu.Unlock()
		return &sqs.ReceiveMessageOutput{Messages: batch}, nil
	}
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Millisecond):
		return &sqs.ReceiveMessageOutput{}, nil
	}
}

func (f *fakeSQS) DeleteMessageBatch(_ context.Context, params *sqs.DeleteMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.DeleteMessageBatchOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	for _, entry := range params.Entries {
		f.deleteHandle = append(f.deleteHandle, aws.ToString(entry.ReceiptHandle))
	}
	return &sqs.DeleteMessageBatchOutput{}, nil
}

func (f *fakeSQS) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sendBodies...)
}

func (f *fakeSQS) deleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleteHandle...)
}

func (f *fakeSQS) enqueue(messages ...types.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, messages)
}

func sqsAuditMessage(handle string, ev AuditEvent) types.Message {
	body, _ := json.Marshal(ev)
	return types.Message{
		MessageId:     aws.String("msg-" + handle),
		ReceiptHandle: aws.String(handle),
		Body:          aws.String(string(body)),
	}
}

func sqsRawMessage(handle, body string) types.Message {
	return types.Message{
		MessageId:     aws.String("msg-" + handle),
		ReceiptHandle: aws.String(handle),
		Body:          aws.String(body),
	}
}

func newMockDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open gorm db: %v", err)
	}
	return db, mock
}

func sampleEvent(id, questionType, status string) AuditEvent {
	return AuditEvent{
		RequestID:          id,
		QuestionType:       questionType,
		Model:              "test-model",
		Status:             status,
		RetrievalMS:        4.5,
		OllamaTotalMS:      120.25,
		OllamaLoadMS:       12,
		PromptEvalMS:       20.5,
		EvalMS:             99.75,
		RagTotalMS:         130.5,
		PromptTokens:       30,
		CachedPromptTokens: 5,
		CompletionTokens:   40,
		TotalTokens:        70,
	}
}

func expectSingleInsert(mock sqlmock.Sqlmock, ev AuditEvent) {
	mock.ExpectExec(`INSERT INTO rag_audit_logs .* ON CONFLICT \(request_id\) DO NOTHING`).
		WithArgs(
			ev.RequestID, ev.QuestionType, ev.Model, ev.Status,
			ev.RetrievalMS, ev.OllamaTotalMS, ev.OllamaLoadMS,
			ev.PromptEvalMS, ev.EvalMS, ev.RagTotalMS,
			ev.PromptTokens, ev.CachedPromptTokens, ev.CompletionTokens, ev.TotalTokens,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func waitFor(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timed out waiting for %s", desc)
	}
}

func TestSQSAuditPublisher_PublishesToSQSAndDropsWhenFull(t *testing.T) {
	client := &fakeSQS{}
	pub := NewSQSAuditPublisher(client, "http://queue/audit-log-queue", 1, nil)

	if !pub.Publish(sampleEvent("req-1", QuestionTypeFactual, StatusOK)) {
		t.Fatal("expected first publish to succeed")
	}
	if pub.Publish(sampleEvent("req-2", QuestionTypeFactual, StatusOK)) {
		t.Fatal("expected second publish to be dropped when local buffer is full")
	}
	if pub.Dropped() != 1 {
		t.Fatalf("expected dropped=1, got %d", pub.Dropped())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pub.Run(ctx) }()

	waitFor(t, "event sent to SQS", func() bool { return len(client.sent()) == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("publisher returned error: %v", err)
	}

	var sent AuditEvent
	if err := json.Unmarshal([]byte(client.sent()[0]), &sent); err != nil {
		t.Fatalf("decode sent body: %v", err)
	}
	if sent.RequestID != "req-1" || sent.Status != StatusOK {
		t.Fatalf("unexpected sent event: %+v", sent)
	}
}

func TestSQSAuditPublisher_SendFailureCountsDropped(t *testing.T) {
	client := &fakeSQS{sendErr: errors.New("broker slow")}
	pub := NewSQSAuditPublisher(client, "http://queue/audit-log-queue", 4, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pub.Run(ctx) }()

	pub.Publish(sampleEvent("req-fail", QuestionTypeFactual, StatusOK))
	waitFor(t, "failed send counted", func() bool { return pub.FailedSends() == 1 })
	if pub.Dropped() != 1 {
		t.Fatalf("expected failure to count as dropped, got %d", pub.Dropped())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("publisher returned error: %v", err)
	}
}

func TestSQSBatchConsumer_DeduplicatesRequestIDAndDeletesReceipts(t *testing.T) {
	db, mock := newMockDB(t)
	ev1 := sampleEvent("req-1", QuestionTypeFactual, StatusOK)
	ev2 := sampleEvent("req-1", QuestionTypeFactual, StatusOK)
	client := &fakeSQS{}
	client.enqueue(
		sqsAuditMessage("handle-1", ev1),
		sqsAuditMessage("handle-2", ev2),
	)
	consumer := NewSQSBatchConsumer(client, "http://queue/audit-log-queue", db, 2, time.Hour, nil)

	expectSingleInsert(mock, ev1)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- consumer.Run(ctx) }()

	waitFor(t, "duplicate batch flushed and receipts deleted", func() bool { return len(client.deleted()) == 2 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("consumer returned error: %v", err)
	}
	deleted := client.deleted()
	if deleted[0] != "handle-1" || deleted[1] != "handle-2" {
		t.Fatalf("unexpected deleted receipts: %v", deleted)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sql expectations: %v", err)
	}
}

func TestSQSBatchConsumer_FlushesOnTimer(t *testing.T) {
	db, mock := newMockDB(t)
	ev := sampleEvent("req-timer", QuestionTypeSummarization, StatusOK)
	client := &fakeSQS{}
	client.enqueue(sqsAuditMessage("handle-timer", ev))
	consumer := NewSQSBatchConsumer(client, "http://queue/audit-log-queue", db, 100, 20*time.Millisecond, nil)

	expectSingleInsert(mock, ev)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- consumer.Run(ctx) }()

	waitFor(t, "timer flush", func() bool { return len(client.deleted()) == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("consumer returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("timer flush did not execute: %v", err)
	}
}

func TestSQSBatchConsumer_FlushesBufferOnShutdown(t *testing.T) {
	db, mock := newMockDB(t)
	ev := sampleEvent("req-shutdown", "out_of_scope", StatusAborted)
	client := &fakeSQS{}
	client.enqueue(sqsAuditMessage("handle-shutdown", ev))
	consumer := NewSQSBatchConsumer(client, "http://queue/audit-log-queue", db, 100, time.Hour, nil)

	expectSingleInsert(mock, ev)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- consumer.Run(ctx) }()

	waitFor(t, "message buffered", func() bool { return consumer.Pending() == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("consumer returned error: %v", err)
	}
	if consumer.Pending() != 0 {
		t.Fatalf("expected empty buffer after shutdown flush, got %d", consumer.Pending())
	}
	if len(client.deleted()) != 1 {
		t.Fatalf("expected receipt deleted after shutdown flush, got %v", client.deleted())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("shutdown did not flush buffered batch: %v", err)
	}
}

func TestSQSBatchConsumer_SkipsNonTelemetryAndRetainsOnDBError(t *testing.T) {
	db, mock := newMockDB(t)
	ev := sampleEvent("req-good", QuestionTypeFactual, StatusOK)
	client := &fakeSQS{}
	consumer := NewSQSBatchConsumer(client, "http://queue/audit-log-queue", db, 100, time.Hour, nil)

	// parseAuditMessage must reject the SNS fan-out envelope but accept telemetry.
	invalid := parseAuditMessage(sqsRawMessage("handle-sns", `{"Type":"Notification","TopicArn":"arn:aws:sns:us-east-1:0:topic","Message":"{}"}`))
	if invalid.valid {
		t.Fatal("expected SNS envelope to be skipped")
	}
	valid := parseAuditMessage(sqsAuditMessage("handle-good", ev))
	if !valid.valid {
		t.Fatal("expected telemetry event to parse")
	}
	consumer.addBuffer(invalid, valid)

	mock.ExpectExec(`INSERT INTO rag_audit_logs`).WillReturnError(errors.New("db down"))
	if err := consumer.Flush(context.Background()); err == nil {
		t.Fatal("expected flush error")
	}
	if consumer.Pending() != 2 || len(client.deleted()) != 0 {
		t.Fatalf("expected failed batch retained and receipts kept; pending=%d deleted=%v", consumer.Pending(), client.deleted())
	}

	expectSingleInsert(mock, ev)
	if err := consumer.Flush(context.Background()); err != nil {
		t.Fatalf("retry flush failed: %v", err)
	}
	if consumer.Pending() != 0 {
		t.Fatalf("expected empty buffer after retry, got %d", consumer.Pending())
	}
	if len(client.deleted()) != 2 {
		t.Fatalf("expected both receipts deleted after successful retry, got %v", client.deleted())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sql expectations: %v", err)
	}
}

func TestAuditQueue_PublishNeverBlocksAndCountsDrops(t *testing.T) {
	q := NewAuditQueue(1, nil)
	if !q.Publish(sampleEvent("req-1", QuestionTypeFactual, StatusOK)) {
		t.Fatal("expected first publish to succeed")
	}
	if q.Publish(sampleEvent("req-2", QuestionTypeFactual, StatusOK)) {
		t.Fatal("expected second publish to be dropped when buffer is full")
	}
	if q.Dropped() != 1 {
		t.Fatalf("expected dropped=1, got %d", q.Dropped())
	}
	q.Close()
}
