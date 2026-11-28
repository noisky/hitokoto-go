package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
	"hitokoto-go/internal/hitokoto"
)

const (
	defaultHitokotoEncode    = "json"
	defaultHitokotoCharset   = "utf-8"
	defaultHitokotoSelect    = ".hitokoto"
	defaultHitokotoMinLength = 0
	defaultHitokotoMaxLength = 30
	maxHitokotoSelectLength  = 128
	hitokotoVersionHeader    = "X-Hitokoto-Version"
)

var validCallbackRe = regexp.MustCompile(`^[a-zA-Z_$][a-zA-Z0-9_$.]{0,63}$`)

// HitokotoProvider 定义一言随机查询、调用计数与缓存状态查询接口。
type HitokotoProvider interface {
	Random(q hitokoto.Query) (hitokoto.Sentence, string, error)
	Status() hitokoto.Status
	RecordCall()
}

// hitokotoRequest 解析并校验后的官方接口请求参数。
type hitokotoRequest struct {
	Query    hitokoto.Query
	Encode   string
	Charset  string
	Callback string
	Select   string
}

// handleHitokoto 处理一言查询请求并按官方文档规范渲染输出。
func handleHitokoto(provider HitokotoProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		if provider == nil {
			writeError(c, http.StatusServiceUnavailable, "hitokoto service not initialized")
			return
		}
		provider.RecordCall()

		req, err := parseHitokotoRequest(c)
		if err != nil {
			writeError(c, http.StatusBadRequest, err.Error())
			return
		}

		sentence, version, err := provider.Random(req.Query)
		if err != nil {
			if errors.Is(err, hitokoto.ErrNoSentenceMatched) {
				writeError(c, http.StatusNotFound, "no matching hitokoto sentence found")
				return
			}
			writeError(c, http.StatusInternalServerError, "internal server error")
			return
		}

		payload, mediaType, err := renderHitokotoPayload(sentence, req)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "internal server error")
			return
		}

		encoded, err := encodeCharset(payload, req.Charset)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "internal server error")
			return
		}

		c.Header("Cache-Control", "no-store")
		if version != "" {
			c.Header(hitokotoVersionHeader, version)
		}
		c.Data(http.StatusOK, fmt.Sprintf("%s; charset=%s", mediaType, req.Charset), encoded)
	}
}

// parseHitokotoRequest 解析并校验一言接口查询参数。
func parseHitokotoRequest(c *gin.Context) (hitokotoRequest, error) {
	encode := strings.ToLower(strings.TrimSpace(c.DefaultQuery("encode", defaultHitokotoEncode)))
	switch encode {
	case "json", "text", "js":
	default:
		return hitokotoRequest{}, fmt.Errorf("invalid encode %q (expected json|text|js)", encode)
	}

	charset := strings.ToLower(strings.TrimSpace(c.DefaultQuery("charset", defaultHitokotoCharset)))
	switch charset {
	case "utf-8", "utf8":
		charset = "utf-8"
	case "gbk":
	default:
		return hitokotoRequest{}, fmt.Errorf("invalid charset %q (expected utf-8|gbk)", charset)
	}

	callback := strings.TrimSpace(c.Query("callback"))
	if callback != "" && !validCallbackRe.MatchString(callback) {
		return hitokotoRequest{}, errors.New("invalid callback identifier")
	}

	selector := strings.TrimSpace(c.DefaultQuery("select", defaultHitokotoSelect))
	if selector == "" {
		selector = defaultHitokotoSelect
	}
	if len(selector) > maxHitokotoSelectLength || strings.ContainsAny(selector, "\r\n\x00") {
		return hitokotoRequest{}, errors.New("invalid select parameter")
	}

	minLen, err := parseLengthParam(c, "min_length", defaultHitokotoMinLength, 0)
	if err != nil {
		return hitokotoRequest{}, err
	}
	maxLen, err := parseLengthParam(c, "max_length", defaultHitokotoMaxLength, 1)
	if err != nil {
		return hitokotoRequest{}, err
	}
	if minLen > maxLen {
		return hitokotoRequest{}, fmt.Errorf("min_length (%d) cannot exceed max_length (%d)", minLen, maxLen)
	}

	rawCategories := c.QueryArray("c")
	categories := make([]string, 0, len(rawCategories))
	for _, cat := range rawCategories {
		if trimmed := strings.TrimSpace(cat); trimmed != "" {
			categories = append(categories, trimmed)
		}
	}

	return hitokotoRequest{
		Query: hitokoto.Query{
			Categories: categories,
			MinLength:  minLen,
			MaxLength:  maxLen,
		},
		Encode:   encode,
		Charset:  charset,
		Callback: callback,
		Select:   selector,
	}, nil
}

// parseLengthParam 解析并校验非负或正整数长度查询参数。
func parseLengthParam(c *gin.Context, name string, defaultVal, minAllowed int) (int, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return defaultVal, nil
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val < minAllowed {
		return 0, fmt.Errorf("invalid %s %q (must be integer >= %d)", name, raw, minAllowed)
	}
	return val, nil
}

// renderHitokotoPayload 按指定 encode 格式渲染一言响应体和媒体类型。
func renderHitokotoPayload(sentence hitokoto.Sentence, req hitokotoRequest) ([]byte, string, error) {
	switch req.Encode {
	case "text":
		return []byte(sentence.Hitokoto), "text/plain", nil
	case "js":
		textLit, err := json.Marshal(sentence.Hitokoto)
		if err != nil {
			return nil, "", fmt.Errorf("marshal hitokoto js text: %w", err)
		}
		selectorLit, err := json.Marshal(req.Select)
		if err != nil {
			return nil, "", fmt.Errorf("marshal hitokoto js selector: %w", err)
		}
		var buf bytes.Buffer
		buf.WriteString("(function hitokoto(){var hitokoto=")
		buf.Write(textLit)
		buf.WriteString(";var dom=document.querySelector(")
		buf.Write(selectorLit)
		buf.WriteString(");Array.isArray(dom)?dom[0].innerText=hitokoto:dom&&(dom.innerText=hitokoto);})()")
		return buf.Bytes(), "application/javascript", nil
	default:
		jsonBytes, err := json.Marshal(sentence)
		if err != nil {
			return nil, "", fmt.Errorf("marshal hitokoto json: %w", err)
		}
		if req.Callback != "" {
			var buf bytes.Buffer
			buf.WriteString(req.Callback)
			buf.WriteByte('(')
			buf.Write(jsonBytes)
			buf.WriteString(");")
			return buf.Bytes(), "application/javascript", nil
		}
		return jsonBytes, "application/json", nil
	}
}

// encodeCharset 按请求指定的字符集转换响应字节。
func encodeCharset(data []byte, charset string) ([]byte, error) {
	if charset != "gbk" {
		return data, nil
	}
	encoder := encoding.ReplaceUnsupported(simplifiedchinese.GBK.NewEncoder())
	out, _, err := transform.Bytes(encoder, data)
	if err != nil {
		return nil, fmt.Errorf("encode gbk response: %w", err)
	}
	return out, nil
}
