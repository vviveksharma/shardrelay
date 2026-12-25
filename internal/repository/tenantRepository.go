package repository

import (
	"context"
	"errors"
	"strings"

	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/logger"
	"gorm.io/gorm"
)

// ErrTenantConflict means the user_name is already registered.
var ErrTenantConflict = errors.New("tenant user_name already exists")

// ITenantRepo is the persistence contract for tenants.
type ITenantRepo interface {
	CreateTenant(ctx context.Context, tenant *dbmodels.Tenant) error
	GetTenantByID(ctx context.Context, tenantID string) (*dbmodels.Tenant, error)
	GetTenantByUserName(ctx context.Context, userName string) (*dbmodels.Tenant, error)
	// GetTenantByAPIKeyLookup resolves the single row whose indexed lookup value
	// matches; the caller still verifies the bcrypt hash.
	GetTenantByAPIKeyLookup(ctx context.Context, lookup string) (*dbmodels.Tenant, error)
	ListTenant(ctx context.Context) ([]dbmodels.Tenant, error)
	UpdateAPIKey(ctx context.Context, tenantID, apiKeyHash, apiKeyLookup string) error
}

// TenantRepo is the Postgres-backed implementation of ITenantRepo.
type TenantRepo struct {
	db  *gorm.DB
	log *logger.Logger
}

// NewTenantRepository builds a TenantRepo using the injected database handle.
func NewTenantRepository(db *gorm.DB, log *logger.Logger) ITenantRepo {
	return &TenantRepo{db: db, log: logger.OrNop(log)}
}

func (t *TenantRepo) CreateTenant(ctx context.Context, tenant *dbmodels.Tenant) error {
	if err := t.db.WithContext(ctx).Create(tenant).Error; err != nil {
		if isDuplicateKey(err) {
			t.log.Warn("repository: tenant user_name already exists", "user_name", tenant.UserName)
			return ErrTenantConflict
		}
		t.log.Error("repository: create tenant failed", "user_name", tenant.UserName, "error", err)
		return err
	}
	return nil
}

func (t *TenantRepo) GetTenantByID(ctx context.Context, tenantID string) (*dbmodels.Tenant, error) {
	var tenant dbmodels.Tenant
	err := t.db.WithContext(ctx).Where("id = ?", tenantID).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		t.log.Warn("repository: tenant not found", "tenant_id", tenantID)
		return nil, ErrNotFound
	}
	if err != nil {
		t.log.Error("repository: get tenant failed", "tenant_id", tenantID, "error", err)
		return nil, err
	}
	return &tenant, nil
}

func (t *TenantRepo) GetTenantByUserName(ctx context.Context, userName string) (*dbmodels.Tenant, error) {
	var tenant dbmodels.Tenant
	err := t.db.WithContext(ctx).Where("user_name = ?", userName).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		t.log.Warn("repository: tenant not found", "user_name", userName)
		return nil, ErrNotFound
	}
	if err != nil {
		t.log.Error("repository: get tenant by user_name failed", "user_name", userName, "error", err)
		return nil, err
	}
	return &tenant, nil
}

func (t *TenantRepo) GetTenantByAPIKeyLookup(ctx context.Context, lookup string) (*dbmodels.Tenant, error) {
	var tenant dbmodels.Tenant
	err := t.db.WithContext(ctx).Where("api_key_lookup = ?", lookup).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		t.log.Warn("repository: tenant not found for api key lookup")
		return nil, ErrNotFound
	}
	if err != nil {
		t.log.Error("repository: get tenant by api key lookup failed", "error", err)
		return nil, err
	}
	return &tenant, nil
}

func (t *TenantRepo) ListTenant(ctx context.Context) ([]dbmodels.Tenant, error) {
	tenants := make([]dbmodels.Tenant, 0)
	if err := t.db.WithContext(ctx).Order("created_at ASC").Find(&tenants).Error; err != nil {
		t.log.Error("repository: list tenants failed", "error", err)
		return nil, err
	}
	return tenants, nil
}

func (t *TenantRepo) UpdateAPIKey(ctx context.Context, tenantID, apiKeyHash, apiKeyLookup string) error {
	result := t.db.WithContext(ctx).Model(&dbmodels.Tenant{}).
		Where("id = ?", tenantID).
		Updates(map[string]any{"api_key": apiKeyHash, "api_key_lookup": apiKeyLookup})
	if result.Error != nil {
		t.log.Error("repository: update api key failed", "tenant_id", tenantID, "error", result.Error)
		return result.Error
	}
	if result.RowsAffected == 0 {
		t.log.Warn("repository: update api key affected no rows", "tenant_id", tenantID)
		return ErrNotFound
	}
	return nil
}

// isDuplicateKey detects a Postgres unique violation without depending on the driver.
func isDuplicateKey(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "23505") || strings.Contains(msg, "duplicate key")
}
