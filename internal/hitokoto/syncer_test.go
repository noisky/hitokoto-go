package hitokoto

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// mockBundleServer 模拟官方 sentences-bundle HTTP 服务。
type mockBundleServer struct {
	mu            sync.RWMutex
	versionJSON   string
	categories    string
	files         map[string]string
	failAll       bool
	failCategoryA bool
	sentenceHits  atomic.Int32
}

// ServeHTTP 返回模拟的句子包静态文件。
func (m *mockBundleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.failAll {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>502 Bad Gateway</html>"))
		return
	}

	switch r.URL.Path {
	case "/version.json":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(m.versionJSON))
	case "/categories.json":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(m.categories))
	default:
		m.sentenceHits.Add(1)
		if m.failCategoryA && r.URL.Path == "/sentences/a.json" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>upstream error</html>"))
			return
		}
		if body, ok := m.files[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}
}

// inMemoryTransport 基于内存分发的测试用 HTTP RoundTripper。
type inMemoryTransport struct {
	routes map[string]http.Handler
}

// RoundTrip 按请求主机名将请求路由到对应的内存处理器。
func (t *inMemoryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	h, ok := t.routes[req.URL.Host]
	if !ok {
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusNotFound)
		return rec.Result(), nil
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// newDiscardLogger 创建丢弃输出的测试日志器。
func newDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestSyncerLifecycleAndProtection 验证冷启动同步、同版本跳过、版本升级及坏响应防覆盖。
func TestSyncerLifecycleAndProtection(t *testing.T) {
	mock := &mockBundleServer{
		versionJSON: `{"bundle_version":"1.0.0","updated_at":1700000000,"sentences":[{"key":"a","path":"./sentences/a.json"}]}`,
		categories:  `[{"key":"a","name":"动画"}]`,
		files: map[string]string{
			"/sentences/a.json": `[{"id":10,"uuid":"u10","hitokoto":"初始句子","type":"a","from":"测试","from_who":null,"creator":"bot","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"1","length":4}]`,
		},
	}

	cacheDir := t.TempDir()
	store := NewStore(nil)
	disk := NewDiskCache(cacheDir)
	client := NewClient("https://primary.bundle.test", nil, 5*time.Second)
	client.httpClient.Transport = &inMemoryTransport{
		routes: map[string]http.Handler{"primary.bundle.test": mock},
	}
	syncer := NewSyncer(store, disk, client, newDiscardLogger(), true, "03:00", 5*time.Second, 2)

	updated, err := syncer.SyncOnce(context.Background())
	if err != nil || !updated {
		t.Fatalf("initial sync failed: updated=%v err=%v", updated, err)
	}
	if store.Load().Version != "1.0.0" || store.Load().IsFallback {
		t.Fatalf("unexpected store snapshot after initial sync: %+v", store.Load())
	}
	stAfterInit := store.Status()
	syncer.FillStatus(&stAfterInit)
	if !stAfterInit.SyncEnabled || stAfterInit.SyncTime != "03:00" || stAfterInit.ActiveSource != "primary" || stAfterInit.LastSyncedAt == nil || stAfterInit.NextSyncAt == nil {
		t.Fatalf("unexpected sync status after initial sync: %+v", stAfterInit)
	}
	if stAfterInit.BundleUpdatedAt == nil || len(stAfterInit.CategoryStats) != 1 || stAfterInit.CategoryStats[0].Name != "动画" {
		t.Fatalf("unexpected bundle/category status: %+v", stAfterInit)
	}
	hitsAfterFirst := mock.sentenceHits.Load()

	updated, err = syncer.SyncOnce(context.Background())
	if err != nil || updated {
		t.Fatalf("expected skip when version unchanged: updated=%v err=%v", updated, err)
	}
	if mock.sentenceHits.Load() != hitsAfterFirst {
		t.Fatalf("expected no sentence file downloads when unchanged, got %d -> %d", hitsAfterFirst, mock.sentenceHits.Load())
	}

	mock.mu.Lock()
	mock.versionJSON = `{"bundle_version":"2.0.0","updated_at":1700000500,"sentences":[{"key":"a","path":"./sentences/a.json"}]}`
	mock.failCategoryA = true
	mock.mu.Unlock()

	if _, err := syncer.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected sync error when category file returns 502")
	}
	stAfterFail := store.Status()
	syncer.FillStatus(&stAfterFail)
	if stAfterFail.LastSyncError == "" {
		t.Fatal("expected last_sync_error recorded after failed sync")
	}
	if store.Load().Version != "1.0.0" {
		t.Fatalf("expected old L1 version 1.0.0 preserved, got %q", store.Load().Version)
	}

	mock.mu.Lock()
	mock.failCategoryA = false
	mock.files["/sentences/a.json"] = `[{"id":20,"uuid":"u20","hitokoto":"新版句子","type":"a","from":"测试2","from_who":null,"creator":"bot","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"2","length":4}]`
	mock.mu.Unlock()

	updated, err = syncer.SyncOnce(context.Background())
	if err != nil || !updated {
		t.Fatalf("upgrade sync failed: updated=%v err=%v", updated, err)
	}
	if store.Load().Version != "2.0.0" || store.Load().All[0].ID != 20 {
		t.Fatalf("expected upgraded snapshot 2.0.0, got %+v", store.Load())
	}

	if reloaded, _, err := disk.Load(); err != nil || reloaded.Version != "2.0.0" {
		t.Fatalf("expected disk cache persisted as 2.0.0, got snap=%+v err=%v", reloaded, err)
	}
}

// TestSyncerFallbackSourceAndColdRetry 验证主源故障切换备用源及冷启动退避重试闭环。
func TestSyncerFallbackSourceAndColdRetry(t *testing.T) {
	primaryMock := &mockBundleServer{failAll: true}
	backupMock := &mockBundleServer{
		failAll:     true,
		versionJSON: `{"bundle_version":"3.0.0","updated_at":1700001000,"sentences":[{"key":"d","path":"./sentences/d.json"}]}`,
		categories:  `[{"key":"d","name":"文学"}]`,
		files: map[string]string{
			"/sentences/d.json": `[{"id":30,"uuid":"u30","hitokoto":"重试恢复句子","type":"d","from":"文学","from_who":null,"creator":"bot","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"3","length":6}]`,
		},
	}

	store := NewStore(nil)
	disk := NewDiskCache(t.TempDir())
	client := NewClient("https://primary.bundle.test", []string{"https://backup.bundle.test"}, 2*time.Second)
	client.httpClient.Transport = &inMemoryTransport{
		routes: map[string]http.Handler{
			"primary.bundle.test": primaryMock,
			"backup.bundle.test":  backupMock,
		},
	}
	syncer := NewSyncer(store, disk, client, newDiscardLogger(), true, "03:00", 2*time.Second, 2)
	syncer.backoffSchedule = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}

	ctx, cancel := context.WithCancel(context.Background())
	syncer.Start(ctx)

	if !store.Load().IsFallback {
		t.Fatal("expected fallback snapshot when both sources fail at startup")
	}

	backupMock.mu.Lock()
	backupMock.failAll = false
	backupMock.mu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !store.Load().IsFallback && store.Load().Version == "3.0.0" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cancel()
	syncer.Wait()

	if store.Load().Version != "3.0.0" || store.Load().IsFallback {
		t.Fatalf("expected syncer to recover via fallback source, got version=%q fallback=%v",
			store.Load().Version, store.Load().IsFallback)
	}
}

// TestSyncerDisabledSkipsScheduledSync 验证关闭定时同步开关时仅加载本地缓存且不触发定时请求。
func TestSyncerDisabledSkipsScheduledSync(t *testing.T) {
	cacheDir := t.TempDir()
	disk := NewDiskCache(cacheDir)
	payload := &BundlePayload{
		VersionRaw:    []byte(`{"bundle_version":"1.0.0","updated_at":1700000000,"sentences":[{"key":"a","path":"./sentences/a.json"}]}`),
		CategoriesRaw: []byte(`[{"key":"a","name":"动画"}]`),
		SentenceFiles: map[string][]byte{
			"a": []byte(`[{"id":1,"uuid":"u1","hitokoto":"离线缓存句子","type":"a","from":"本地","from_who":null,"creator":"bot","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"1","length":6}]`),
		},
	}
	if err := disk.Save(payload); err != nil {
		t.Fatalf("seed disk cache: %v", err)
	}

	var remoteHits atomic.Int32
	mock := &mockBundleServer{
		versionJSON: `{"bundle_version":"2.0.0","updated_at":1700000900,"sentences":[{"key":"a","path":"./sentences/a.json"}]}`,
	}
	client := NewClient("https://primary.bundle.test", nil, 2*time.Second)
	client.httpClient.Transport = &inMemoryTransport{
		routes: map[string]http.Handler{
			"primary.bundle.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteHits.Add(1)
				mock.ServeHTTP(w, r)
			}),
		},
	}

	store := NewStore(nil)
	syncer := NewSyncer(store, disk, client, newDiscardLogger(), false, "03:00", 2*time.Second, 2)

	ctx, cancel := context.WithCancel(context.Background())
	syncer.Start(ctx)
	cancel()
	syncer.Wait()

	if remoteHits.Load() != 0 {
		t.Fatalf("expected zero remote hits when sync disabled with local cache, got %d", remoteHits.Load())
	}
	if store.Load().Version != "1.0.0" || store.Load().All[0].Hitokoto != "离线缓存句子" {
		t.Fatalf("expected local cached snapshot 1.0.0, got %+v", store.Load())
	}
}

// TestDailySyncTimeCalculation 验证每日凌晨 3 点与自定义时刻的下次及上次调度时间计算。
func TestDailySyncTimeCalculation(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)

	// 凌晨 01:06：下次应为当天 03:00，上次应为昨天 03:00
	before := time.Date(2026, 11, 29, 1, 6, 0, 0, loc)
	if got := nextScheduledSyncTime(before, 3, 0); !got.Equal(time.Date(2026, 11, 29, 3, 0, 0, 0, loc)) {
		t.Fatalf("expected today 03:00, got %v", got)
	}
	if got := lastScheduledSyncTime(before, 3, 0); !got.Equal(time.Date(2026, 11, 28, 3, 0, 0, 0, loc)) {
		t.Fatalf("expected yesterday 03:00, got %v", got)
	}

	// 上午 08:30：下次应为明天 03:00，上次应为今天 03:00
	after := time.Date(2026, 11, 29, 8, 30, 0, 0, loc)
	if got := nextScheduledSyncTime(after, 3, 0); !got.Equal(time.Date(2026, 11, 30, 3, 0, 0, 0, loc)) {
		t.Fatalf("expected tomorrow 03:00, got %v", got)
	}
	if got := lastScheduledSyncTime(after, 3, 0); !got.Equal(time.Date(2026, 11, 29, 3, 0, 0, 0, loc)) {
		t.Fatalf("expected today 03:00, got %v", got)
	}

	// 刚好 03:00:00：下次应推进到明天 03:00，避免同一秒重复触发
	exact := time.Date(2026, 11, 29, 3, 0, 0, 0, loc)
	if got := nextScheduledSyncTime(exact, 3, 0); !got.Equal(time.Date(2026, 11, 30, 3, 0, 0, 0, loc)) {
		t.Fatalf("expected tomorrow 03:00 on exact match, got %v", got)
	}

	if got := formatSeconds(2395 * time.Millisecond); got != "2.395s" {
		t.Fatalf("expected formatSeconds=2.395s, got %q", got)
	}
}

// TestFormatWaitDuration 验证等待时长按秒、分、时、天自适应格式化。
func TestFormatWaitDuration(t *testing.T) {
	cases := []struct {
		name string
		d    time.Duration
		want string
	}{
		{name: "zero", d: 0, want: "0s"},
		{name: "negative", d: -5 * time.Second, want: "0s"},
		{name: "sub_millisecond", d: 100 * time.Microsecond, want: "0s"},
		{name: "250ms", d: 250 * time.Millisecond, want: "0.25s"},
		{name: "500ms", d: 500 * time.Millisecond, want: "0.5s"},
		{name: "round_to_1s", d: 999600 * time.Microsecond, want: "1s"},
		{name: "45_4s", d: 45*time.Second + 400*time.Millisecond, want: "45s"},
		{name: "59_6s_to_1m", d: 59*time.Second + 600*time.Millisecond, want: "1m"},
		{name: "1777_826s", d: 1777*time.Second + 826*time.Millisecond, want: "29m38s"},
		{name: "hours_minutes_seconds", d: 2*time.Hour + 5*time.Minute + 3*time.Second, want: "2h5m3s"},
		{name: "exact_1d", d: 24 * time.Hour, want: "1d"},
		{name: "round_to_1d", d: 23*time.Hour + 59*time.Minute + 59*time.Second + 600*time.Millisecond, want: "1d"},
		{name: "day_hour_min_sec", d: 26*time.Hour + 3*time.Minute + 4*time.Second, want: "1d2h3m4s"},
		{name: "day_and_sec", d: 48*time.Hour + 5*time.Second, want: "2d5s"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatWaitDuration(tc.d); got != tc.want {
				t.Fatalf("formatWaitDuration(%v) = %q, want %q", tc.d, got, tc.want)
			}
		})
	}
}
