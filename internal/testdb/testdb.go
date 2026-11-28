// Package testdb gives tests an isolated Postgres schema.
package testdb

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/karanhassan/depindot-mvp/models"
)

// Open connects with the DB_* settings from the repo's .env (or the
// environment) and works inside a fresh, throwaway schema that is dropped
// when the test ends, so real tables are never touched. Skips the test when
// no database is configured.
func Open(t *testing.T) *gorm.DB {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	_ = godotenv.Load(filepath.Join(filepath.Dir(here), "..", "..", ".env"))
	if os.Getenv("DB_HOST") == "" {
		t.Skip("DB_HOST not set; skipping Postgres-backed tests")
	}
	base := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"))
	quiet := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}

	admin, err := gorm.Open(postgres.Open(base), quiet)
	if err != nil {
		t.Skipf("cannot connect to Postgres: %v", err)
	}
	schema := "test_" + uuid.NewString()[:8]
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if sqlDB, err := admin.DB(); err == nil {
			sqlDB.Close()
		}
	})

	db, err := gorm.Open(postgres.Open(base+" search_path="+schema), quiet)
	if err != nil {
		t.Fatalf("open test schema: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&models.Task{}, &models.Worker{}, &models.Result{}, &models.Customer{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}
