#!/bin/bash
set -e

ENDPOINT="http://localhost:4566"
REGION="us-east-1"
BUCKET="raw-docs"
TOPIC_NAME="doc-events-topic"
RAG_QUEUE="rag-queue"
AUDIT_QUEUE="audit-log-queue"
DLQ_NAME="rag-dlq"

export AWS_ACCESS_KEY_ID=test
export AWS_SECRET_ACCESS_KEY=test
export AWS_DEFAULT_REGION=$REGION

echo "Provisioning LocalStack resources..."

# 1. Create S3 Bucket
aws --endpoint-url=$ENDPOINT s3 mb s3://$BUCKET --region $REGION

# 2. Create SNS Topic
TOPIC_ARN=$(aws --endpoint-url=$ENDPOINT sns create-topic --name $TOPIC_NAME --region $REGION --query 'TopicArn' --output text)

# 3. Create DLQ and Main Queues
DLQ_URL=$(aws --endpoint-url=$ENDPOINT sqs create-queue --queue-name $DLQ_NAME --region $REGION --query 'QueueUrl' --output text)
DLQ_ARN=$(aws --endpoint-url=$ENDPOINT sqs get-queue-attributes --queue-url $DLQ_URL --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)

RAG_QUEUE_URL=$(aws --endpoint-url=$ENDPOINT sqs create-queue --queue-name $RAG_QUEUE --region $REGION \
  --attributes "{\"VisibilityTimeout\":\"180\",\"RedrivePolicy\":\"{\\\"deadLetterTargetArn\\\":\\\"$DLQ_ARN\\\",\\\"maxReceiveCount\\\":\\\"3\\\"}\"}" \
  --query 'QueueUrl' --output text)
RAG_QUEUE_ARN=$(aws --endpoint-url=$ENDPOINT sqs get-queue-attributes --queue-url $RAG_QUEUE_URL --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)

AUDIT_QUEUE_URL=$(aws --endpoint-url=$ENDPOINT sqs create-queue --queue-name $AUDIT_QUEUE --region $REGION --query 'QueueUrl' --output text)
AUDIT_QUEUE_ARN=$(aws --endpoint-url=$ENDPOINT sqs get-queue-attributes --queue-url $AUDIT_QUEUE_URL --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)

# 4. Subscribe both SQS Queues to SNS Topic (Fan-Out)
aws --endpoint-url=$ENDPOINT sns subscribe --topic-arn $TOPIC_ARN --protocol sqs --notification-endpoint $RAG_QUEUE_ARN --region $REGION
aws --endpoint-url=$ENDPOINT sns subscribe --topic-arn $TOPIC_ARN --protocol sqs --notification-endpoint $AUDIT_QUEUE_ARN --region $REGION

# 5. Configure S3 Bucket Notification -> SNS Topic
aws --endpoint-url=$ENDPOINT s3api put-bucket-notification-configuration \
  --bucket $BUCKET \
  --notification-configuration "{
    \"TopicConfigurations\": [
      {
        \"TopicArn\": \"$TOPIC_ARN\",
        \"Events\": [\"s3:ObjectCreated:*\"]
      }
    ]
  }"

echo "LocalStack S3 -> SNS -> SQS setup complete."