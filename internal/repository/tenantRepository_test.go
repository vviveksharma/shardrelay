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

var tenantColumns = []string{
	"id", "user_name", "password", "api_key", "api_key_lookup", "created_at", "updated_at",
}

func newTestTenantRepo(t *testing.T) (repository.ITenantRepo, sqlmock.Sqlmock) {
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

	return repository.NewTenantRepository(gormDB, applogger.Nop()), mock
}

func TestTenantRepo_CreateTenant(t *testing.T) {
	repo, mock := newTestTenantRepo(t)
	tenant := &dbmodels.Tenant{
		Id:       testTenantID,
		UserName: "alice",
		Password: "hashed",
	}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "tenant_tbl"`).
		WithArgs(tenant.Id, tenant.UserName, tenant.Password, "", "", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatalf("CreateTenant returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestTenantRepo_CreateTenant_Conflict(t *testing.T) {
	repo, mock := newTestTenantRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "tenant_tbl"`).
		WillReturnError(errors.New(`duplicate key value violates unique constraint "tenant_tbl_user_name_key" (SQLSTATE 23505)`))
	mock.ExpectRollback()

	err := repo.CreateTenant(context.Background(), &dbmodels.Tenant{Id: testTenantID, UserName: "alice"})
	if !errors.Is(err, repository.ErrTenantConflict) {
		t.Fatalf("expected ErrTenantConflict, got %v", err)
	}
}

func TestTenantRepo_GetTenantByID(t *testing.T) {
	repo, mock := newTestTenantRepo(t)
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(tenantColumns).
		AddRow(testTenantID, "alice", "hashed", "keyhash", "keylookup", now, now)
	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" WHERE id = \$1`).
		WithArgs(testTenantID, 1).
		WillReturnRows(rows)

	tenant, err := repo.GetTenantByID(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("GetTenantByID returned error: %v", err)
	}
	if tenant.Id != testTenantID || tenant.UserName != "alice" || tenant.ApiKey != "keyhash" {
		t.Fatalf("unexpected tenant: %+v", tenant)
	}
}

func TestTenantRepo_GetTenantByID_NotFound(t *testing.T) {
	repo, mock := newTestTenantRepo(t)

	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" WHERE id = \$1`).
		WithArgs(testTenantID, 1).
		WillReturnRows(sqlmock.NewRows(tenantColumns))

	_, err := repo.GetTenantByID(context.Background(), testTenantID)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestTenantRepo_GetTenantByUserName(t *testing.T) {
	repo, mock := newTestTenantRepo(t)
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(tenantColumns).
		AddRow(testTenantID, "alice", "hashed", "", "", now, now)
	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" WHERE user_name = \$1`).
		WithArgs("alice", 1).
		WillReturnRows(rows)

	tenant, err := repo.GetTenantByUserName(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetTenantByUserName returned error: %v", err)
	}
	if tenant.UserName != "alice" {
		t.Fatalf("unexpected tenant: %+v", tenant)
	}
}

func TestTenantRepo_ListTenant(t *testing.T) {
	repo, mock := newTestTenantRepo(t)
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(tenantColumns).
		AddRow(testTenantID, "alice", "hashed", "", "", now, now).
		AddRow("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "bob", "hashed", "", "", now, now)
	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" ORDER BY created_at ASC`).
		WillReturnRows(rows)

	tenants, err := repo.ListTenant(context.Background())
	if err != nil {
		t.Fatalf("ListTenant returned error: %v", err)
	}
	if len(tenants) != 2 || tenants[1].UserName != "bob" {
		t.Fatalf("unexpected tenants: %+v", tenants)
	}
}

func TestTenantRepo_UpdateAPIKey(t *testing.T) {
	repo, mock := newTestTenantRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "tenant_tbl" SET "api_key"=\$1,"api_key_lookup"=\$2,"updated_at"=\$3 WHERE id = \$4`).
		WithArgs("new-hash", "new-lookup", sqlmock.AnyArg(), testTenantID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.UpdateAPIKey(context.Background(), testTenantID, "new-hash", "new-lookup"); err != nil {
		t.Fatalf("UpdateAPIKey returned error: %v", err)
	}
}

func TestTenantRepo_GetTenantByAPIKeyLookup(t *testing.T) {
	repo, mock := newTestTenantRepo(t)
	now := time.Now().UTC().Truncate(time.Second)

	rows := sqlmock.NewRows(tenantColumns).
		AddRow(testTenantID, "alice", "hashed", "keyhash", "lookup", now, now)
	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" WHERE api_key_lookup = \$1`).
		WithArgs("lookup", 1).
		WillReturnRows(rows)

	tenant, err := repo.GetTenantByAPIKeyLookup(context.Background(), "lookup")
	if err != nil {
		t.Fatalf("GetTenantByAPIKeyLookup returned error: %v", err)
	}
	if tenant.Id != testTenantID || tenant.ApiKey != "keyhash" {
		t.Fatalf("unexpected tenant: %+v", tenant)
	}
}

func TestTenantRepo_GetTenantByAPIKeyLookup_NotFound(t *testing.T) {
	repo, mock := newTestTenantRepo(t)

	mock.ExpectQuery(`SELECT \* FROM "tenant_tbl" WHERE api_key_lookup = \$1`).
		WithArgs("missing", 1).
		WillReturnRows(sqlmock.NewRows(tenantColumns))

	_, err := repo.GetTenantByAPIKeyLookup(context.Background(), "missing")
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestTenantRepo_UpdateAPIKey_NotFound(t *testing.T) {
	repo, mock := newTestTenantRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "tenant_tbl" SET "api_key"=\$1,"api_key_lookup"=\$2,"updated_at"=\$3 WHERE id = \$4`).
		WithArgs("new-hash", "new-lookup", sqlmock.AnyArg(), testTenantID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := repo.UpdateAPIKey(context.Background(), testTenantID, "new-hash", "new-lookup")
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
