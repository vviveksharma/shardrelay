// Package health exposes liveness/readiness dependency checks.
package health

import (
	"context"
	"fmt"
	"time"

	"github.com/vviveksharma/shardrelay/aws"
	"github.com/vviveksharma/shardrelay/internal/ollama"
	"gorm.io/gorm"
)

// checkTimeout bounds every individual dependency probe.
const checkTimeout = 3 * time.Second

// Checker probes the backing services used by the server.
type Checker struct {
	db           *gorm.DB
	awsClient    *aws.Clients
	ollamaClient *ollama.Client
}

// New builds a Checker; any dependency may be nil in callers that only need a subset.
func New(db *gorm.DB, awsClient *aws.Clients, ollamaClient *ollama.Client) *Checker {
	return &Checker{db: db, awsClient: awsClient, ollamaClient: ollamaClient}
}

// CheckDB pings Postgres through the database/sql pool.
func (c *Checker) CheckDB(ctx context.Context) error {
	if c.db == nil {
		return fmt.Errorf("database not configured")
	}
	sqlDB, err := c.db.DB()
	if err != nil {
		return fmt.Errorf("database pool: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("database ping: %w", err)
	}
	return nil
}

// CheckAWS verifies the documents bucket is reachable.
func (c *Checker) CheckAWS(ctx context.Context) error {
	if c.awsClient == nil {
		return fmt.Errorf("aws client not configured")
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	if err := c.awsClient.Ping(ctx); err != nil {
		return fmt.Errorf("aws: %w", err)
	}
	return nil
}

// CheckOllama verifies the Ollama HTTP API answers.
func (c *Checker) CheckOllama(ctx context.Context) error {
	if c.ollamaClient == nil {
		return fmt.Errorf("ollama client not configured")
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	if err := c.ollamaClient.Ping(ctx); err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	return nil
}
