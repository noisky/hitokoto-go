package hitokoto

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	versionFileName    = "version.json"
	categoriesFileName = "categories.json"
	sentencesDirName   = "sentences"
)

// DiskCache 基于本地目录的 L2 磁盘持久化缓存。
type DiskCache struct {
	dir string
}

// NewDiskCache 创建本地磁盘缓存实例。
func NewDiskCache(dir string) *DiskCache {
	return &DiskCache{dir: dir}
}

// Load 从本地磁盘读取并校验完整的句子包快照及最后同步时间。
func (d *DiskCache) Load() (*Snapshot, time.Time, error) {
	versionPath := filepath.Join(d.dir, versionFileName)
	info, err := os.Stat(versionPath)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("stat local version.json: %w", err)
	}

	versionRaw, err := os.ReadFile(versionPath)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read local version.json: %w", err)
	}

	manifest, versionHash, err := parseVersionManifest(versionRaw)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("parse local version.json: %w", err)
	}

	categoriesRaw, _ := os.ReadFile(filepath.Join(d.dir, categoriesFileName))
	targets, err := extractCategoryTargets(manifest, categoriesRaw)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("resolve local categories: %w", err)
	}

	byCat := make(map[string][]Sentence, len(targets))
	for _, target := range targets {
		filePath := filepath.Join(d.dir, sentencesDirName, target.Key+".json")
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("read local sentence file %s: %w", target.Key, err)
		}
		items, err := parseSentencesJSON(target.Key, raw)
		if err != nil {
			return nil, time.Time{}, err
		}
		byCat[target.Key] = items
	}

	snap, err := buildSnapshot(manifest, versionHash, byCat)
	if err != nil {
		return nil, time.Time{}, err
	}
	applyCategoryNames(snap, targets)
	return snap, info.ModTime(), nil
}

// Save 按“先数据文件、后版本文件”的提交顺序原子落盘完整句子包。
func (d *DiskCache) Save(payload *BundlePayload) error {
	if payload == nil {
		return fmt.Errorf("nil bundle payload")
	}

	sentencesDir := filepath.Join(d.dir, sentencesDirName)
	if err := os.MkdirAll(sentencesDir, 0o755); err != nil {
		return fmt.Errorf("create sentences cache dir: %w", err)
	}

	validFiles := make(map[string]struct{}, len(payload.SentenceFiles))
	for key, raw := range payload.SentenceFiles {
		if !isValidCategoryKey(key) {
			return fmt.Errorf("invalid category key %q", key)
		}
		fileName := key + ".json"
		validFiles[fileName] = struct{}{}
		if err := writeFileAtomic(filepath.Join(sentencesDir, fileName), raw); err != nil {
			return fmt.Errorf("write sentence file %s: %w", fileName, err)
		}
	}

	if len(payload.CategoriesRaw) > 0 {
		if err := writeFileAtomic(filepath.Join(d.dir, categoriesFileName), payload.CategoriesRaw); err != nil {
			return fmt.Errorf("write categories.json: %w", err)
		}
	}

	if entries, err := os.ReadDir(sentencesDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			if _, ok := validFiles[entry.Name()]; !ok {
				_ = os.Remove(filepath.Join(sentencesDir, entry.Name()))
			}
		}
	}

	if err := writeFileAtomic(filepath.Join(d.dir, versionFileName), payload.VersionRaw); err != nil {
		return fmt.Errorf("write version.json: %w", err)
	}
	return nil
}

// writeFileAtomic 通过临时文件与原子重命名安全写入目标文件。
func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
