package hitokoto

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestStatsTrackerRecordPersistAndRollover 验证调用计数、跨天清理、持久化恢复与坏文件容错。
func TestStatsTrackerRecordPersistAndRollover(t *testing.T) {
	dir := t.TempDir()
	loc := time.Local
	cur := time.Date(2025, 11, 20, 10, 0, 0, 0, loc)

	tracker := NewStatsTracker(dir, newDiscardLogger())
	tracker.nowFunc = func() time.Time { return cur }
	tracker.flushInterval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	tracker.Start(ctx)

	// 超过 365 天前的记录（后续应从 daily 淘汰，但保留在 total 中）
	tracker.Record()
	tracker.Record()

	// 100 天前记录 2 次（在 365 天保留期内，应持久化保留在 daily 中）
	cur = time.Date(2026, 8, 21, 12, 0, 0, 0, loc)
	tracker.Record()
	tracker.Record()

	// 前一天记录 3 次
	cur = time.Date(2026, 11, 28, 23, 50, 0, 0, loc)
	tracker.Record()
	tracker.Record()
	tracker.Record()

	// 当天记录 1 次
	cur = time.Date(2026, 11, 29, 2, 15, 0, 0, loc)
	tracker.Record()

	snap := tracker.Snapshot()
	if snap.Total != 8 || snap.Today != 1 {
		t.Fatalf("unexpected snapshot counts: total=%d today=%d", snap.Total, snap.Today)
	}
	if len(snap.Last30Days) != 30 {
		t.Fatalf("expected 30 daily buckets, got %d", len(snap.Last30Days))
	}
	if snap.Last30Days[0].Date != "2026-10-31" || snap.Last30Days[28].Date != "2026-11-28" || snap.Last30Days[28].Count != 3 || snap.Last30Days[29].Date != "2026-11-29" || snap.Last30Days[29].Count != 1 {
		t.Fatalf("unexpected 30-day buckets: first=%+v prev=%+v last=%+v", snap.Last30Days[0], snap.Last30Days[28], snap.Last30Days[29])
	}

	cancel()
	tracker.Stop()

	// 重启后从 stats.json 恢复数据，确认 100 天前明细保留而超过 365 天的已清理
	reloaded := NewStatsTracker(dir, newDiscardLogger())
	reloaded.nowFunc = func() time.Time { return cur }
	ctx2, cancel2 := context.WithCancel(context.Background())
	reloaded.Start(ctx2)
	cancel2()
	reloaded.Stop()

	snap2 := reloaded.Snapshot()
	if snap2.Total != 8 || snap2.Today != 1 || snap2.Last30Days[28].Count != 3 {
		t.Fatalf("expected persisted stats restored, got %+v", snap2)
	}
	if reloaded.daily["2026-08-21"] != 2 {
		t.Fatalf("expected 100-day-old record retained in daily, got %d", reloaded.daily["2026-08-21"])
	}
	if _, exists := reloaded.daily["2025-11-20"]; exists {
		t.Fatal("expected record older than 365 days to be pruned")
	}

	// 写入损坏的 stats.json 应安全降级而不崩溃
	if err := os.WriteFile(filepath.Join(dir, statsFileName), []byte("{corrupted"), 0o644); err != nil {
		t.Fatalf("write corrupted stats: %v", err)
	}
	fresh := NewStatsTracker(dir, newDiscardLogger())
	fresh.nowFunc = func() time.Time { return cur }
	ctx3, cancel3 := context.WithCancel(context.Background())
	fresh.Start(ctx3)
	cancel3()
	fresh.Stop()
	if s := fresh.Snapshot(); s.Total != 0 || s.Today != 0 {
		t.Fatalf("expected zero stats after corrupted file, got %+v", s)
	}
}
