package server

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hitokoto-go/internal/config"
)

// TestNewLoggerJSONDurationFormat 验证 JSON 日志会将时间间隔属性格式化为可读字符串。
func TestNewLoggerJSONDurationFormat(t *testing.T) {
	origDefault := slog.Default()
	defer slog.SetDefault(origDefault)

	logPath := filepath.Join(t.TempDir(), "test.log")
	log, closeLog, err := NewLogger(
		config.LogConfig{
			Level:    "info",
			Format:   "json",
			Output:   "file",
			FilePath: logPath,
		},
	)
	if err != nil {
		t.Fatalf("NewLogger failed: %v", err)
	}

	log.Info("shutdown signal received",
		slog.Duration("timeout", 10*time.Second),
		slog.Int("code", 200),
	)

	if err := closeLog(); err != nil {
		t.Fatalf("closeLog failed: %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file failed: %v", err)
	}

	var entry map[string]any
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("unmarshal log json failed: %v (raw=%s)", err, string(raw))
	}

	if got, ok := entry["time"].(string); !ok {
		t.Fatalf("expected time string, got %T (%v)", entry["time"], entry["time"])
	} else if parsed, err := time.Parse(logTimeFormat, got); err != nil || parsed.Format(logTimeFormat) != got {
		t.Fatalf("expected millisecond time format %q, got %q (err=%v)", logTimeFormat, got, err)
	}
	if got, ok := entry["timeout"].(string); !ok || got != "10s" {
		t.Fatalf("expected timeout=\"10s\", got %T (%v)", entry["timeout"], entry["timeout"])
	}
	if got, ok := entry["code"].(float64); !ok || got != 200 {
		t.Fatalf("expected code=200, got %T (%v)", entry["code"], entry["code"])
	}
	if _, exists := entry["service"]; exists {
		t.Fatalf("expected service field to be omitted, got %v", entry["service"])
	}
}
