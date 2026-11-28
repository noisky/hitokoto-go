package server

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"hitokoto-go/internal/config"
	"hitokoto-go/internal/hitokoto"
)

//go:embed assets/index.html
var homeHTMLTemplate string

var parsedHomeTemplate = template.Must(template.New("home").Parse(homeHTMLTemplate))

// homePageData 首页模板渲染所需的配置与实时状态数据。
type homePageData struct {
	AppName             string
	AppVersion          string
	PrimaryRoute        string
	Routes              []string
	HealthPath          string
	StatusPath          string
	Status              hitokoto.Status
	BundleUpdatedAtText string
	LastCheckedAtText   string
	LastSyncedAtText    string
	NextSyncAtText      string
	ActiveSourceLabel   string
}

// handleHome 渲染内置的极简一言介绍、接口文档与数据状态首页。
func handleHome(cfg *config.Config, provider HitokotoProvider) gin.HandlerFunc {
	primaryRoute := "/v1"
	if len(cfg.Server.Routes) > 0 {
		primaryRoute = cfg.Server.Routes[0]
	}

	return func(c *gin.Context) {
		var st hitokoto.Status
		if provider != nil {
			st = provider.Status()
		}

		data := homePageData{
			AppName:             cfg.App.Name,
			AppVersion:          cfg.App.Version,
			PrimaryRoute:        primaryRoute,
			Routes:              cfg.Server.Routes,
			HealthPath:          config.DefaultHealthPath,
			StatusPath:          config.DefaultStatusPath,
			Status:              st,
			BundleUpdatedAtText: formatOptionalTime(st.BundleUpdatedAt),
			LastCheckedAtText:   formatOptionalTime(st.LastCheckedAt),
			LastSyncedAtText:    formatOptionalTime(st.LastSyncedAt),
			NextSyncAtText:      formatOptionalTime(st.NextSyncAt),
			ActiveSourceLabel:   formatSourceLabel(st.ActiveSource),
		}

		var buf bytes.Buffer
		if err := parsedHomeTemplate.Execute(&buf, data); err != nil {
			writeError(c, http.StatusInternalServerError, "failed to render home page")
			return
		}

		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
	}
}

// formatOptionalTime 将可选时间格式化为本地可读时间字符串。
func formatOptionalTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "暂无记录"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// formatSourceLabel 将脱敏的数据源标识转换为中文展示名称。
func formatSourceLabel(source string) string {
	switch source {
	case "primary":
		return "主源（CDN）"
	case "fallback":
		return "备用源（官方站）"
	case "local_cache":
		return "本地缓存"
	default:
		return "未同步"
	}
}
