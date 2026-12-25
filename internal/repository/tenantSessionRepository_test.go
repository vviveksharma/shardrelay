package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	applogger "github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var sessionColumns = []string{
	"session_id", "tenant_id", "token_hash", "expires_at", "revoked_at", "created_at",
}

func newTestSessionRepo(t *testing.T) (repository.ITenantSessionRepo, sqlmock.Sqlmock) {
	t.Helper()

	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	gormDB, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open gorm: %v", err)
	}

	return repository.NewTenantSessionRepository(gormDB, applogger.Nop()), mock
}

func TestSessionRepo_CreateSession(t *testing.T) {
	repo, mock := newTestSessionRepo(t)
	session := &dbmodels.TenantSession{
		SessionID: "11111111-1111-1111-1111-111111111111",
		TenantID:  testTenantID,
		TokenHash: "hash",
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "tenant_sessions"`).
		WithArgs(session.SessionID, session.TenantID, session.TokenHash, session.ExpiresAt, nil, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.CreateSession(context.Background(), session); err != nil {
		t.Fatalf("CreateSession returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestSessionRepo_GetSessionByTokenHash(t *testing.T) {
	repo, mock := newTestSessionRepo(t)
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(time.Hour)

	rows := sqlmock.NewRows(sessionColumns).
		AddRow("11111111-1111-1111-1111-111111111111", testTenantID, "hash", expires, nil, now)
	mock.ExpectQuery(`SELECT \* FROM "tenant_sessions" WHERE token_hash = \$1`).
		WithArgs("hash", 1).
		WillReturnRows(rows)

	session, err := repo.GetSessionByTokenHash(context.Background(), "hash")
	if err != nil {
		t.Fatalf("GetSessionByTokenHash returned error: %v", err)
	}
	if session.TenantID != testTenantID || session.RevokedAt != nil {
		t.Fatalf("unexpected session: %+v", session)
	}
}

func TestSessionRepo_GetSessionByTokenHash_NotFound(t *testing.T) {
	repo, mock := newTestSessionRepo(t)

	mock.ExpectQuery(`SELECT \* FROM "tenant_sessions" WHERE token_hash = \$1`).
		WithArgs("missing", 1).
		WillReturnRows(sqlmock.NewRows(sessionColumns))

	_, err := repo.GetSessionByTokenHash(context.Background(), "missing")
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSessionRepo_RevokeSession(t *testing.T) {
	repo, mock := newTestSessionRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "tenant_sessions" SET "revoked_at"=\$1 WHERE token_hash = \$2 AND revoked_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), "hash").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.RevokeSession(context.Background(), "hash"); err != nil {
		t.Fatalf("RevokeSession returned error: %v", err)
	}
}

func TestSessionRepo_RevokeSession_NotFound(t *testing.T) {
	repo, mock := newTestSessionRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "tenant_sessions" SET "revoked_at"=\$1 WHERE token_hash = \$2 AND revoked_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), "hash").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := repo.RevokeSession(context.Background(), "hash")
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSessionRepo_DeleteClearedSessions(t *testing.T) {
	repo, mock := newTestSessionRepo(t)
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "tenant_sessions" WHERE expires_at < \$1 OR revoked_at IS NOT NULL`).
		WithArgs(now).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectCommit()

	deleted, err := repo.DeleteClearedSessions(context.Background(), now)
	if err != nil {
		t.Fatalf("DeleteClearedSessions returned error: %v", err)
	}
	if deleted != 4 {
		t.Fatalf("expected 4 deleted sessions, got %d", deleted)
	}
}

func TestSessionRepo_RevokeTenantSessions(t *testing.T) {
	repo, mock := newTestSessionRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "tenant_sessions" SET "revoked_at"=\$1 WHERE tenant_id = \$2 AND revoked_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), testTenantID).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	if err := repo.RevokeTenantSessions(context.Background(), testTenantID); err != nil {
		t.Fatalf("RevokeTenantSessions returned error: %v", err)
	}
}
