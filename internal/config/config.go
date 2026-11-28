package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

const (
	// DefaultHealthPath 固定健康检查路径。
	DefaultHealthPath = "/healthz"
	// DefaultStatusPath 固定一言数据与同步状态路径。
	DefaultStatusPath = "/status"
	defaultConfigFile = "config.yaml"
)

// Config 应用全局强类型配置。
type Config struct {
	App        AppConfig      `mapstructure:"app"`
	Server     ServerConfig   `mapstructure:"server"`
	Log        LogConfig      `mapstructure:"log"`
	CORS       CORSConfig     `mapstructure:"cors"`
	Hitokoto   HitokotoConfig `mapstructure:"hitokoto"`
	Source     string         `mapstructure:"-"` // 配置来源：default | file
	ConfigFile string         `mapstructure:"-"` // 实际加载的外部配置文件路径
}

// AppConfig 应用基础信息配置。
type AppConfig struct {
	Name    string `mapstructure:"name"`
	Version string `mapstructure:"version"`
}

// ServerConfig HTTP 服务运行参数与路由配置。
type ServerConfig struct {
	Host              string        `mapstructure:"host"`
	Port              int           `mapstructure:"port"`
	Mode              string        `mapstructure:"mode"`
	Routes            []string      `mapstructure:"routes"`
	HomeEnabled       bool          `mapstructure:"home_enabled"`
	ReadHeaderTimeout time.Duration `mapstructure:"read_header_timeout"`
	ReadTimeout       time.Duration `mapstructure:"read_timeout"`
	WriteTimeout      time.Duration `mapstructure:"write_timeout"`
	IdleTimeout       time.Duration `mapstructure:"idle_timeout"`
	ShutdownTimeout   time.Duration `mapstructure:"shutdown_timeout"`
}

// Addr 返回服务监听地址。
func (s ServerConfig) Addr() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// LogConfig 日志级别、格式与轮转配置。
type LogConfig struct {
	Level      string `mapstructure:"level"`
	Format     string `mapstructure:"format"`
	AddSource  bool   `mapstructure:"add_source"`
	Output     string `mapstructure:"output"` // stdout | file | both
	FilePath   string `mapstructure:"file_path"`
	MaxSizeMB  int    `mapstructure:"max_size_mb"`
	MaxBackups int    `mapstructure:"max_backups"`
	MaxAgeDays int    `mapstructure:"max_age_days"`
	Compress   bool   `mapstructure:"compress"`
}

// CORSConfig 跨域资源共享策略配置。
type CORSConfig struct {
	AllowOrigins  []string `mapstructure:"allow_origins"`
	AllowMethods  []string `mapstructure:"allow_methods"`
	AllowHeaders  []string `mapstructure:"allow_headers"`
	ExposeHeaders []string `mapstructure:"expose_headers"`
	MaxAgeSeconds int      `mapstructure:"max_age_seconds"`
}

// HitokotoConfig 一言本地缓存与定时同步配置。
type HitokotoConfig struct {
	BaseURL            string        `mapstructure:"base_url"`
	FallbackURLs       []string      `mapstructure:"fallback_urls"`
	CacheDir           string        `mapstructure:"cache_dir"`
	SyncEnabled        bool          `mapstructure:"sync_enabled"`
	SyncTime           string        `mapstructure:"sync_time"`
	RequestTimeout     time.Duration `mapstructure:"request_timeout"`
	StartupSyncTimeout time.Duration `mapstructure:"startup_sync_timeout"`
	SyncConcurrency    int           `mapstructure:"sync_concurrency"`
}

// Default 返回开箱即用的内置默认配置。
func Default() *Config {
	return &Config{
		App: AppConfig{
			Name:    "hitokoto-go",
			Version: "1.0.0",
		},
		Server: ServerConfig{
			Host:              "0.0.0.0",
			Port:              8080,
			Mode:              "release",
			Routes:            []string{"/v1"},
			HomeEnabled:       true,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			ShutdownTimeout:   10 * time.Second,
		},
		Log: LogConfig{
			Level:      "info",
			Format:     "json",
			AddSource:  false,
			Output:     "stdout",
			FilePath:   "logs/app.log",
			MaxSizeMB:  100,
			MaxBackups: 7,
			MaxAgeDays: 30,
			Compress:   true,
		},
		CORS: CORSConfig{
			AllowOrigins:  []string{"*"},
			AllowMethods:  []string{"GET", "OPTIONS"},
			AllowHeaders:  []string{"Origin", "Content-Type", "Accept", "X-Request-ID"},
			ExposeHeaders: []string{"X-Request-ID", "X-Hitokoto-Version"},
			MaxAgeSeconds: 86400,
		},
		Hitokoto: HitokotoConfig{
			BaseURL:            "https://cdn.jsdelivr.net/gh/hitokoto-osc/sentences-bundle@latest",
			FallbackURLs:       []string{"https://sentences-bundle.hitokoto.cn"},
			CacheDir:           "./data/hitokoto",
			SyncEnabled:        true,
			SyncTime:           "03:00",
			RequestTimeout:     15 * time.Second,
			StartupSyncTimeout: 10 * time.Second,
			SyncConcurrency:    4,
		},
	}
}

// Load 加载配置，未提供配置文件时直接使用内置默认值并支持 APP_ 环境变量覆盖。
func Load(configPath string) (*Config, error) {
	def := Default()
	v := viper.New()
	applyDefaults(v, def)

	v.SetEnvPrefix("APP")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	configSource := "default"
	loadedFile := ""

	configPath = strings.TrimSpace(configPath)
	if configPath != "" {
		v.SetConfigFile(configPath)
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read config %s: %w", configPath, err)
		}
		configSource = "file"
		loadedFile = v.ConfigFileUsed()
	} else if _, err := os.Stat(defaultConfigFile); err == nil {
		v.SetConfigFile(defaultConfigFile)
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read %s: %w", defaultConfigFile, err)
		}
		configSource = "file"
		loadedFile = v.ConfigFileUsed()
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	cfg.Source = configSource
	cfg.ConfigFile = loadedFile

	// 支持通过逗号分隔的环境变量覆盖切片配置（如 APP_SERVER_ROUTES=/,/v1）
	applyCommaEnvSlice("APP_SERVER_ROUTES", &cfg.Server.Routes)
	applyCommaEnvSlice("APP_CORS_ALLOW_ORIGINS", &cfg.CORS.AllowOrigins)
	applyCommaEnvSlice("APP_HITOKOTO_FALLBACK_URLS", &cfg.Hitokoto.FallbackURLs)

	cfg.Server.Routes = normalizeRoutes(cfg.Server.Routes)

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}
	return &cfg, nil
}

// Validate 校验配置合法性并在启动阶段快速失败。
func (c *Config) Validate() error {
	if strings.TrimSpace(c.App.Name) == "" {
		return errors.New("app.name is required")
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port)
	}
	switch c.Server.Mode {
	case "debug", "release", "test":
	default:
		return fmt.Errorf("invalid server.mode %q (expected debug|release|test)", c.Server.Mode)
	}
	if len(c.Server.Routes) == 0 {
		return errors.New("server.routes must contain at least one route")
	}
	for _, r := range c.Server.Routes {
		if r == DefaultHealthPath {
			return fmt.Errorf("server.routes cannot conflict with reserved health path %q", DefaultHealthPath)
		}
		if r == DefaultStatusPath {
			return fmt.Errorf("server.routes cannot conflict with reserved status path %q", DefaultStatusPath)
		}
	}
	if c.Server.ShutdownTimeout <= 0 {
		return errors.New("server.shutdown_timeout must be positive")
	}
	switch strings.ToLower(c.Log.Level) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid log.level %q (expected debug|info|warn|error)", c.Log.Level)
	}
	switch strings.ToLower(c.Log.Format) {
	case "text", "json":
	default:
		return fmt.Errorf("invalid log.format %q (expected text|json)", c.Log.Format)
	}
	switch strings.ToLower(c.Log.Output) {
	case "stdout", "file", "both":
	default:
		return fmt.Errorf("invalid log.output %q (expected stdout|file|both)", c.Log.Output)
	}
	if strings.TrimSpace(c.Hitokoto.CacheDir) == "" {
		return errors.New("hitokoto.cache_dir is required")
	}
	if c.Hitokoto.SyncEnabled {
		if strings.TrimSpace(c.Hitokoto.BaseURL) == "" {
			return errors.New("hitokoto.base_url is required when sync_enabled is true")
		}
		if _, err := time.Parse("15:04", strings.TrimSpace(c.Hitokoto.SyncTime)); err != nil {
			return fmt.Errorf("invalid hitokoto.sync_time %q (expected 24-hour HH:MM, e.g. 03:00)", c.Hitokoto.SyncTime)
		}
		if c.Hitokoto.RequestTimeout <= 0 {
			return errors.New("hitokoto.request_timeout must be positive")
		}
		if c.Hitokoto.StartupSyncTimeout <= 0 {
			return errors.New("hitokoto.startup_sync_timeout must be positive")
		}
		if c.Hitokoto.SyncConcurrency <= 0 {
			return errors.New("hitokoto.sync_concurrency must be positive")
		}
	}
	return nil
}

// applyDefaults 将内置默认值显式注册到 Viper，确保无配置文件时环境变量也能生效。
func applyDefaults(v *viper.Viper, def *Config) {
	v.SetDefault("app.name", def.App.Name)
	v.SetDefault("app.version", def.App.Version)

	v.SetDefault("server.host", def.Server.Host)
	v.SetDefault("server.port", def.Server.Port)
	v.SetDefault("server.mode", def.Server.Mode)
	v.SetDefault("server.routes", def.Server.Routes)
	v.SetDefault("server.home_enabled", def.Server.HomeEnabled)
	v.SetDefault("server.read_header_timeout", def.Server.ReadHeaderTimeout)
	v.SetDefault("server.read_timeout", def.Server.ReadTimeout)
	v.SetDefault("server.write_timeout", def.Server.WriteTimeout)
	v.SetDefault("server.idle_timeout", def.Server.IdleTimeout)
	v.SetDefault("server.shutdown_timeout", def.Server.ShutdownTimeout)

	v.SetDefault("log.level", def.Log.Level)
	v.SetDefault("log.format", def.Log.Format)
	v.SetDefault("log.add_source", def.Log.AddSource)
	v.SetDefault("log.output", def.Log.Output)
	v.SetDefault("log.file_path", def.Log.FilePath)
	v.SetDefault("log.max_size_mb", def.Log.MaxSizeMB)
	v.SetDefault("log.max_backups", def.Log.MaxBackups)
	v.SetDefault("log.max_age_days", def.Log.MaxAgeDays)
	v.SetDefault("log.compress", def.Log.Compress)

	v.SetDefault("cors.allow_origins", def.CORS.AllowOrigins)
	v.SetDefault("cors.allow_methods", def.CORS.AllowMethods)
	v.SetDefault("cors.allow_headers", def.CORS.AllowHeaders)
	v.SetDefault("cors.expose_headers", def.CORS.ExposeHeaders)
	v.SetDefault("cors.max_age_seconds", def.CORS.MaxAgeSeconds)

	v.SetDefault("hitokoto.base_url", def.Hitokoto.BaseURL)
	v.SetDefault("hitokoto.fallback_urls", def.Hitokoto.FallbackURLs)
	v.SetDefault("hitokoto.cache_dir", def.Hitokoto.CacheDir)
	v.SetDefault("hitokoto.sync_enabled", def.Hitokoto.SyncEnabled)
	v.SetDefault("hitokoto.sync_time", def.Hitokoto.SyncTime)
	v.SetDefault("hitokoto.request_timeout", def.Hitokoto.RequestTimeout)
	v.SetDefault("hitokoto.startup_sync_timeout", def.Hitokoto.StartupSyncTimeout)
	v.SetDefault("hitokoto.sync_concurrency", def.Hitokoto.SyncConcurrency)
}

// applyCommaEnvSlice 读取逗号分隔的环境变量覆盖字符串切片字段。
func applyCommaEnvSlice(envKey string, target *[]string) {
	raw, ok := os.LookupEnv(envKey)
	if !ok {
		return
	}
	parts := strings.Split(raw, ",")
	res := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			res = append(res, trimmed)
		}
	}
	*target = res
}

// normalizeRoutes 规范化路由路径（补齐前导斜杠、去除尾部多余斜杠并去重）。
func normalizeRoutes(routes []string) []string {
	seen := make(map[string]struct{}, len(routes))
	result := make([]string, 0, len(routes))
	for _, raw := range routes {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if len(p) > 1 {
			p = strings.TrimRight(p, "/")
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		result = append(result, p)
	}
	return result
}
