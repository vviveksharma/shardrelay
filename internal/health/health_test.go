package health_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/vviveksharma/shardrelay/internal/health"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestChecker_CheckDB(t *testing.T) {
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatalf("create sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	gormDB, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger:               logger.Default.LogMode(logger.Silent),
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("open gorm: %v", err)
	}

	mock.ExpectPing()

	if err := health.New(gormDB, nil, nil).CheckDB(context.Background()); err != nil {
		t.Fatalf("CheckDB returned error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestChecker_MissingDependencies(t *testing.T) {
	checker := health.New(nil, nil, nil)

	if err := checker.CheckDB(context.Background()); err == nil {
		t.Fatal("expected an error when the database is not configured")
	}
	if err := checker.CheckAWS(context.Background()); err == nil {
		t.Fatal("expected an error when the aws client is not configured")
	}
	if err := checker.CheckOllama(context.Background()); err == nil {
		t.Fatal("expected an error when the ollama client is not configured")
	}
}
