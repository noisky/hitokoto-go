package hitokoto

import (
	"errors"
	"testing"
)

// newTestSnapshot 构建测试用内存快照。
func newTestSnapshot(version string, items []Sentence) *Snapshot {
	byCat := make(map[string][]Sentence)
	for _, s := range items {
		byCat[s.Type] = append(byCat[s.Type], s)
	}
	return &Snapshot{
		Version:     version,
		VersionHash: "hash-" + version,
		All:         items,
		ByCategory:  byCat,
	}
}

// TestStoreRandomFilterAndFallback 验证分类筛选、长度约束、蓄水池抽样与无效分类回退。
func TestStoreRandomFilterAndFallback(t *testing.T) {
	items := []Sentence{
		{ID: 1, UUID: "u1", Hitokoto: "短句", Type: "a", Length: 2},
		{ID: 2, UUID: "u2", Hitokoto: "动画长句测试内容", Type: "a", Length: 8},
		{ID: 3, UUID: "u3", Hitokoto: "漫画句子内容", Type: "b", Length: 6},
		{ID: 4, UUID: "u4", Hitokoto: "这是一句非常长非常长非常长非常长非常长非常长的文学测试句子", Type: "d", Length: 29},
	}
	store := NewStore(newTestSnapshot("1.0.0", items))

	for range 30 {
		s, ver, err := store.Random(Query{Categories: []string{"a"}, MinLength: 5, MaxLength: 10})
		if err != nil {
			t.Fatalf("Random failed: %v", err)
		}
		if ver != "1.0.0" || s.ID != 2 {
			t.Fatalf("unexpected result: ver=%q sentence=%+v", ver, s)
		}
	}

	for range 30 {
		s, _, err := store.Random(Query{Categories: []string{"a", "b"}, MinLength: 0, MaxLength: 30})
		if err != nil {
			t.Fatalf("Random multi-category failed: %v", err)
		}
		if s.Type != "a" && s.Type != "b" {
			t.Fatalf("expected type a or b, got %q", s.Type)
		}
	}

	s, _, err := store.Random(Query{Categories: []string{"unknown"}, MinLength: 25, MaxLength: 30})
	if err != nil {
		t.Fatalf("expected fallback to all categories, got error: %v", err)
	}
	if s.ID != 4 {
		t.Fatalf("expected sentence ID 4, got %d", s.ID)
	}

	_, _, err = store.Random(Query{Categories: []string{"a"}, MinLength: 20, MaxLength: 30})
	if !errors.Is(err, ErrNoSentenceMatched) {
		t.Fatalf("expected ErrNoSentenceMatched, got %v", err)
	}

	// 验证 Swap 切换新快照后立即生效
	store.Swap(newTestSnapshot("2.0.0", []Sentence{{ID: 99, Hitokoto: "新快照", Type: "a", Length: 3}}))
	if got, ver, err := store.Random(Query{MaxLength: 30}); err != nil || ver != "2.0.0" || got.ID != 99 {
		t.Fatalf("expected swapped snapshot 2.0.0, got ver=%q sentence=%+v err=%v", ver, got, err)
	}
}
