package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestLoadZeroConfigDefaults 验证无配置文件时直接使用开箱即用的内置默认值。
func TestLoadZeroConfigDefaults(t *testing.T) {
	t.Chdir(t.TempDir())

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load zero-config failed: %v", err)
	}
	if cfg.Server.Port != 8080 || cfg.Server.Mode != "release" {
		t.Fatalf("unexpected default server config: %+v", cfg.Server)
	}
	if cfg.Source != "default" || cfg.ConfigFile != "" {
		t.Fatalf("expected default config source, got source=%q file=%q", cfg.Source, cfg.ConfigFile)
	}
	if !reflect.DeepEqual(cfg.Server.Routes, []string{"/v1"}) {
		t.Fatalf("unexpected default routes: %v", cfg.Server.Routes)
	}
	if !cfg.Server.HomeEnabled {
		t.Fatal("expected default server.home_enabled=true")
	}
	if cfg.Hitokoto.BaseURL == "" || cfg.Hitokoto.CacheDir != "./data/hitokoto" || !cfg.Hitokoto.SyncEnabled || cfg.Hitokoto.SyncTime != "03:00" {
		t.Fatalf("unexpected default hitokoto config: %+v", cfg.Hitokoto)
	}
}

// TestLoadEnvOverridesWithoutFile 验证无配置文件时可通过环境变量覆盖端口与多路由配置。
func TestLoadEnvOverridesWithoutFile(t *testing.T) {
	t.Chdir(t.TempDir())

	t.Setenv("APP_SERVER_PORT", "9090")
	t.Setenv("APP_SERVER_ROUTES", "/, v1/ , /v1")
	t.Setenv("APP_SERVER_HOME_ENABLED", "false")
	t.Setenv("APP_LOG_LEVEL", "debug")
	t.Setenv("APP_HITOKOTO_CACHE_DIR", "/tmp/hitokoto-cache")
	t.Setenv("APP_HITOKOTO_SYNC_TIME", "04:30")
	t.Setenv("APP_HITOKOTO_SYNC_ENABLED", "false")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load with env overrides failed: %v", err)
	}
	if cfg.Hitokoto.SyncEnabled {
		t.Error("expected hitokoto.sync_enabled=false via env override")
	}
	if cfg.Hitokoto.SyncTime != "04:30" {
		t.Errorf("expected hitokoto.sync_time=04:30, got %q", cfg.Hitokoto.SyncTime)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("expected port=9090, got %d", cfg.Server.Port)
	}
	if !reflect.DeepEqual(cfg.Server.Routes, []string{"/", "/v1"}) {
		t.Errorf("expected normalized deduplicated routes [/ /v1], got %v", cfg.Server.Routes)
	}
	if cfg.Server.HomeEnabled {
		t.Error("expected server.home_enabled=false via env override")
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("expected log.level=debug, got %q", cfg.Log.Level)
	}
	if cfg.Hitokoto.CacheDir != "/tmp/hitokoto-cache" {
		t.Errorf("unexpected cache_dir: %q", cfg.Hitokoto.CacheDir)
	}
}

// TestLoadExplicitYAMLAndValidation 验证显式 YAML 文件加载及冲突路由拦截。
func TestLoadExplicitYAMLAndValidation(t *testing.T) {
	tmpDir := t.TempDir()
	validPath := filepath.Join(tmpDir, "custom.yaml")
	validYAML := `
server:
  port: 8088
  routes:
    - "/"
    - "/api/hitokoto"
`
	if err := os.WriteFile(validPath, []byte(validYAML), 0o600); err != nil {
		t.Fatalf("write custom.yaml: %v", err)
	}

	cfg, err := Load(validPath)
	if err != nil {
		t.Fatalf("Load custom.yaml failed: %v", err)
	}
	if cfg.Server.Port != 8088 || !reflect.DeepEqual(cfg.Server.Routes, []string{"/", "/api/hitokoto"}) {
		t.Fatalf("unexpected custom config: %+v", cfg.Server)
	}
	if cfg.Source != "file" || cfg.ConfigFile != validPath {
		t.Fatalf("expected file config source %q, got source=%q file=%q", validPath, cfg.Source, cfg.ConfigFile)
	}

	conflictPath := filepath.Join(tmpDir, "conflict.yaml")
	conflictYAML := `
server:
  routes:
    - "/healthz"
`
	if err := os.WriteFile(conflictPath, []byte(conflictYAML), 0o600); err != nil {
		t.Fatalf("write conflict.yaml: %v", err)
	}
	if _, err := Load(conflictPath); err == nil {
		t.Fatal("expected error when route conflicts with /healthz")
	}

	statusConflictPath := filepath.Join(tmpDir, "conflict_status.yaml")
	statusConflictYAML := `
server:
  routes:
    - "/status"
`
	if err := os.WriteFile(statusConflictPath, []byte(statusConflictYAML), 0o600); err != nil {
		t.Fatalf("write conflict_status.yaml: %v", err)
	}
	if _, err := Load(statusConflictPath); err == nil {
		t.Fatal("expected error when route conflicts with /status")
	}

	badTimePath := filepath.Join(tmpDir, "bad_time.yaml")
	badTimeYAML := `
hitokoto:
  sync_enabled: true
  sync_time: "25:99"
`
	if err := os.WriteFile(badTimePath, []byte(badTimeYAML), 0o600); err != nil {
		t.Fatalf("write bad_time.yaml: %v", err)
	}
	if _, err := Load(badTimePath); err == nil {
		t.Fatal("expected error when hitokoto.sync_time is invalid")
	}
}

// TestLoadDefaultConfigFile 验证当前目录存在 config.yaml 时自动加载并标记外部配置来源。
func TestLoadDefaultConfigFile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	yamlContent := `
server:
  port: 8099
`
	if err := os.WriteFile(filepath.Join(tmpDir, "config.yaml"), []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load default config.yaml failed: %v", err)
	}
	if cfg.Server.Port != 8099 {
		t.Fatalf("expected port=8099, got %d", cfg.Server.Port)
	}
	if cfg.Source != "file" || cfg.ConfigFile != "config.yaml" {
		t.Fatalf("expected file config source config.yaml, got source=%q file=%q", cfg.Source, cfg.ConfigFile)
	}
}
