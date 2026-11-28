package hitokoto

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	coldStartBackoffSchedule = []time.Duration{
		30 * time.Second,
		1 * time.Minute,
		5 * time.Minute,
		30 * time.Minute,
	}
	errSyncAlreadyRunning = errors.New("hitokoto sync already in progress")
)

// Syncer 负责句子包冷启动恢复与每日定点后台同步。
type Syncer struct {
	store              *Store
	disk               *DiskCache
	client             *Client
	log                *slog.Logger
	syncEnabled        bool
	syncTime           string
	syncHour           int
	syncMinute         int
	startupSyncTimeout time.Duration
	concurrency        int
	backoffSchedule    []time.Duration
	nowFunc            func() time.Time

	syncMu sync.Mutex
	wg     sync.WaitGroup

	metaMu        sync.RWMutex
	lastCheckedAt time.Time
	lastSyncedAt  time.Time
	activeSource  string
	lastSyncError string
}

// NewSyncer 创建句子包同步器实例。
func NewSyncer(
	store *Store,
	disk *DiskCache,
	client *Client,
	log *slog.Logger,
	syncEnabled bool,
	syncTime string,
	startupSyncTimeout time.Duration,
	concurrency int,
) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	hour, minute, normalized := parseDailySyncTime(syncTime)
	if startupSyncTimeout <= 0 {
		startupSyncTimeout = 10 * time.Second
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	return &Syncer{
		store:              store,
		disk:               disk,
		client:             client,
		log:                log,
		syncEnabled:        syncEnabled,
		syncTime:           normalized,
		syncHour:           hour,
		syncMinute:         minute,
		startupSyncTimeout: startupSyncTimeout,
		concurrency:        concurrency,
		backoffSchedule:    coldStartBackoffSchedule,
		nowFunc:            time.Now,
	}
}

// Start 加载本地缓存并在启用开关时启动每日定点同步协程。
func (s *Syncer) Start(ctx context.Context) {
	needImmediateSync := false

	snap, modTime, err := s.disk.Load()
	if err == nil {
		s.store.Swap(snap)
		s.recordDiskLoad(modTime)
		s.log.Info("hitokoto loaded from local disk cache",
			slog.String("version", snap.Version),
			slog.Int("sentences", len(snap.All)),
			slog.Int("categories", len(snap.ByCategory)),
			slog.Time("cached_at", modTime),
		)
		if s.syncEnabled && modTime.Before(lastScheduledSyncTime(s.nowFunc(), s.syncHour, s.syncMinute)) {
			needImmediateSync = true
		}
	} else {
		s.log.Warn("hitokoto local disk cache unavailable, attempting initial sync",
			slog.String("reason", err.Error()),
		)
		initCtx, cancel := context.WithTimeout(ctx, s.startupSyncTimeout)
		_, syncErr := s.SyncOnce(initCtx)
		cancel()
		if syncErr != nil {
			s.log.Warn("hitokoto initial sync failed, serving fallback",
				slog.String("error", syncErr.Error()),
			)
		}
	}

	if !s.syncEnabled {
		s.log.Info("hitokoto scheduled daily sync is disabled")
		return
	}

	s.wg.Add(1)
	go s.runLoop(ctx, needImmediateSync)
}

// Wait 阻塞等待后台同步协程完全退出。
func (s *Syncer) Wait() {
	s.wg.Wait()
}

// FillStatus 将同步调度配置与最近一次同步元信息填充到状态摘要中。
func (s *Syncer) FillStatus(st *Status) {
	if st == nil {
		return
	}
	st.SyncEnabled = s.syncEnabled
	if s.syncEnabled {
		st.SyncTime = s.syncTime
		nextAt := nextScheduledSyncTime(s.nowFunc(), s.syncHour, s.syncMinute)
		st.NextSyncAt = &nextAt
	}

	s.metaMu.RLock()
	defer s.metaMu.RUnlock()

	if !s.lastCheckedAt.IsZero() {
		t := s.lastCheckedAt
		st.LastCheckedAt = &t
	}
	if !s.lastSyncedAt.IsZero() {
		t := s.lastSyncedAt
		st.LastSyncedAt = &t
	}
	st.ActiveSource = s.activeSource
	st.LastSyncError = s.lastSyncError
}

// recordDiskLoad 记录启动阶段从本地磁盘缓存恢复的时间与来源。
func (s *Syncer) recordDiskLoad(modTime time.Time) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if !modTime.IsZero() {
		s.lastSyncedAt = modTime
	}
	if s.activeSource == "" {
		s.activeSource = "local_cache"
	}
}

// recordSyncChecked 记录远端版本检查完成且无需更新的状态。
func (s *Syncer) recordSyncChecked(sourceLabel string) {
	now := s.nowFunc()
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	s.lastCheckedAt = now
	if sourceLabel != "" {
		s.activeSource = sourceLabel
	}
	s.lastSyncError = ""
}

// recordSyncSuccess 记录远端版本同步成功的时间与来源。
func (s *Syncer) recordSyncSuccess(sourceLabel string) {
	now := s.nowFunc()
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	s.lastCheckedAt = now
	s.lastSyncedAt = now
	if sourceLabel != "" {
		s.activeSource = sourceLabel
	}
	s.lastSyncError = ""
}

// recordSyncFailure 记录远端同步检查失败的时间与错误摘要。
func (s *Syncer) recordSyncFailure(err error) {
	now := s.nowFunc()
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	s.lastCheckedAt = now
	if err != nil {
		s.lastSyncError = err.Error()
	}
}

// runLoop 执行冷启动失败退避重试与每日定时同步循环。
func (s *Syncer) runLoop(ctx context.Context, syncNow bool) {
	defer s.wg.Done()

	if syncNow {
		if _, err := s.SyncOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("hitokoto startup refresh failed", slog.String("error", err.Error()))
		}
	}

	retryIdx := 0
	for s.store.Load().IsFallback {
		waitDur := s.backoffSchedule[retryIdx]
		if retryIdx < len(s.backoffSchedule)-1 {
			retryIdx++
		}
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if _, err := s.SyncOnce(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			s.log.Warn("hitokoto fallback retry sync failed",
				slog.String("error", err.Error()),
				slog.String("next_retry_after", s.backoffSchedule[retryIdx].String()),
			)
		}
	}

	for {
		now := s.nowFunc()
		nextAt := nextScheduledSyncTime(now, s.syncHour, s.syncMinute)
		waitDur := nextAt.Sub(now)
		s.log.Info("hitokoto next daily sync scheduled",
			slog.String("sync_time", s.syncTime),
			slog.Time("next_run_at", nextAt),
			slog.String("wait", formatWaitDuration(waitDur)),
		)

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if _, err := s.SyncOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.log.Warn("hitokoto scheduled sync failed", slog.String("error", err.Error()))
			}
		}
	}
}

// SyncOnce 检测远端句子包版本并在变更时原子更新本地缓存与内存快照。
func (s *Syncer) SyncOnce(ctx context.Context) (bool, error) {
	if !s.syncMu.TryLock() {
		return false, errSyncAlreadyRunning
	}
	defer s.syncMu.Unlock()

	startAt := time.Now()
	current := s.store.Load()
	localVersion := "none"
	if current != nil && current.Version != "" {
		localVersion = current.Version
	}

	s.log.Info("hitokoto checking remote bundle version",
		slog.String("local_version", localVersion),
	)

	versionRaw, activeSource, err := s.client.FetchVersion(ctx)
	if err != nil {
		s.recordSyncFailure(err)
		return false, fmt.Errorf("fetch version.json: %w", err)
	}

	manifest, versionHash, err := parseVersionManifest(versionRaw)
	if err != nil {
		s.recordSyncFailure(err)
		return false, err
	}
	remoteVersion := manifest.displayVersion(versionHash)

	if current != nil && !current.IsFallback && current.VersionHash == versionHash {
		s.recordSyncChecked(s.client.SourceLabel(activeSource))
		s.log.Info("hitokoto bundle is already up to date, skip sync",
			slog.Bool("need_sync", false),
			slog.String("local_version", current.Version),
			slog.String("remote_version", remoteVersion),
			slog.String("source", activeSource),
			slog.String("cost", formatSeconds(time.Since(startAt))),
		)
		return false, nil
	}

	categoriesRaw, catErr := s.client.FetchFile(ctx, activeSource, categoriesFileName)
	if catErr != nil && len(manifest.Sentences) == 0 {
		s.recordSyncFailure(catErr)
		return false, fmt.Errorf("fetch categories.json: %w", catErr)
	}

	targets, err := extractCategoryTargets(manifest, categoriesRaw)
	if err != nil {
		s.recordSyncFailure(err)
		return false, err
	}

	filePaths := make([]string, 0, len(targets))
	for _, target := range targets {
		filePaths = append(filePaths, target.Path)
	}

	s.log.Info("hitokoto bundle update detected, starting sync",
		slog.Bool("need_sync", true),
		slog.String("local_version", localVersion),
		slog.String("remote_version", remoteVersion),
		slog.String("source", activeSource),
		slog.Int("total_files", len(targets)),
		slog.Any("files", filePaths),
	)

	downloadStart := time.Now()
	rawFiles, byCat, err := s.fetchAllCategories(ctx, activeSource, targets)
	if err != nil {
		s.recordSyncFailure(err)
		return false, err
	}
	downloadCost := time.Since(downloadStart)

	snap, err := buildSnapshot(manifest, versionHash, byCat)
	if err != nil {
		s.recordSyncFailure(err)
		return false, err
	}
	applyCategoryNames(snap, targets)

	payload := &BundlePayload{
		VersionRaw:    versionRaw,
		VersionHash:   versionHash,
		Manifest:      manifest,
		CategoriesRaw: categoriesRaw,
		SentenceFiles: rawFiles,
		Snapshot:      snap,
	}

	saveStart := time.Now()
	if err := s.disk.Save(payload); err != nil {
		s.recordSyncFailure(err)
		return false, fmt.Errorf("save local disk cache: %w", err)
	}
	saveCost := time.Since(saveStart)

	s.store.Swap(snap)
	s.recordSyncSuccess(s.client.SourceLabel(activeSource))
	s.log.Info("hitokoto bundle synced successfully",
		slog.String("previous_version", localVersion),
		slog.String("version", snap.Version),
		slog.String("source", activeSource),
		slog.Int("total_files", len(targets)),
		slog.Int("sentences", len(snap.All)),
		slog.Int("categories", len(snap.ByCategory)),
		slog.String("download_cost", formatSeconds(downloadCost)),
		slog.String("save_cost", formatSeconds(saveCost)),
		slog.String("cost", formatSeconds(time.Since(startAt))),
	)
	return true, nil
}

// fetchAllCategories 按受控并发度从同一可用源拉取并校验全部分类句子文件。
func (s *Syncer) fetchAllCategories(
	ctx context.Context,
	sourceURL string,
	targets []SentenceFileMeta,
) (map[string][]byte, map[string][]Sentence, error) {
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		key   string
		raw   []byte
		items []Sentence
		err   error
	}

	total := len(targets)
	var completed atomic.Int32
	sem := make(chan struct{}, s.concurrency)
	resCh := make(chan result, total)

	var wg sync.WaitGroup
	for _, target := range targets {
		wg.Add(1)
		go func(t SentenceFileMeta) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-fetchCtx.Done():
				resCh <- result{key: t.Key, err: fetchCtx.Err()}
				return
			}
			defer func() { <-sem }()

			fileStart := time.Now()
			raw, err := s.client.FetchFile(fetchCtx, sourceURL, t.Path)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					s.log.Warn("hitokoto file sync failed",
						slog.String("category", t.Key),
						slog.String("file", t.Path),
						slog.String("cost", formatSeconds(time.Since(fileStart))),
						slog.String("error", err.Error()),
					)
				}
				cancel()
				resCh <- result{key: t.Key, err: fmt.Errorf("fetch category %s: %w", t.Key, err)}
				return
			}
			items, err := parseSentencesJSON(t.Key, raw)
			if err != nil {
				s.log.Warn("hitokoto file parse failed",
					slog.String("category", t.Key),
					slog.String("file", t.Path),
					slog.String("cost", formatSeconds(time.Since(fileStart))),
					slog.String("error", err.Error()),
				)
				cancel()
				resCh <- result{key: t.Key, err: err}
				return
			}

			done := completed.Add(1)
			s.log.Info("hitokoto file synced",
				slog.String("progress", fmt.Sprintf("%d/%d", done, total)),
				slog.String("category", t.Key),
				slog.String("file", t.Path),
				slog.Int("sentences", len(items)),
				slog.Int("bytes", len(raw)),
				slog.String("cost", formatSeconds(time.Since(fileStart))),
			)
			resCh <- result{key: t.Key, raw: raw, items: items}
		}(target)
	}

	wg.Wait()
	close(resCh)

	rawFiles := make(map[string][]byte, total)
	byCat := make(map[string][]Sentence, total)
	for res := range resCh {
		if res.err != nil {
			return nil, nil, res.err
		}
		rawFiles[res.key] = res.raw
		byCat[res.key] = res.items
	}
	return rawFiles, byCat, nil
}

// formatSeconds 将时长格式化为带秒单位的可读字符串。
func formatSeconds(d time.Duration) string {
	return fmt.Sprintf("%.3fs", d.Seconds())
}

// formatWaitDuration 将等待时长按天、时、分、秒自适应格式化为可读字符串。
func formatWaitDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d.Round(time.Millisecond) < time.Second {
		sec := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", d.Seconds()), "0"), ".")
		if sec == "" {
			return "0s"
		}
		return sec + "s"
	}

	totalSec := int64(d.Round(time.Second) / time.Second)
	days := totalSec / 86400
	hours := (totalSec % 86400) / 3600
	minutes := (totalSec % 3600) / 60
	seconds := totalSec % 60

	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%dd", days)
	}
	if hours > 0 {
		fmt.Fprintf(&b, "%dh", hours)
	}
	if minutes > 0 {
		fmt.Fprintf(&b, "%dm", minutes)
	}
	if seconds > 0 {
		fmt.Fprintf(&b, "%ds", seconds)
	}
	return b.String()
}

// parseDailySyncTime 解析 HH:MM 格式的每日同步时间，解析失败时回退默认凌晨 03:00。
func parseDailySyncTime(raw string) (hour, minute int, normalized string) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := time.Parse("15:04", trimmed)
	if err != nil {
		return 3, 0, "03:00"
	}
	return parsed.Hour(), parsed.Minute(), parsed.Format("15:04")
}

// nextScheduledSyncTime 计算相对于当前时刻的下一次每日定点同步时间。
func nextScheduledSyncTime(now time.Time, hour, minute int) time.Time {
	today := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if today.After(now) {
		return today
	}
	return today.AddDate(0, 0, 1)
}

// lastScheduledSyncTime 计算相对于当前时刻最近一次已经过去的每日定点同步时间。
func lastScheduledSyncTime(now time.Time, hour, minute int) time.Time {
	today := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !today.After(now) {
		return today
	}
	return today.AddDate(0, 0, -1)
}
