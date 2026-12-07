package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cleanEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CONFIG_FILE", "LISTEN_ADDR", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "DATABASE_DRIVER", "SQLITE_PATH", "POSTGRES_DSN", "AUTH_SIGNING_KEY_FILE"} {
		name := "PARCELVAULT_" + key
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func configFile(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARCELVAULT_CONFIG_FILE", path)
}

func TestLoadPrecedence(t *testing.T) {
	cleanEnv(t)
	cfg, err := Load()
	if err != nil || cfg != (Config{
		ListenAddr: "127.0.0.1:8080", LogLevel: slog.LevelInfo, ShutdownTimeout: 10 * time.Second,
		DatabaseDriver: "sqlite", DatabaseSource: "data/parcelvault.db", AuthSigningKeyFile: "data/parcelvault-auth.key",
	}) {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	configFile(t, `{"listen_addr":"[::1]:9090","log_level":"debug","shutdown_timeout":"2s","database_driver":"postgres","postgres_dsn":"file-source","auth_signing_key_file":"file.key"}`)
	t.Setenv("PARCELVAULT_LOG_LEVEL", "WARN")
	t.Setenv("PARCELVAULT_POSTGRES_DSN", "test-source")
	t.Setenv("PARCELVAULT_AUTH_SIGNING_KEY_FILE", "environment.key")
	cfg, err = Load()
	if err != nil || cfg != (Config{
		ListenAddr: "[::1]:9090", LogLevel: slog.LevelWarn, ShutdownTimeout: 2 * time.Second,
		DatabaseDriver: "postgres", DatabaseSource: "test-source", AuthSigningKeyFile: "environment.key",
	}) {
		t.Fatalf("wrong effective settings, error %v", err)
	}
}

func TestInvalidConfig(t *testing.T) {
	cleanEnv(t)
	for _, content := range []string{
		`null`, `[]`, `{"private-marker": "private-marker"}`, `{}` + `{}`,
		`{"log_level":null}`, `{"log_level":2}`, `{"log_level":"private-marker"}`,
		`{"listen_addr":"private-marker"}`, `{"listen_addr":":80"}`,
		`{"listen_addr":"127.0.0.1:0"}`, `{"listen_addr":"127.0.0.1:65536"}`,
		`{"database_driver":"private-marker"}`, `{"database_driver":"postgres"}`, `{"sqlite_path":" "}`,
		`{"shutdown_timeout":"0s"}`, `{"shutdown_timeout":"31s"}`,
		`{"shutdown_timeout":"private-marker"}`, strings.Repeat(" ", maxFileSize) + "{}",
		`{"auth_signing_key_file":" "}`, `{"auth_signing_key_file":null}`,
	} {
		configFile(t, content)
		assertInvalid(t)
	}
	t.Setenv("PARCELVAULT_CONFIG_FILE", filepath.Join(t.TempDir(), "private-marker"))
	assertInvalid(t)
}

func TestEmptyEnvOverride(t *testing.T) {
	cleanEnv(t)
	t.Setenv("PARCELVAULT_LOG_LEVEL", "")
	assertInvalid(t)
}

func assertInvalid(t *testing.T) {
	t.Helper()
	if _, err := Load(); err == nil || strings.Contains(err.Error(), "private-marker") {
		t.Fatalf("expected a sanitized configuration error, got %v", err)
	}
}
