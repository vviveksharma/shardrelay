package repository

import (
	"context"
	"errors"
	"time"

	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"gorm.io/gorm"
)

// ITenantSessionRepo persists every issued tenant login token.
type ITenantSessionRepo interface {
	CreateSession(ctx context.Context, session *dbmodels.TenantSession) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*dbmodels.TenantSession, error)
	RevokeSession(ctx context.Context, tokenHash string) error
	RevokeTenantSessions(ctx context.Context, tenantID string) error
	// DeleteClearedSessions removes expired or revoked sessions and returns how many were deleted.
	DeleteClearedSessions(ctx context.Context, now time.Time) (int64, error)
}

// TenantSessionRepo is the Postgres-backed implementation of ITenantSessionRepo.
type TenantSessionRepo struct {
	db  *gorm.DB
	log *logger.Logger
}

// NewTenantSessionRepository builds a TenantSessionRepo with the injected handle.
func NewTenantSessionRepository(db *gorm.DB, log *logger.Logger) ITenantSessionRepo {
	return &TenantSessionRepo{db: db, log: logger.OrNop(log)}
}

func (s *TenantSessionRepo) CreateSession(ctx context.Context, session *dbmodels.TenantSession) error {
	if err := s.db.WithContext(ctx).Create(session).Error; err != nil {
		s.log.Error("repository: create tenant session failed", "tenant_id", session.TenantID, "error", err)
		return err
	}
	return nil
}

func (s *TenantSessionRepo) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*dbmodels.TenantSession, error) {
	var session dbmodels.TenantSession
	err := s.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		s.log.Warn("repository: tenant session not found")
		return nil, ErrNotFound
	}
	if err != nil {
		s.log.Error("repository: get tenant session failed", "error", err)
		return nil, err
	}
	return &session, nil
}

func (s *TenantSessionRepo) RevokeSession(ctx context.Context, tokenHash string) error {
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&dbmodels.TenantSession{}).
		Where("token_hash = ? AND revoked_at IS NULL", tokenHash).
		Update("revoked_at", now)
	if result.Error != nil {
		s.log.Error("repository: revoke tenant session failed", "error", result.Error)
		return result.Error
	}
	if result.RowsAffected == 0 {
		s.log.Warn("repository: revoke tenant session affected no rows")
		return ErrNotFound
	}
	return nil
}

func (s *TenantSessionRepo) RevokeTenantSessions(ctx context.Context, tenantID string) error {
	now := time.Now().UTC()
	if err := s.db.WithContext(ctx).Model(&dbmodels.TenantSession{}).
		Where("tenant_id = ? AND revoked_at IS NULL", tenantID).
		Update("revoked_at", now).Error; err != nil {
		s.log.Error("repository: revoke tenant sessions failed", "tenant_id", tenantID, "error", err)
		return err
	}
	return nil
}

func (s *TenantSessionRepo) DeleteClearedSessions(ctx context.Context, now time.Time) (int64, error) {
	result := s.db.WithContext(ctx).
		Where("expires_at < ? OR revoked_at IS NOT NULL", now).
		Delete(&dbmodels.TenantSession{})
	if result.Error != nil {
		s.log.Error("repository: delete cleared sessions failed", "error", result.Error)
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
