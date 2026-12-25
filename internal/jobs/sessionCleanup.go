// Package jobs holds periodic background maintenance tasks.
package jobs

import (
	"context"
	"time"

	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/repository"
)

// CleanupSessions deletes expired and revoked tenant sessions and reports how
// many rows were removed.
func CleanupSessions(ctx context.Context, sessionRepo repository.ITenantSessionRepo, log *logger.Logger) (int64, error) {
	log = logger.OrNop(log)

	now := time.Now().UTC()
	deleted, err := sessionRepo.DeleteClearedSessions(ctx, now)
	if err != nil {
		log.Error("session cleanup failed", "error", err)
		return 0, err
	}

	log.Info("session cleanup completed", "deleted", deleted)
	return deleted, nil
}

// StartSessionCleanup runs CleanupSessions immediately and then every interval
// until ctx is cancelled.
func StartSessionCleanup(ctx context.Context, sessionRepo repository.ITenantSessionRepo, interval time.Duration, log *logger.Logger) {
	log = logger.OrNop(log)
	if interval <= 0 {
		log.Error("session cleanup disabled: interval must be positive", "interval", interval)
		return
	}

	log.Info("session cleanup started", "interval", interval)
	if _, err := CleanupSessions(ctx, sessionRepo, log); err != nil && ctx.Err() == nil {
		log.Warn("initial session cleanup failed; will retry on the next tick", "error", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("session cleanup stopped")
			return
		case <-ticker.C:
			if _, err := CleanupSessions(ctx, sessionRepo, log); err != nil && ctx.Err() == nil {
				log.Warn("session cleanup failed; will retry on the next tick", "error", err)
			}
		}
	}
}
