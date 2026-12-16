package store

import (
	"path/filepath"
	"testing"

	"xxgkami/backend/internal/config"
)

func TestSQLiteBusyTimeoutConfigured(t *testing.T) {
	cfg := &config.Config{
		DBDriver:      "sqlite",
		DBDSN:         filepath.Join(t.TempDir(), "busy-timeout.db"),
		RunMigrations: true,
		Seed:          false,
	}
	db, err := Init(cfg)
	if err != nil {
		t.Fatalf("init sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	defer sqlDB.Close()
	var timeout int
	if err := db.Raw("PRAGMA busy_timeout").Scan(&timeout).Error; err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if timeout < 5000 {
		t.Fatalf("busy_timeout = %d, want >= 5000", timeout)
	}
	var mode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}
