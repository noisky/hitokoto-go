package server

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"hitokoto-go/internal/config"
)

// NewEngine 构建并配置 Gin 引擎、中间件、健康检查与可配置一言路由。
func NewEngine(cfg *config.Config, log *slog.Logger, provider HitokotoProvider) *gin.Engine {
	gin.SetMode(cfg.Server.Mode)

	r := gin.New()
	r.HandleMethodNotAllowed = true

	// 中间件顺序：RequestID -> AccessLog -> Recovery -> CORS
	r.Use(
		requestIDMiddleware(),
		accessLogMiddleware(log),
		recoveryMiddleware(log),
		corsMiddleware(cfg.CORS),
	)

	r.NoRoute(func(c *gin.Context) {
		writeError(c, http.StatusNotFound, "route not found")
	})
	r.NoMethod(func(c *gin.Context) {
		writeError(c, http.StatusMethodNotAllowed, "method not allowed")
	})

	// 固定保留路径：健康检查与一言数据状态接口
	r.GET(config.DefaultHealthPath, handleHealthz(cfg.App, provider))
	r.GET(config.DefaultStatusPath, handleStatus(cfg.App, provider))

	// 按配置动态挂载一言接口路径（支持单个或多个路径，例如 "/" 与 "/v1"）
	hitokotoHandler := handleHitokoto(provider)
	for _, route := range cfg.Server.Routes {
		r.GET(route, hitokotoHandler)
	}

	// 根路径未被 API 占用且启用首页开关时，挂载内置首页
	if cfg.Server.HomeEnabled {
		if slices.Contains(cfg.Server.Routes, "/") {
			if log != nil {
				log.Info("home page skipped because root path is occupied by api route")
			}
		} else {
			r.GET("/", handleHome(cfg, provider))
		}
	}

	return r
}

// handleHealthz 返回服务存活与就绪状态。
func handleHealthz(appCfg config.AppConfig, provider HitokotoProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		if provider == nil {
			writeError(c, http.StatusServiceUnavailable, "hitokoto service not initialized")
			return
		}

		st := provider.Status()
		if st.Sentences <= 0 {
			writeError(c, http.StatusServiceUnavailable, "hitokoto cache empty")
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"status":     "up",
			"service":    appCfg.Name,
			"version":    appCfg.Version,
			"time":       time.Now().Format(time.RFC3339),
			"request_id": RequestIDFromContext(c.Request.Context()),
		})
	}
}

// handleStatus 返回一言本地词库缓存与定时同步的实时状态。
func handleStatus(appCfg config.AppConfig, provider HitokotoProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		if provider == nil {
			writeError(c, http.StatusServiceUnavailable, "hitokoto service not initialized")
			return
		}

		st := provider.Status()
		if st.Sentences <= 0 {
			writeError(c, http.StatusServiceUnavailable, "hitokoto cache empty")
			return
		}

		syncPayload := gin.H{
			"enabled":       st.SyncEnabled,
			"sync_time":     st.SyncTime,
			"active_source": st.ActiveSource,
		}
		if st.LastCheckedAt != nil {
			syncPayload["last_checked_at"] = st.LastCheckedAt.Format(time.RFC3339)
		}
		if st.LastSyncedAt != nil {
			syncPayload["last_synced_at"] = st.LastSyncedAt.Format(time.RFC3339)
		}
		if st.NextSyncAt != nil {
			syncPayload["next_sync_at"] = st.NextSyncAt.Format(time.RFC3339)
		}
		if st.LastSyncError != "" {
			syncPayload["last_error"] = st.LastSyncError
		}

		payload := gin.H{
			"service":        appCfg.Name,
			"version":        appCfg.Version,
			"bundle_version": st.Version,
			"sentences":      st.Sentences,
			"categories":     st.Categories,
			"fallback":       st.IsFallback,
			"category_stats": st.CategoryStats,
			"sync":           syncPayload,
			"stats":          st.Stats,
			"time":           time.Now().Format(time.RFC3339),
			"request_id":     RequestIDFromContext(c.Request.Context()),
		}
		if st.BundleUpdatedAt != nil {
			payload["bundle_updated_at"] = st.BundleUpdatedAt.Format(time.RFC3339)
		}

		c.JSON(http.StatusOK, payload)
	}
}
