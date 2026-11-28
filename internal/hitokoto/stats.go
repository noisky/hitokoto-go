package hitokoto

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	statsFileName         = "stats.json"
	statsRetainDays       = 365
	statsWindowDays       = 30
	defaultStatsFlushTick = time.Minute
)

// DailyCallStat 单日一言接口调用统计。
type DailyCallStat struct {
	Date  string `json:"date"`
	Count uint64 `json:"count"`
}

// CallStats 一言接口调用统计摘要。
type CallStats struct {
	Total      uint64          `json:"total"`
	Today      uint64          `json:"today"`
	Last30Days []DailyCallStat `json:"last_30_days"`
}

// statsDiskPayload 本地持久化存储的统计文件结构。
type statsDiskPayload struct {
	Total     uint64            `json:"total"`
	Daily     map[string]uint64 `json:"daily"`
	UpdatedAt string            `json:"updated_at"`
}

// StatsTracker 负责一言接口调用量的内存计数与异步原子落盘。
type StatsTracker struct {
	filePath      string
	flushInterval time.Duration
	nowFunc       func() time.Time
	log           *slog.Logger

	mu    sync.RWMutex
	total uint64
	daily map[string]uint64
	dirty bool

	wg sync.WaitGroup
}

// NewStatsTracker 创建绑定本地缓存目录的接口调用统计器。
func NewStatsTracker(cacheDir string, log *slog.Logger) *StatsTracker {
	if log == nil {
		log = slog.Default()
	}
	var filePath string
	if cacheDir != "" {
		filePath = filepath.Join(cacheDir, statsFileName)
	}
	return &StatsTracker{
		filePath:      filePath,
		flushInterval: defaultStatsFlushTick,
		nowFunc:       time.Now,
		log:           log,
		daily:         make(map[string]uint64, statsRetainDays),
	}
}

// Start 从本地磁盘恢复历史统计并启动后台定期刷盘协程。
func (t *StatsTracker) Start(ctx context.Context) {
	t.load()
	if t.filePath == "" {
		return
	}

	t.wg.Add(1)
	go t.runFlushLoop(ctx)
}

// Stop 等待后台刷盘协程退出并将最新未落盘计数持久化到磁盘。
func (t *StatsTracker) Stop() {
	t.wg.Wait()
	if err := t.Flush(); err != nil {
		t.log.Warn("hitokoto stats final flush failed", slog.String("error", err.Error()))
	}
}

// Record 记录一次一言接口调用。
func (t *StatsTracker) Record() {
	now := t.nowFunc().Local()
	today := now.Format("2006-01-02")

	t.mu.Lock()
	t.total++
	t.daily[today]++
	t.dirty = true
	t.pruneLocked(now)
	t.mu.Unlock()
}

// Snapshot 返回累计、今日及连续近 30 天的调用统计摘要。
func (t *StatsTracker) Snapshot() CallStats {
	now := t.nowFunc().Local()
	today := now.Format("2006-01-02")

	t.mu.RLock()
	total := t.total
	todayCount := t.daily[today]
	days := make([]DailyCallStat, statsWindowDays)
	for i := range statsWindowDays {
		d := now.AddDate(0, 0, -(statsWindowDays - 1 - i)).Format("2006-01-02")
		days[i] = DailyCallStat{
			Date:  d,
			Count: t.daily[d],
		}
	}
	t.mu.RUnlock()

	return CallStats{
		Total:      total,
		Today:      todayCount,
		Last30Days: days,
	}
}

// Flush 在统计数据有变更时原子写入本地 JSON 文件。
func (t *StatsTracker) Flush() error {
	if t.filePath == "" {
		return nil
	}

	now := t.nowFunc().Local()
	t.mu.Lock()
	if !t.dirty {
		t.mu.Unlock()
		return nil
	}
	t.pruneLocked(now)
	payload := statsDiskPayload{
		Total:     t.total,
		Daily:     make(map[string]uint64, len(t.daily)),
		UpdatedAt: now.Format(time.RFC3339),
	}
	for k, v := range t.daily {
		payload.Daily[k] = v
	}
	t.dirty = false
	t.mu.Unlock()

	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.markDirty()
		return err
	}
	if err := writeFileAtomic(t.filePath, raw); err != nil {
		t.markDirty()
		return err
	}
	return nil
}

// load 从本地磁盘加载历史调用统计，文件不存在或损坏时安全降级。
func (t *StatsTracker) load() {
	if t.filePath == "" {
		return
	}
	raw, err := os.ReadFile(t.filePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.log.Warn("hitokoto stats load failed", slog.String("error", err.Error()))
		}
		return
	}

	var payload statsDiskPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.log.Warn("hitokoto stats file corrupted, starting fresh", slog.String("error", err.Error()))
		return
	}

	now := t.nowFunc().Local()
	t.mu.Lock()
	t.total = payload.Total
	t.daily = make(map[string]uint64, statsRetainDays)
	for k, v := range payload.Daily {
		t.daily[k] = v
	}
	t.pruneLocked(now)
	t.dirty = false
	t.mu.Unlock()
}

// runFlushLoop 定期检查并将变动的统计数据刷盘。
func (t *StatsTracker) runFlushLoop(ctx context.Context) {
	defer t.wg.Done()
	interval := t.flushInterval
	if interval <= 0 {
		interval = defaultStatsFlushTick
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := t.Flush(); err != nil {
				t.log.Warn("hitokoto stats periodic flush failed", slog.String("error", err.Error()))
			}
		}
	}
}

// pruneLocked 仅保留最近 365 天的按日统计键，防止持久化文件无限增长。
func (t *StatsTracker) pruneLocked(now time.Time) {
	if len(t.daily) == 0 {
		return
	}
	cutoff := now.AddDate(0, 0, -(statsRetainDays - 1)).Format("2006-01-02")
	for d := range t.daily {
		if d < cutoff {
			delete(t.daily, d)
		}
	}
}

// markDirty 在落盘失败时重新标记脏状态，等待下次重试刷盘。
func (t *StatsTracker) markDirty() {
	t.mu.Lock()
	t.dirty = true
	t.mu.Unlock()
}
