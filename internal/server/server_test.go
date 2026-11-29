package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
	"hitokoto-go/internal/config"
	"hitokoto-go/internal/hitokoto"
)

// stubProvider 测试用一言数据提供者。
type stubProvider struct {
	sentence hitokoto.Sentence
	version  string
	status   hitokoto.Status
	err      error
	lastQ    hitokoto.Query
	calls    int
}

// Random 记录查询参数并返回预设的一言结果。
func (s *stubProvider) Random(q hitokoto.Query) (hitokoto.Sentence, string, error) {
	s.lastQ = q
	return s.sentence, s.version, s.err
}

// Status 返回预设的缓存状态摘要。
func (s *stubProvider) Status() hitokoto.Status {
	return s.status
}

// RecordCall 记录一言接口调用次数。
func (s *stubProvider) RecordCall() {
	s.calls++
}

// newTestServer 构建带自定义路由与日志缓冲的测试引擎。
func newTestServer(t *testing.T, routes []string, provider HitokotoProvider) (*gin.Engine, *bytes.Buffer) {
	t.Helper()

	var logBuf bytes.Buffer
	log := slog.New(NewContextHandler(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))

	cfg := config.Default()
	cfg.Server.Mode = "test"
	if len(routes) > 0 {
		cfg.Server.Routes = routes
	}
	return NewEngine(cfg, log, provider), &logBuf
}

// TestHealthzAndStatusEndpoints 验证 /healthz 精简探针、/status 词库状态与请求 ID 透传。
func TestHealthzAndStatusEndpoints(t *testing.T) {
	now := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	okProvider := &stubProvider{
		status: hitokoto.Status{
			Version:         "1.0.500",
			Sentences:       4200,
			Categories:      12,
			IsFallback:      false,
			BundleUpdatedAt: &now,
			SyncEnabled:     true,
			SyncTime:        "03:00",
			LastCheckedAt:   &now,
			LastSyncedAt:    &now,
			NextSyncAt:      &now,
			ActiveSource:    "primary",
			Stats: hitokoto.CallStats{
				Total: 128,
				Today: 12,
				Last30Days: []hitokoto.DailyCallStat{
					{Date: "2026-11-28", Count: 20},
					{Date: "2026-11-29", Count: 12},
				},
			},
		},
	}
	engine, logBuf := newTestServer(t, nil, okProvider)

	// 1. /healthz 仅返回精简服务存活信息
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(RequestIDHeader, "req-health-001")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get(RequestIDHeader); got != "req-health-001" {
		t.Fatalf("expected X-Request-ID=req-health-001, got %q", got)
	}

	var healthBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &healthBody); err != nil {
		t.Fatalf("unmarshal healthz: %v", err)
	}
	if healthBody["status"] != "up" || healthBody["request_id"] != "req-health-001" {
		t.Fatalf("unexpected healthz payload: %+v", healthBody)
	}
	if _, hasSync := healthBody["sync"]; hasSync {
		t.Fatalf("healthz should not contain sync details: %+v", healthBody)
	}
	if _, hasBundle := healthBody["bundle_version"]; hasBundle {
		t.Fatalf("healthz should not contain bundle_version: %+v", healthBody)
	}
	if !strings.Contains(logBuf.String(), `"request_id":"req-health-001"`) {
		t.Errorf("expected request_id in log output, got: %s", logBuf.String())
	}

	// 2. /status 返回完整的一言词库与同步状态，且监控探针不计入调用统计
	statusReq := httptest.NewRequest(http.MethodGet, "/status", nil)
	statusReq.Header.Set(RequestIDHeader, "req-status-001")
	wStatus := httptest.NewRecorder()
	engine.ServeHTTP(wStatus, statusReq)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("expected 200 for /status, got %d body=%s", wStatus.Code, wStatus.Body.String())
	}
	var statusBody map[string]any
	if err := json.Unmarshal(wStatus.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if statusBody["bundle_version"] != "1.0.500" || statusBody["request_id"] != "req-status-001" {
		t.Fatalf("unexpected status payload: %+v", statusBody)
	}
	if _, ok := statusBody["sync"].(map[string]any); !ok {
		t.Fatalf("expected sync object in /status, got %+v", statusBody)
	}
	if _, ok := statusBody["bundle_updated_at"].(string); !ok {
		t.Fatalf("expected bundle_updated_at in /status, got %+v", statusBody)
	}
	if _, ok := statusBody["stats"].(map[string]any); !ok {
		t.Fatalf("expected stats object in /status, got %+v", statusBody)
	}
	if okProvider.calls != 0 {
		t.Fatalf("expected 0 api calls from /healthz and /status, got %d", okProvider.calls)
	}

	// 3. 缓存为空时 /healthz 与 /status 均返回 503
	emptyEngine, _ := newTestServer(t, nil, &stubProvider{status: hitokoto.Status{}})
	for _, path := range []string{"/healthz", "/status"} {
		w503 := httptest.NewRecorder()
		emptyEngine.ServeHTTP(w503, httptest.NewRequest(http.MethodGet, path, nil))
		if w503.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 for %s when cache empty, got %d", path, w503.Code)
		}
	}
}

// TestConfigurableRoutesAndOfficialFormats 验证路由配置化与官方文档格式、编码输出。
func TestConfigurableRoutesAndOfficialFormats(t *testing.T) {
	author := "J.K.罗琳"
	provider := &stubProvider{
		version: "1.0.500",
		status:  hitokoto.Status{Version: "1.0.500", Sentences: 1, Categories: 1},
		sentence: hitokoto.Sentence{
			ID:         8763,
			UUID:       "ea6df56b-f24f-4de0-9cd8-24c86a38c9d3",
			Hitokoto:   "这两个过早的品尝了人世沧桑的孩子一见如故。",
			Type:       "h",
			From:       "神奇动物在哪里",
			FromWho:    &author,
			Creator:    "Akino",
			CreatorUID: 12209,
			Reviewer:   1,
			CommitFrom: "web",
			CreatedAt:  "1651298447",
			Length:     21,
		},
	}

	// 同时配置根路径 "/" 与 "/v1"
	engine, _ := newTestServer(t, []string{"/", "/v1"}, provider)

	// 1. 根路径 "/" JSON 输出
	wRoot := httptest.NewRecorder()
	engine.ServeHTTP(wRoot, httptest.NewRequest(http.MethodGet, "/?c=a&c=h&min_length=5&max_length=25", nil))
	if wRoot.Code != http.StatusOK {
		t.Fatalf("expected 200 for /, got %d body=%s", wRoot.Code, wRoot.Body.String())
	}
	if wRoot.Header().Get(hitokotoVersionHeader) != "1.0.500" || wRoot.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected headers: %+v", wRoot.Header())
	}
	var got hitokoto.Sentence
	if err := json.Unmarshal(wRoot.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if got.ID != 8763 || got.FromWho == nil || *got.FromWho != "J.K.罗琳" {
		t.Fatalf("unexpected json body: %+v", got)
	}
	if len(provider.lastQ.Categories) != 2 || provider.lastQ.MinLength != 5 || provider.lastQ.MaxLength != 25 {
		t.Fatalf("unexpected parsed query: %+v", provider.lastQ)
	}

	// 2. /v1 JSONP callback
	wJSONP := httptest.NewRecorder()
	engine.ServeHTTP(wJSONP, httptest.NewRequest(http.MethodGet, "/v1?encode=json&callback=window.onHitokoto", nil))
	if wJSONP.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wJSONP.Code)
	}
	if body := wJSONP.Body.String(); !strings.HasPrefix(body, "window.onHitokoto({") || !strings.HasSuffix(body, "});") {
		t.Fatalf("unexpected jsonp body: %s", body)
	}

	// 3. 纯文本 + GBK 编码
	wGBK := httptest.NewRecorder()
	engine.ServeHTTP(wGBK, httptest.NewRequest(http.MethodGet, "/v1?encode=text&charset=gbk", nil))
	if wGBK.Code != http.StatusOK || wGBK.Header().Get("Content-Type") != "text/plain; charset=gbk" {
		t.Fatalf("unexpected gbk response: code=%d ct=%q", wGBK.Code, wGBK.Header().Get("Content-Type"))
	}
	decoded, _, err := transform.Bytes(simplifiedchinese.GBK.NewDecoder(), wGBK.Body.Bytes())
	if err != nil || string(decoded) != provider.sentence.Hitokoto {
		t.Fatalf("gbk decode mismatch: got=%q err=%v", string(decoded), err)
	}

	// 4. JS 嵌入脚本
	wJS := httptest.NewRecorder()
	engine.ServeHTTP(wJS, httptest.NewRequest(http.MethodGet, `/v1?encode=js&select=%23box`, nil))
	if wJS.Code != http.StatusOK || !strings.Contains(wJS.Body.String(), `document.querySelector("#box")`) {
		t.Fatalf("unexpected js response: code=%d body=%s", wJS.Code, wJS.Body.String())
	}
}

// TestValidationErrorsAndPanicRecovery 验证非法参数、404 与 Panic 恢复。
func TestValidationErrorsAndPanicRecovery(t *testing.T) {
	provider := &stubProvider{
		status: hitokoto.Status{Version: "1.0.0", Sentences: 1},
		err:    hitokoto.ErrNoSentenceMatched,
	}
	engine, _ := newTestServer(t, []string{"/v1"}, provider)
	engine.GET("/panic-test", func(c *gin.Context) {
		panic("boom")
	})

	badURLs := []string{
		"/v1?encode=xml",
		"/v1?charset=latin1",
		"/v1?callback=alert(1)",
		"/v1?min_length=-1",
		"/v1?max_length=0",
		"/v1?min_length=20&max_length=10",
		"/v1?encode=js&select=" + strings.Repeat("a", 130),
	}
	for _, u := range badURLs {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("url %q: expected 400, got %d", u, w.Code)
		}
	}

	w404 := httptest.NewRecorder()
	engine.ServeHTTP(w404, httptest.NewRequest(http.MethodGet, "/v1", nil))
	if w404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when no sentence matched, got %d", w404.Code)
	}

	wPanic := httptest.NewRecorder()
	engine.ServeHTTP(wPanic, httptest.NewRequest(http.MethodGet, "/panic-test", nil))
	if wPanic.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 panic recovery, got %d body=%s", wPanic.Code, wPanic.Body.String())
	}
}

// TestHomePageRenderingAndRouteAvoidance 验证内置首页渲染、关闭开关及根路径 API 避让行为。
func TestHomePageRenderingAndRouteAvoidance(t *testing.T) {
	now := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	newProvider := func() *stubProvider {
		return &stubProvider{
			sentence: hitokoto.Sentence{ID: 1, UUID: "u1", Hitokoto: "测试一言", Type: "a", Length: 4},
			status: hitokoto.Status{
				Version:         "1.0.1390",
				Sentences:       4500,
				Categories:      12,
				BundleUpdatedAt: &now,
				CategoryStats: []hitokoto.CategoryStat{
					{Key: "a", Name: "动画", Count: 600},
				},
				SyncEnabled:   true,
				SyncTime:      "03:00",
				LastCheckedAt: &now,
				LastSyncedAt:  &now,
				NextSyncAt:    &now,
				ActiveSource:  "primary",
				Stats: hitokoto.CallStats{
					Total: 128,
					Today: 12,
				},
			},
		}
	}

	t.Run("render_default_home", func(t *testing.T) {
		provider := newProvider()
		engine, _ := newTestServer(t, nil, provider)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for home page, got %d body=%s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("expected text/html content-type, got %q", ct)
		}
		body := w.Body.String()
		for _, want := range []string{"1.0.1390", "/v1", "动画"} {
			if !strings.Contains(body, want) {
				t.Errorf("expected home page to contain %q", want)
			}
		}
		if provider.calls != 0 {
			t.Fatalf("expected 0 api calls from /, got %d", provider.calls)
		}

		// 请求一言接口 /v1 会触发 RecordCall
		wAPI := httptest.NewRecorder()
		engine.ServeHTTP(wAPI, httptest.NewRequest(http.MethodGet, "/v1", nil))
		if wAPI.Code != http.StatusOK || provider.calls != 1 {
			t.Fatalf("expected /v1 to record 1 call, code=%d calls=%d", wAPI.Code, provider.calls)
		}
	})

	t.Run("disabled_returns_404", func(t *testing.T) {
		cfg := config.Default()
		cfg.Server.Mode = "test"
		cfg.Server.HomeEnabled = false
		disabledEngine := NewEngine(cfg, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), newProvider())

		w := httptest.NewRecorder()
		disabledEngine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("expected 404 when home_enabled=false, got %d", w.Code)
		}
	})

	t.Run("root_route_avoids_home", func(t *testing.T) {
		apiProvider := newProvider()
		engine, _ := newTestServer(t, []string{"/"}, apiProvider)

		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for root api route, got %d body=%s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("expected application/json when / is occupied by api, got %q", ct)
		}
		if apiProvider.calls != 1 {
			t.Fatalf("expected 1 api call from root api route, got %d", apiProvider.calls)
		}
	})
}
