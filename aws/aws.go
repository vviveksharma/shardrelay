package aws

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

// Clients holds initialized AWS SDK v2 service clients and resolved resource identifiers.
type Clients struct {
	S3            *s3.Client
	Presigner     *s3.PresignClient
	SNS           *sns.Client
	SQS           *sqs.Client
	BucketName    string
	TopicARN      string
	RAGQueueURL   string
	AuditQueueURL string
	Logger        *logger.Logger
}

// log returns the injected logger or a no-op when none was set (e.g. in tests).
func (c *Clients) log() *logger.Logger {
	return logger.OrNop(c.Logger)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func rewriteQueueHost(rawQueueURL, targetEndpoint string) string {
	parsedQueue, err := url.Parse(rawQueueURL)
	if err != nil {
		return rawQueueURL
	}
	parsedEndpoint, err := url.Parse(targetEndpoint)
	if err != nil || parsedEndpoint.Host == "" {
		return rawQueueURL
	}
	parsedQueue.Scheme = parsedEndpoint.Scheme
	parsedQueue.Host = parsedEndpoint.Host
	return parsedQueue.String()
}

// Connect wires S3/SNS/SQS clients and verifies the bucket and queue URLs.
func Connect(ctx context.Context, appLog *logger.Logger) *Clients {
	appLog = logger.OrNop(appLog)
	region := getenv("AWS_REGION", "us-east-1")
	endpoint := getenv("AWS_ENDPOINT_URL", "http://localhost:4566")
	publicEndpoint := getenv("AWS_PUBLIC_ENDPOINT_URL", endpoint)
	accessKey := getenv("AWS_ACCESS_KEY_ID", "test")
	secretKey := getenv("AWS_SECRET_ACCESS_KEY", "test")

	bucketName := getenv("S3_BUCKET", "raw-docs")
	topicARN := getenv("SNS_TOPIC_ARN", "arn:aws:sns:us-east-1:000000000000:doc-events-topic")
	ragQueueName := getenv("RAG_QUEUE_NAME", "rag-queue")
	auditQueueName := getenv("AUDIT_QUEUE_NAME", "audit-log-queue")

	appLog.Debug("aws: connecting", "endpoint", endpoint, "public_endpoint", publicEndpoint, "region", region,
		"bucket", bucketName, "rag_queue", ragQueueName, "audit_queue", auditQueueName)

	awsCfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
	)
	if err != nil {
		appLog.Error("aws: load sdk config failed", "error", err)
		log.Fatalf("❌ Failed to load AWS SDK config: %v", err)
	}

	// Internal S3 client (UsePathStyle is required for LocalStack localhost endpoints)
	s3Client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})

	// Public S3 client for generating host-reachable presigned upload URLs
	s3PublicClient := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(publicEndpoint)
		o.UsePathStyle = true
	})

	snsClient := sns.NewFromConfig(awsCfg, func(o *sns.Options) {
		o.BaseEndpoint = aws.String(endpoint)
	})

	sqsClient := sqs.NewFromConfig(awsCfg, func(o *sqs.Options) {
		o.BaseEndpoint = aws.String(endpoint)
	})

	// Health check & resolve queue URLs with retry backoff (similar to db.Connect)
	var ragQueueURL, auditQueueURL string
	maxRetries := 5
	for i := 0; i < maxRetries; i++ {
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)

		_, s3Err := s3Client.HeadBucket(checkCtx, &s3.HeadBucketInput{
			Bucket: aws.String(bucketName),
		})
		ragOut, ragErr := sqsClient.GetQueueUrl(checkCtx, &sqs.GetQueueUrlInput{
			QueueName: aws.String(ragQueueName),
		})
		queueURL := *ragOut.QueueUrl
		if parsedQueue, err := url.Parse(queueURL); err == nil {
			if parsedEndpoint, err := url.Parse(publicEndpoint); err == nil && parsedEndpoint.Host != "" {
				parsedQueue.Scheme = parsedEndpoint.Scheme
				parsedQueue.Host = parsedEndpoint.Host
				queueURL = parsedQueue.String()
			}
		}
		auditOut, auditErr := sqsClient.GetQueueUrl(checkCtx, &sqs.GetQueueUrlInput{
			QueueName: aws.String(auditQueueName),
		})
		cancel()

		if s3Err == nil && ragErr == nil && auditErr == nil {
			// Use internal Docker endpoint (http://localstack:4566), NOT publicEndpoint
			ragQueueURL = rewriteQueueHost(*ragOut.QueueUrl, endpoint)
			auditQueueURL = rewriteQueueHost(*auditOut.QueueUrl, endpoint)
			appLog.Info("aws: connected to localstack", "endpoint", endpoint, "bucket", bucketName,
				"rag_queue_url", ragQueueURL, "audit_queue_url", auditQueueURL)
			break
		}

		waitTime := time.Duration(i+1) * 2 * time.Second
		appLog.Warn("aws: localstack resource check failed", "attempt", i+1, "max_attempts", maxRetries,
			"s3_error", s3Err, "rag_sqs_error", ragErr, "audit_sqs_error", auditErr, "retry_in", waitTime)

		if i < maxRetries-1 {
			time.Sleep(waitTime)
		} else {
			appLog.Error("aws: localstack resources unavailable", "attempts", maxRetries)
			log.Fatalf("❌ Failed to connect to LocalStack resources after %d attempts", maxRetries)
		}
	}

	return &Clients{
		S3:            s3Client,
		Presigner:     s3.NewPresignClient(s3PublicClient),
		SNS:           snsClient,
		SQS:           sqsClient,
		BucketName:    bucketName,
		TopicARN:      topicARN,
		RAGQueueURL:   ragQueueURL,
		AuditQueueURL: auditQueueURL,
		Logger:        appLog,
	}
}

// Ping verifies the configured documents bucket is reachable.
func (c *Clients) Ping(ctx context.Context) error {
	if c == nil || c.S3 == nil {
		return fmt.Errorf("s3 client not configured")
	}
	_, err := c.S3.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(c.BucketName),
	})
	return err
}

// DeleteObject removes an object from the documents bucket.
func (c *Clients) DeleteObject(ctx context.Context, key string) error {
	c.log().Debug("aws: deleting s3 object", "bucket", c.BucketName, "key", key)
	_, err := c.S3.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.BucketName),
		Key:    aws.String(key),
	})
	if err != nil {
		c.log().Error("aws: delete s3 object failed", "bucket", c.BucketName, "key", key, "error", err)
		return fmt.Errorf("delete s3 object %q: %w", key, err)
	}
	return nil
}
func GeneratePresignedURL(ctx context.Context, req Clients, filename string, docId string) (*v4.PresignedHTTPRequest, error) {
	cleanName := filepath.Base(strings.TrimSpace(filename))
	// Must match Document.S3Key so upload, worker parsing and delete agree.
	s3Key := fmt.Sprintf("uploads/%s/%s", docId, cleanName)
	bucketName := getenv("S3_BUCKET", "raw-docs")

	req.log().Debug("aws: presigning upload", "bucket", bucketName, "key", s3Key)
	resp, err := req.Presigner.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(s3Key),
	}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		req.log().Error("aws: presign upload failed", "bucket", bucketName, "key", s3Key, "error", err)
		return nil, err
	}

	return resp, nil
}

// PresignUpload signs an S3 PUT URL and maps it to the API contract.
func (c *Clients) PresignUpload(ctx context.Context, filename string, docId string) (*contracts.PresignedUploadInfo, error) {
	presigned, err := GeneratePresignedURL(ctx, *c, filename, docId)
	if err != nil {
		return nil, err
	}

	return &contracts.PresignedUploadInfo{
		Method:           presigned.Method,
		URL:              presigned.URL,
		Headers:          presigned.SignedHeader,
		ExpiresInSeconds: int((15 * time.Minute).Seconds()),
	}, nil
}
