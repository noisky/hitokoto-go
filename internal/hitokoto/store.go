package hitokoto

import (
	"math/rand/v2"
	"sort"
	"strings"
	"sync/atomic"
)

const fastProbeAttempts = 16

// Store 基于原子指针的无锁内存快照存储。
type Store struct {
	snap atomic.Pointer[Snapshot]
}

// NewStore 创建内存快照存储并初始化默认快照。
func NewStore(initial *Snapshot) *Store {
	s := &Store{}
	if initial == nil {
		initial = fallbackSnapshot()
	}
	s.snap.Store(initial)
	return s
}

// Load 读取当前只读内存快照。
func (s *Store) Load() *Snapshot {
	return s.snap.Load()
}

// Swap 使用新快照原子替换当前内存缓存。
func (s *Store) Swap(next *Snapshot) {
	if next == nil {
		return
	}
	s.snap.Store(next)
}

// Status 返回当前内存快照的状态摘要。
func (s *Store) Status() Status {
	snap := s.snap.Load()
	if snap == nil {
		return Status{}
	}

	keys := make([]string, 0, len(snap.ByCategory))
	for k := range snap.ByCategory {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	stats := make([]CategoryStat, 0, len(keys))
	for _, k := range keys {
		name := snap.CategoryNames[k]
		if name == "" {
			name = k
		}
		stats = append(stats, CategoryStat{
			Key:   k,
			Name:  name,
			Count: len(snap.ByCategory[k]),
		})
	}

	return Status{
		Version:         snap.Version,
		Sentences:       len(snap.All),
		Categories:      len(snap.ByCategory),
		IsFallback:      snap.IsFallback,
		BundleUpdatedAt: unixTimestampToTime(snap.UpdatedAt),
		CategoryStats:   stats,
	}
}

// Random 按分类与长度条件等概率随机返回一条句子及当前版本号。
func (s *Store) Random(q Query) (Sentence, string, error) {
	snap := s.snap.Load()
	if snap == nil || len(snap.All) == 0 {
		return Sentence{}, "", ErrNoSentenceMatched
	}

	pools, total := selectPools(snap, q.Categories)
	if total == 0 {
		return Sentence{}, snap.Version, ErrNoSentenceMatched
	}

	if q.MinLength <= 0 && q.MaxLength <= 0 {
		return pickAt(pools, rand.IntN(total)), snap.Version, nil
	}

	for range fastProbeAttempts {
		candidate := pickAt(pools, rand.IntN(total))
		if matchesLength(candidate, q.MinLength, q.MaxLength) {
			return candidate, snap.Version, nil
		}
	}

	var chosen Sentence
	matched := 0
	for _, pool := range pools {
		for _, item := range pool {
			if !matchesLength(item, q.MinLength, q.MaxLength) {
				continue
			}
			matched++
			if rand.IntN(matched) == 0 {
				chosen = item
			}
		}
	}
	if matched == 0 {
		return Sentence{}, snap.Version, ErrNoSentenceMatched
	}
	return chosen, snap.Version, nil
}

// selectPools 根据请求的分类集合筛选候选句子切片并汇总总数。
func selectPools(snap *Snapshot, categories []string) ([][]Sentence, int) {
	if len(categories) == 0 {
		return [][]Sentence{snap.All}, len(snap.All)
	}

	seen := make(map[string]struct{}, len(categories))
	pools := make([][]Sentence, 0, len(categories))
	total := 0

	for _, raw := range categories {
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		if list := snap.ByCategory[key]; len(list) > 0 {
			pools = append(pools, list)
			total += len(list)
		}
	}

	if total == 0 {
		return [][]Sentence{snap.All}, len(snap.All)
	}
	return pools, total
}

// pickAt 根据全局下标在多分类切片池中定位对应句子。
func pickAt(pools [][]Sentence, idx int) Sentence {
	for _, pool := range pools {
		if idx < len(pool) {
			return pool[idx]
		}
		idx -= len(pool)
	}
	lastPool := pools[len(pools)-1]
	return lastPool[len(lastPool)-1]
}

// matchesLength 判断句子长度是否满足最小与最大长度约束。
func matchesLength(s Sentence, minLen, maxLen int) bool {
	if minLen > 0 && s.Length < minLen {
		return false
	}
	if maxLen > 0 && s.Length > maxLen {
		return false
	}
	return true
}
