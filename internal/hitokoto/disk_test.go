package hitokoto

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDiskCacheSaveLoadAndCleanup 验证原子写盘、重载还原及陈旧分类文件清理。
func TestDiskCacheSaveLoadAndCleanup(t *testing.T) {
	dir := t.TempDir()
	cache := NewDiskCache(dir)

	v1Raw := []byte(`{"bundle_version":"1.0.1","updated_at":1700000000,"sentences":[{"key":"a","path":"./sentences/a.json"},{"key":"b","path":"./sentences/b.json"}]}`)
	catRaw := []byte(`[{"key":"a","name":"动画"},{"key":"b","name":"漫画"}]`)
	aRaw := []byte(`[{"id":1,"uuid":"u1","hitokoto":"动画句","type":"a","from":"A","from_who":null,"creator":"c","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"1","length":3}]`)
	bRaw := []byte(`[{"id":2,"uuid":"u2","hitokoto":"漫画句","type":"b","from":"B","from_who":null,"creator":"c","creator_uid":1,"reviewer":1,"commit_from":"web","created_at":"2","length":3}]`)

	payloadV1 := &BundlePayload{
		VersionRaw:    v1Raw,
		CategoriesRaw: catRaw,
		SentenceFiles: map[string][]byte{"a": aRaw, "b": bRaw},
	}
	if err := cache.Save(payloadV1); err != nil {
		t.Fatalf("Save v1 failed: %v", err)
	}

	snap, modTime, err := cache.Load()
	if err != nil {
		t.Fatalf("Load v1 failed: %v", err)
	}
	if snap.Version != "1.0.1" || len(snap.All) != 2 || modTime.IsZero() {
		t.Fatalf("unexpected v1 snapshot: version=%q len=%d modTime=%v", snap.Version, len(snap.All), modTime)
	}

	v2Raw := []byte(`{"bundle_version":"1.0.2","updated_at":1700000100,"sentences":[{"key":"a","path":"./sentences/a.json"}]}`)
	payloadV2 := &BundlePayload{
		VersionRaw:    v2Raw,
		CategoriesRaw: []byte(`[{"key":"a","name":"动画"}]`),
		SentenceFiles: map[string][]byte{"a": aRaw},
	}
	if err := cache.Save(payloadV2); err != nil {
		t.Fatalf("Save v2 failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "sentences", "b.json")); !os.IsNotExist(err) {
		t.Fatalf("expected stale b.json to be removed, stat err=%v", err)
	}

	snapV2, _, err := cache.Load()
	if err != nil {
		t.Fatalf("Load v2 failed: %v", err)
	}
	if snapV2.Version != "1.0.2" || len(snapV2.All) != 1 {
		t.Fatalf("unexpected v2 snapshot: version=%q len=%d", snapV2.Version, len(snapV2.All))
	}
}

// TestDiskCacheLoadCorruptedFailsGracefully 验证本地缓存文件损坏时安全返回错误。
func TestDiskCacheLoadCorruptedFailsGracefully(t *testing.T) {
	dir := t.TempDir()
	cache := NewDiskCache(dir)

	if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupted version.json: %v", err)
	}
	if _, _, err := cache.Load(); err == nil {
		t.Fatal("expected error when local version.json is corrupted")
	}
}
