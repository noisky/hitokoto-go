package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"hitokoto-go/internal/config"
	"hitokoto-go/internal/hitokoto"
	"hitokoto-go/internal/server"
)

// main 解析命令行参数并启动服务。
func main() {
	var configPath string
	flag.StringVar(&configPath, "config", "", "optional path to YAML config file (uses built-in defaults if omitted)")
	flag.Parse()

	if err := run(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "server exited with error: %v\n", err)
		os.Exit(1)
	}
}

// run 初始化配置与缓存服务、启动 HTTP 服务并处理优雅停机。
func run(configPath string) error {
	// 1. 加载配置（内置默认值 -> 可选 YAML 文件 -> APP_ 环境变量覆盖）
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// 2. 初始化结构化链路日志
	log, closeLog, err := server.NewLogger(cfg.Log, cfg.App)
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}
	defer func() {
		_ = closeLog()
	}()

	configAttrs := []any{
		slog.String("config_source", cfg.Source),
	}
	if cfg.ConfigFile != "" {
		configAttrs = append(configAttrs, slog.String("config_file", cfg.ConfigFile))
	}
	configAttrs = append(configAttrs,
		slog.String("addr", cfg.Server.Addr()),
		slog.String("mode", cfg.Server.Mode),
		slog.Any("routes", cfg.Server.Routes),
		slog.String("cache_dir", cfg.Hitokoto.CacheDir),
		slog.Bool("sync_enabled", cfg.Hitokoto.SyncEnabled),
		slog.String("sync_time", cfg.Hitokoto.SyncTime),
	)
	log.Info("configuration loaded", configAttrs...)

	// 3. 监听系统中断信号，供后台同步协程与 HTTP 服务统一执行优雅停机
	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 4. 启动一言两级本地缓存与每日定时同步任务
	hitokotoSvc := hitokoto.NewService(cfg.Hitokoto, log)
	hitokotoSvc.Start(sigCtx)
	defer hitokotoSvc.Stop()

	// 5. 装配 HTTP 服务并显式配置超时参数
	engine := server.NewEngine(cfg, log, hitokotoSvc)
	srv := &http.Server{
		Addr:              cfg.Server.Addr(),
		Handler:           engine,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		MaxHeaderBytes:    1 << 20, // 1MB
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", slog.String("addr", srv.Addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// 6. 等待异常或优雅停机信号
	select {
	case err := <-errCh:
		log.Error("http server failed", slog.String("error", err.Error()))
		return err
	case <-sigCtx.Done():
		log.Info("shutdown signal received, draining in-flight requests",
			slog.Duration("timeout", cfg.Server.ShutdownTimeout),
		)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", slog.String("error", err.Error()))
		return fmt.Errorf("http server shutdown: %w", err)
	}

	log.Info("http server stopped cleanly")
	return nil
}
