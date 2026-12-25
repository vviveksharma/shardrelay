package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vviveksharma/shardrelay/internal/jobs"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
)

func TestCleanupSessions(t *testing.T) {
	var calledAt time.Time
	sessionRepo := &mocks.MockTenantSessionRepo{
		DeleteClearedSessionsFn: func(_ context.Context, now time.Time) (int64, error) {
			calledAt = now
			return 5, nil
		},
	}

	deleted, err := jobs.CleanupSessions(context.Background(), sessionRepo, logger.Nop())
	if err != nil {
		t.Fatalf("CleanupSessions returned error: %v", err)
	}
	if deleted != 5 {
		t.Fatalf("expected 5 deleted sessions, got %d", deleted)
	}
	if calledAt.IsZero() || calledAt.Location() != time.UTC {
		t.Fatalf("expected a UTC timestamp, got %v", calledAt)
	}
}

func TestCleanupSessions_Error(t *testing.T) {
	sessionRepo := &mocks.MockTenantSessionRepo{
		DeleteClearedSessionsFn: func(context.Context, time.Time) (int64, error) {
			return 0, errors.New("db down")
		},
	}

	if _, err := jobs.CleanupSessions(context.Background(), sessionRepo, logger.Nop()); err == nil {
		t.Fatal("expected the repository error to be returned")
	}
}

func TestStartSessionCleanup_RunsImmediatelyAndOnTick(t *testing.T) {
	ran := make(chan struct{}, 4)
	sessionRepo := &mocks.MockTenantSessionRepo{
		DeleteClearedSessionsFn: func(context.Context, time.Time) (int64, error) {
			ran <- struct{}{}
			return 0, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		jobs.StartSessionCleanup(ctx, sessionRepo, 10*time.Millisecond, logger.Nop())
		close(done)
	}()

	// The job must run once at startup and again when the ticker fires.
	for i := 0; i < 2; i++ {
		select {
		case <-ran:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("cleanup run %d did not happen", i+1)
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup job did not stop after cancellation")
	}
}

func TestStartSessionCleanup_InvalidInterval(t *testing.T) {
	done := make(chan struct{})
	go func() {
		jobs.StartSessionCleanup(context.Background(), &mocks.MockTenantSessionRepo{}, 0, logger.Nop())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup job should return immediately for a non-positive interval")
	}
}
