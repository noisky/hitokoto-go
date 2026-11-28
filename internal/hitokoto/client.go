package hitokoto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxBundleFileBytes = 16 << 20 // 单文件最大 16MB，防止异常响应导致 OOM
	clientUserAgent    = "hitokoto-go/syncer"
)

// Client 官方句子包远端拉取客户端。
type Client struct {
	sources    []string
	httpClient *http.Client
}

// NewClient 创建支持主备源降级的句子包下载客户端。
func NewClient(baseURL string, fallbackURLs []string, timeout time.Duration) *Client {
	seen := make(map[string]struct{})
	sources := make([]string, 0, 1+len(fallbackURLs))

	addSource := func(raw string) {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed == "" {
			return
		}
		if _, dup := seen[trimmed]; dup {
			return
		}
		seen[trimmed] = struct{}{}
		sources = append(sources, trimmed)
	}

	addSource(baseURL)
	for _, u := range fallbackURLs {
		addSource(u)
	}

	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	return &Client{
		sources: sources,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// SourceLabel 将实际命中的数据源地址转换为脱敏来源标识。
func (c *Client) SourceLabel(sourceURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(sourceURL), "/")
	if trimmed == "" {
		return ""
	}
	if len(c.sources) > 0 && c.sources[0] == trimmed {
		return "primary"
	}
	return "fallback"
}

// FetchVersion 按主备顺序拉取 version.json 并返回命中的可用源地址。
func (c *Client) FetchVersion(ctx context.Context) (raw []byte, activeSource string, err error) {
	if len(c.sources) == 0 {
		return nil, "", errors.New("no hitokoto bundle source configured")
	}

	var errs []error
	for _, src := range c.sources {
		data, fetchErr := c.FetchFile(ctx, src, versionFileName)
		if fetchErr == nil {
			return data, src, nil
		}
		errs = append(errs, fmt.Errorf("source %s: %w", src, fetchErr))
	}
	return nil, "", errors.Join(errs...)
}

// FetchFile 从指定数据源拉取单个相对路径文件。
func (c *Client) FetchFile(ctx context.Context, sourceURL, relPath string) ([]byte, error) {
	url := strings.TrimRight(sourceURL, "/") + "/" + strings.TrimLeft(relPath, "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request %s: %w", url, err)
	}
	req.Header.Set("User-Agent", clientUserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", url, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("request %s returned status %d", url, resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxBundleFileBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read response %s: %w", url, err)
	}
	if len(data) > maxBundleFileBytes {
		return nil, fmt.Errorf("response %s exceeded max size %d bytes", url, maxBundleFileBytes)
	}
	return data, nil
}
