package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/natefinch/lumberjack.v2"
	"hitokoto-go/internal/config"
)

// contextKey 日志上下文键类型。
type contextKey string

const requestIDKey contextKey = "request_id"

// WithRequestID 将请求 ID 写入上下文。
func WithRequestID(ctx context.Context, reqID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestIDKey, reqID)
}

// RequestIDFromContext 从上下文读取请求 ID。
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

// ContextHandler 自动从上下文注入请求 ID 的日志处理器。
type ContextHandler struct {
	next slog.Handler
}

// NewContextHandler 创建支持上下文透传的日志处理器。
func NewContextHandler(next slog.Handler) *ContextHandler {
	return &ContextHandler{next: next}
}

// Enabled 判断指定日志级别是否启用。
func (h *ContextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle 处理日志记录并自动附加请求 ID。
func (h *ContextHandler) Handle(ctx context.Context, r slog.Record) error {
	if reqID := RequestIDFromContext(ctx); reqID != "" {
		hasReqID := false
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "request_id" {
				hasReqID = true
				return false
			}
			return true
		})
		if !hasReqID {
			r = r.Clone()
			r.AddAttrs(slog.String("request_id", reqID))
		}
	}
	return h.next.Handle(ctx, r)
}

// WithAttrs 返回附带固定属性的新处理器。
func (h *ContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &ContextHandler{next: h.next.WithAttrs(attrs)}
}

// WithGroup 返回附带分组名的新处理器。
func (h *ContextHandler) WithGroup(name string) slog.Handler {
	return &ContextHandler{next: h.next.WithGroup(name)}
}

// NewLogger 初始化结构化日志器并返回关闭函数。
func NewLogger(cfg config.LogConfig) (*slog.Logger, func() error, error) {
	writer, cleanup, err := buildLogWriter(cfg)
	if err != nil {
		return nil, nil, err
	}

	opts := &slog.HandlerOptions{
		Level:       parseLogLevel(cfg.Level),
		AddSource:   cfg.AddSource,
		ReplaceAttr: formatLogAttr,
	}

	var baseHandler slog.Handler
	if strings.EqualFold(cfg.Format, "json") {
		baseHandler = slog.NewJSONHandler(writer, opts)
	} else {
		baseHandler = slog.NewTextHandler(writer, opts)
	}

	log := slog.New(NewContextHandler(baseHandler))
	slog.SetDefault(log)
	return log, cleanup, nil
}

// buildLogWriter 根据配置构建日志输出目标与关闭函数。
func buildLogWriter(cfg config.LogConfig) (io.Writer, func() error, error) {
	noopClose := func() error { return nil }
	output := strings.ToLower(cfg.Output)

	if output == "stdout" || output == "" {
		return os.Stdout, noopClose, nil
	}

	if strings.TrimSpace(cfg.FilePath) == "" {
		return nil, nil, fmt.Errorf("log.file_path is required when log.output is %q", cfg.Output)
	}
	if dir := filepath.Dir(cfg.FilePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, fmt.Errorf("create log dir %s: %w", dir, err)
		}
	}

	rotator := &lumberjack.Logger{
		Filename:   cfg.FilePath,
		MaxSize:    cfg.MaxSizeMB,
		MaxBackups: cfg.MaxBackups,
		MaxAge:     cfg.MaxAgeDays,
		Compress:   cfg.Compress,
	}

	if output == "both" {
		return io.MultiWriter(os.Stdout, rotator), rotator.Close, nil
	}
	return rotator, rotator.Close, nil
}

// parseLogLevel 将字符串解析为对应的日志级别。
func parseLogLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

const logTimeFormat = "2006-01-02T15:04:05.000Z07:00"

// formatLogAttr 将日志中的时间与时间间隔属性格式化为可读字符串。
func formatLogAttr(_ []string, a slog.Attr) slog.Attr {
	switch a.Value.Kind() {
	case slog.KindTime:
		return slog.String(a.Key, a.Value.Time().Format(logTimeFormat))
	case slog.KindDuration:
		return slog.String(a.Key, a.Value.Duration().String())
	default:
		return a
	}
}
