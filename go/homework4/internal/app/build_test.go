package app

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"blog/config"
)

func TestBuildWiresDependencies(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:            "prod", // 用 release 模式，避免 gin debug 输出
		DatabaseURL:    dsn,
		JWTSecret:      "test-secret",
		RequestTimeout: 3 * time.Second, // 零值会立刻超时，正常配置由 config.Load 兜底
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	defer d.close(log)

	if d.db == nil || d.sqlDB == nil || d.handler == nil {
		t.Fatalf("build() returned incomplete deps: %+v", d)
	}

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	d.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", rec.Code)
	}
}

func TestBuildFailsWhenSchemaMissing(t *testing.T) {
	dsn := testDSNWithSchema(t, false) // 空 schema
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:         "prod",
		DatabaseURL: dsn,
		JWTSecret:   "test-secret",
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err == nil {
		if d != nil {
			d.close(log)
		}
		t.Fatal("build() = nil error, want errSchemaNotMigrated")
	}
	if !errors.Is(err, errSchemaNotMigrated) {
		t.Fatalf("build() error = %v, want errSchemaNotMigrated", err)
	}
}
