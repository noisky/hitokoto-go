package hitokoto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNoSentenceMatched 表示当前条件下未找到匹配的一言句子。
var ErrNoSentenceMatched = errors.New("no matching hitokoto sentence found")

var validCategoryKeyRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// Sentence 一言单条句子数据结构。
type Sentence struct {
	ID         int     `json:"id"`
	UUID       string  `json:"uuid"`
	Hitokoto   string  `json:"hitokoto"`
	Type       string  `json:"type"`
	From       string  `json:"from"`
	FromWho    *string `json:"from_who"`
	Creator    string  `json:"creator"`
	CreatorUID int     `json:"creator_uid"`
	Reviewer   int     `json:"reviewer"`
	CommitFrom string  `json:"commit_from"`
	CreatedAt  string  `json:"created_at"`
	Length     int     `json:"length"`
}

// VersionManifest 官方句子包 version.json 清单结构。
type VersionManifest struct {
	ProtocolVersion string             `json:"protocol_version"`
	BundleVersion   string             `json:"bundle_version"`
	Version         any                `json:"version"`
	UpdatedAt       int64              `json:"updated_at"`
	Sentences       []SentenceFileMeta `json:"sentences"`
}

// SentenceFileMeta 单个分类句子文件的元信息。
type SentenceFileMeta struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	Path      string `json:"path"`
	Timestamp int64  `json:"timestamp"`
}

// Category 官方 categories.json 中的分类定义。
type Category struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Desc string `json:"desc"`
	Key  string `json:"key"`
	Path string `json:"path"`
}

// Query 一言随机查询条件。
type Query struct {
	Categories []string
	MinLength  int
	MaxLength  int
}

// Snapshot 内存不可变句子快照。
type Snapshot struct {
	Version       string
	VersionHash   string
	UpdatedAt     int64
	All           []Sentence
	ByCategory    map[string][]Sentence
	CategoryNames map[string]string
	IsFallback    bool
}

// CategoryStat 单个句子分类的统计信息。
type CategoryStat struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Status 一言缓存与同步当前运行状态摘要。
type Status struct {
	Version         string         `json:"version"`
	Sentences       int            `json:"sentences"`
	Categories      int            `json:"categories"`
	IsFallback      bool           `json:"is_fallback"`
	BundleUpdatedAt *time.Time     `json:"bundle_updated_at,omitempty"`
	CategoryStats   []CategoryStat `json:"category_stats,omitempty"`
	SyncEnabled     bool           `json:"sync_enabled"`
	SyncTime        string         `json:"sync_time,omitempty"`
	LastCheckedAt   *time.Time     `json:"last_checked_at,omitempty"`
	LastSyncedAt    *time.Time     `json:"last_synced_at,omitempty"`
	NextSyncAt      *time.Time     `json:"next_sync_at,omitempty"`
	ActiveSource    string         `json:"active_source,omitempty"`
	LastSyncError   string         `json:"last_sync_error,omitempty"`
	Stats           CallStats      `json:"stats"`
}

// BundlePayload 单次同步获取并校验通过的完整数据包。
type BundlePayload struct {
	VersionRaw    []byte
	VersionHash   string
	Manifest      VersionManifest
	CategoriesRaw []byte
	SentenceFiles map[string][]byte
	Snapshot      *Snapshot
}

// displayVersion 提取适合展示和日志记录的版本号。
func (m VersionManifest) displayVersion(hash string) string {
	if v := strings.TrimSpace(m.BundleVersion); v != "" {
		return v
	}
	if m.Version != nil {
		if s := strings.TrimSpace(fmt.Sprint(m.Version)); s != "" {
			return s
		}
	}
	if len(hash) >= 12 {
		return hash[:12]
	}
	return hash
}

// parseVersionManifest 解析并校验 version.json 原始字节。
func parseVersionManifest(raw []byte) (VersionManifest, string, error) {
	if len(raw) == 0 {
		return VersionManifest{}, "", errors.New("empty version.json")
	}
	var manifest VersionManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return VersionManifest{}, "", fmt.Errorf("unmarshal version.json: %w", err)
	}
	return manifest, computeSHA256(raw), nil
}

// extractCategoryTargets 从版本清单或分类定义中提取待拉取的分类文件列表。
func extractCategoryTargets(manifest VersionManifest, categoriesRaw []byte) ([]SentenceFileMeta, error) {
	seen := make(map[string]struct{})
	targets := make([]SentenceFileMeta, 0, len(manifest.Sentences))

	appendTarget := func(key, rawPath, name string) error {
		key = strings.ToLower(strings.TrimSpace(key))
		if !isValidCategoryKey(key) {
			return fmt.Errorf("invalid category key %q", key)
		}
		if _, dup := seen[key]; dup {
			return nil
		}
		cleanPath, err := normalizeSentencePath(key, rawPath)
		if err != nil {
			return err
		}
		seen[key] = struct{}{}
		targets = append(targets, SentenceFileMeta{
			Name: name,
			Key:  key,
			Path: cleanPath,
		})
		return nil
	}

	for _, item := range manifest.Sentences {
		if err := appendTarget(item.Key, item.Path, item.Name); err != nil {
			return nil, err
		}
	}

	if len(categoriesRaw) > 0 {
		var cats []Category
		if err := json.Unmarshal(categoriesRaw, &cats); err != nil {
			if len(targets) == 0 {
				return nil, fmt.Errorf("unmarshal categories.json: %w", err)
			}
		} else if len(targets) == 0 {
			for _, cat := range cats {
				if err := appendTarget(cat.Key, cat.Path, cat.Name); err != nil {
					return nil, err
				}
			}
		} else {
			nameByKey := make(map[string]string, len(cats))
			for _, cat := range cats {
				k := strings.ToLower(strings.TrimSpace(cat.Key))
				if k != "" && strings.TrimSpace(cat.Name) != "" {
					nameByKey[k] = strings.TrimSpace(cat.Name)
				}
			}
			for i := range targets {
				if strings.TrimSpace(targets[i].Name) == "" {
					targets[i].Name = nameByKey[targets[i].Key]
				}
			}
		}
	}

	if len(targets) == 0 {
		return nil, errors.New("no sentence categories found in manifest or categories.json")
	}
	return targets, nil
}

// normalizeSentencePath 规范化分类 JSON 相对路径并防范路径穿越。
func normalizeSentencePath(key, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "sentences/" + key + ".json", nil
	}
	trimmed = strings.ReplaceAll(trimmed, "\\", "/")
	clean := strings.TrimPrefix(path.Clean("/"+trimmed), "/")
	if clean == "" || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/..") {
		return "", fmt.Errorf("invalid sentence file path %q", rawPath)
	}
	return clean, nil
}

// isValidCategoryKey 校验分类标识是否安全合法。
func isValidCategoryKey(key string) bool {
	return validCategoryKeyRe.MatchString(key)
}

// computeSHA256 计算字节切片的十六进制 SHA256 摘要。
func computeSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// parseSentencesJSON 解析单个分类的句子 JSON 数组并补全缺失字段。
func parseSentencesJSON(categoryKey string, raw []byte) ([]Sentence, error) {
	var items []Sentence
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("unmarshal category %q sentences: %w", categoryKey, err)
	}
	for i := range items {
		if items[i].Type == "" {
			items[i].Type = categoryKey
		} else {
			items[i].Type = strings.ToLower(strings.TrimSpace(items[i].Type))
		}
		if items[i].Length <= 0 && items[i].Hitokoto != "" {
			items[i].Length = utf8.RuneCountInString(items[i].Hitokoto)
		}
	}
	return items, nil
}

// buildSnapshot 根据分类句子映射构造只读内存快照。
func buildSnapshot(manifest VersionManifest, versionHash string, byCat map[string][]Sentence) (*Snapshot, error) {
	total := 0
	for _, list := range byCat {
		total += len(list)
	}
	if total == 0 {
		return nil, errors.New("sentences bundle contains zero sentences")
	}

	all := make([]Sentence, 0, total)
	copiedByCat := make(map[string][]Sentence, len(byCat))
	for k, list := range byCat {
		if len(list) == 0 {
			continue
		}
		catCopy := make([]Sentence, len(list))
		copy(catCopy, list)
		copiedByCat[k] = catCopy
		all = append(all, catCopy...)
	}

	catNames := make(map[string]string, len(manifest.Sentences))
	for _, item := range manifest.Sentences {
		k := strings.ToLower(strings.TrimSpace(item.Key))
		if k != "" && strings.TrimSpace(item.Name) != "" {
			catNames[k] = strings.TrimSpace(item.Name)
		}
	}

	return &Snapshot{
		Version:       manifest.displayVersion(versionHash),
		VersionHash:   versionHash,
		UpdatedAt:     manifest.UpdatedAt,
		All:           all,
		ByCategory:    copiedByCat,
		CategoryNames: catNames,
		IsFallback:    false,
	}, nil
}

// applyCategoryNames 用提取到的分类元信息补全快照中的分类展示名称。
func applyCategoryNames(snap *Snapshot, targets []SentenceFileMeta) {
	if snap == nil || len(targets) == 0 {
		return
	}
	if snap.CategoryNames == nil {
		snap.CategoryNames = make(map[string]string, len(targets))
	}
	for _, t := range targets {
		if t.Key != "" && strings.TrimSpace(t.Name) != "" {
			if _, exists := snap.CategoryNames[t.Key]; !exists {
				snap.CategoryNames[t.Key] = strings.TrimSpace(t.Name)
			}
		}
	}
}

// unixTimestampToTime 将秒或毫秒级 Unix 时间戳安全转换为时间指针。
func unixTimestampToTime(ts int64) *time.Time {
	if ts <= 0 {
		return nil
	}
	var t time.Time
	if ts >= 1e12 {
		t = time.UnixMilli(ts)
	} else {
		t = time.Unix(ts, 0)
	}
	return &t
}

// fallbackSnapshot 返回冷启动断网时的静态兜底快照。
func fallbackSnapshot() *Snapshot {
	author := "hitokoto-go"
	sentences := []Sentence{
		{
			ID:         1,
			UUID:       "00000000-0000-4000-8000-000000000001",
			Hitokoto:   "山高路远，看世界，也找自己。",
			Type:       "d",
			From:       "默认兜底",
			FromWho:    &author,
			Creator:    "system",
			CreatorUID: 0,
			Reviewer:   0,
			CommitFrom: "local",
			CreatedAt:  "0",
			Length:     14,
		},
		{
			ID:         2,
			UUID:       "00000000-0000-4000-8000-000000000002",
			Hitokoto:   "凡是过往，皆为序章。",
			Type:       "d",
			From:       "暴风雨",
			FromWho:    &author,
			Creator:    "system",
			CreatorUID: 0,
			Reviewer:   0,
			CommitFrom: "local",
			CreatedAt:  "0",
			Length:     10,
		},
		{
			ID:         3,
			UUID:       "00000000-0000-4000-8000-000000000003",
			Hitokoto:   "星光不问赶路人，时光不负有心人。",
			Type:       "k",
			From:       "默认兜底",
			FromWho:    nil,
			Creator:    "system",
			CreatorUID: 0,
			Reviewer:   0,
			CommitFrom: "local",
			CreatedAt:  "0",
			Length:     16,
		},
	}

	byCat := make(map[string][]Sentence)
	for _, s := range sentences {
		byCat[s.Type] = append(byCat[s.Type], s)
	}

	return &Snapshot{
		Version:     "fallback",
		VersionHash: "",
		UpdatedAt:   0,
		All:         sentences,
		ByCategory:  byCat,
		CategoryNames: map[string]string{
			"d": "文学",
			"k": "哲学",
		},
		IsFallback: true,
	}
}
