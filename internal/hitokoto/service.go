package hitokoto

import (
	"context"
	"log/slog"

	"hitokoto-go/internal/config"
)

// Service 一言服务统一门面。
type Service struct {
	store  *Store
	syncer *Syncer
	stats  *StatsTracker
	cancel context.CancelFunc
}

// NewService 根据配置装配一言缓存、统计与同步服务。
func NewService(cfg config.HitokotoConfig, log *slog.Logger) *Service {
	store := NewStore(nil)
	disk := NewDiskCache(cfg.CacheDir)
	client := NewClient(cfg.BaseURL, cfg.FallbackURLs, cfg.RequestTimeout)
	syncer := NewSyncer(
		store,
		disk,
		client,
		log,
		cfg.SyncEnabled,
		cfg.SyncTime,
		cfg.StartupSyncTimeout,
		cfg.SyncConcurrency,
	)
	stats := NewStatsTracker(cfg.CacheDir, log)

	return &Service{
		store:  store,
		syncer: syncer,
		stats:  stats,
	}
}

// Start 初始化本地缓存、恢复调用统计并启动后台同步与定时刷盘协程。
func (s *Service) Start(parentCtx context.Context) {
	ctx, cancel := context.WithCancel(parentCtx)
	s.cancel = cancel
	if s.stats != nil {
		s.stats.Start(ctx)
	}
	s.syncer.Start(ctx)
}

// Stop 取消后台协程、落盘最新调用统计并等待安全退出。
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.syncer.Wait()
	if s.stats != nil {
		s.stats.Stop()
	}
}

// RecordCall 记录一次一言接口调用。
func (s *Service) RecordCall() {
	if s.stats != nil {
		s.stats.Record()
	}
}

// Random 根据查询条件随机获取一条一言句子与当前缓存版本号。
func (s *Service) Random(q Query) (Sentence, string, error) {
	return s.store.Random(q)
}

// Status 返回当前缓存快照的版本、规模、同步状态及调用统计信息。
func (s *Service) Status() Status {
	st := s.store.Status()
	if s.syncer != nil {
		s.syncer.FillStatus(&st)
	}
	if s.stats != nil {
		st.Stats = s.stats.Snapshot()
	}
	return st
}

// SyncOnce 立即执行一次版本检查与增量同步。
func (s *Service) SyncOnce(ctx context.Context) (bool, error) {
	return s.syncer.SyncOnce(ctx)
}
