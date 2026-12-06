package config

import (
	"strings"
	"testing"
)

var configEnvNames = []string{
	"SF_GO_DATABASE_URL", "SF_GO_SCHEMA", "SF_GO_ADDRESS", "SF_GO_ALLOW_WILDCARD_BIND",
	"SF_GO_DB_CONNECT_TIMEOUT_SECONDS",
	"SF_GO_REQUEST_TIMEOUT_SECONDS", "SF_GO_MAX_CONCURRENT", "SF_GO_PROJECTION_TOKEN",
	"SF_GO_PROJECTION_CONSUMER", "SF_GO_AUTH_BURST", "SF_GO_AUTH_RATE_PER_SECOND",
	"SF_GO_SHUTDOWN_TIMEOUT_SECONDS",
}

func cleanConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range configEnvNames {
		t.Setenv(name, "")
	}
}

func TestLoadDefaultsAndRequiredDatabaseURL(t *testing.T) {
	cleanConfigEnv(t)
	if _, err := Load(); err == nil {
		t.Fatal("Load() succeeded without SF_GO_DATABASE_URL")
	}
	t.Setenv("SF_GO_DATABASE_URL", "postgres://unit-test.invalid/content")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Address != "127.0.0.1:8092" || cfg.Schema != "sf_go_v1" {
		t.Fatalf("unexpected defaults: address=%q schema=%q", cfg.Address, cfg.Schema)
	}
	if cfg.ProjectionConsumer != defaultProjectionConsumer || cfg.MaxConcurrent != 32 {
		t.Fatalf("unexpected service defaults: consumer=%q max_concurrent=%d", cfg.ProjectionConsumer, cfg.MaxConcurrent)
	}
}

func TestLoadRejectsWildcardBindWithoutOptIn(t *testing.T) {
	for _, address := range []string{":8092", "0.0.0.0:8092", "[::]:8092"} {
		t.Run(address, func(t *testing.T) {
			cleanConfigEnv(t)
			t.Setenv("SF_GO_DATABASE_URL", "postgres://unit-test.invalid/content")
			t.Setenv("SF_GO_ADDRESS", address)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "wildcard") {
				t.Fatalf("Load() error = %v, want wildcard bind rejection", err)
			}
		})
	}
}

func TestLoadAllowsExplicitWildcardOptIn(t *testing.T) {
	cleanConfigEnv(t)
	t.Setenv("SF_GO_DATABASE_URL", "postgres://unit-test.invalid/content")
	t.Setenv("SF_GO_ADDRESS", ":8092")
	t.Setenv("SF_GO_ALLOW_WILDCARD_BIND", "true")
	if _, err := Load(); err != nil {
		t.Fatalf("Load() with explicit wildcard opt-in error = %v", err)
	}
}

func TestLoadValidatesTimeoutAndProjectionSettings(t *testing.T) {
	t.Run("database timeout bounds", func(t *testing.T) {
		cleanConfigEnv(t)
		t.Setenv("SF_GO_DATABASE_URL", "postgres://unit-test.invalid/content")
		t.Setenv("SF_GO_DB_CONNECT_TIMEOUT_SECONDS", "0")
		if _, err := Load(); err == nil {
			t.Fatal("Load() accepted an out-of-range database timeout")
		}
	})
	t.Run("projection token", func(t *testing.T) {
		cleanConfigEnv(t)
		t.Setenv("SF_GO_DATABASE_URL", "postgres://unit-test.invalid/content")
		t.Setenv("SF_GO_PROJECTION_TOKEN", "too-short")
		if _, err := Load(); err == nil {
			t.Fatal("Load() accepted a weak projection token")
		}
	})
}
