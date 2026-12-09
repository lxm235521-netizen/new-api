package service

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

const (
	maxTaskRequestCurlBody  = 16 << 10
	maxTaskRequestParseBody = 32 << 20
)

var (
	taskRequestSecretPattern  = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)
	taskRequestDataURLPattern = regexp.MustCompile(`(?i)data:[^"'\s]{1,120};base64,[A-Za-z0-9+/=\r\n]+`)
	// Raw base64 (without a data: prefix) is only replaced when it is long
	// enough and appears under a media-related key. This keeps ordinary text
	// and URLs untouched.
	taskRequestBase64Pattern    = regexp.MustCompile(`^[A-Za-z0-9+/=\r\n]+$`)
	taskRequestBase64KeyPattern = regexp.MustCompile(`(?i)(image|images|video|videos|audio|audios|b64|base64|inline.?data|first.?frame|last.?frame|reference.?image|reference.?video|reference.?audio|^data$|^url$)`)
)

// BuildTaskRequestCurl captures the client's original task request for the
// task detail page. It is display-only: the actual upstream request is never
// modified.
//
// Base64 image/video/audio payloads and other large binary fields are replaced
// with placeholders before the curl is stored. Authorization and API keys are
// redacted. The final curl body is bounded and truncated at a valid UTF-8
// boundary so MySQL can always store it.
func BuildTaskRequestCurl(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}

	contentType := strings.TrimSpace(c.GetHeader("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}

	body, truncated := readTaskRequestBody(c, contentType)
	body, sanitizeTruncated := sanitizeTaskRequestBody(body, contentType)
	truncated = truncated || sanitizeTruncated

	requestURL := taskRequestURL(c)
	method := strings.ToUpper(strings.TrimSpace(c.Request.Method))
	if method == "" {
		method = "POST"
	}

	var builder strings.Builder
	builder.WriteString("curl ")
	builder.WriteString(shellSingleQuote(requestURL))
	if method != "POST" {
		builder.WriteString(" \\\n  -X ")
		builder.WriteString(method)
	}
	builder.WriteString(" \\\n  -H ")
	builder.WriteString(shellSingleQuote("Content-Type: " + contentType))
	if auth := strings.TrimSpace(c.GetHeader("Authorization")); auth != "" {
		builder.WriteString(" \\\n  -H ")
		builder.WriteString(shellSingleQuote("Authorization: Bearer sk-***"))
	}
	if len(body) > 0 {
		builder.WriteString(" \\\n  --data-raw ")
		builder.WriteString(shellSingleQuote(string(body)))
	}
	if truncated {
		builder.WriteString("\n# 请求体过大或包含二进制内容，已替换/截断展示")
	}
	return builder.String()
}

func readTaskRequestBody(c *gin.Context, contentType string) ([]byte, bool) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return nil, false
	}

	limit := int64(maxTaskRequestCurlBody)
	// JSON request bodies are parsed in full (up to a bounded size) so base64
	// fields appearing after the first 16KB are still replaced before display.
	if isJSONContentType(contentType) && storage.Size() <= maxTaskRequestParseBody {
		limit = storage.Size()
	}
	truncated := storage.Size() > limit
	reader := io.LimitReader(storage, limit+1)
	body, readErr := io.ReadAll(reader)
	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
		c.Request.Body = io.NopCloser(storage)
	}
	if readErr != nil && len(body) == 0 {
		return nil, false
	}
	if int64(len(body)) > limit {
		body = body[:limit]
		truncated = true
	}
	return body, truncated
}

func sanitizeTaskRequestBody(body []byte, contentType string) ([]byte, bool) {
	if len(body) == 0 {
		return body, false
	}

	// Parse structured JSON and replace media fields by key. This catches
	// base64 values both with and without a data: URL prefix, including nested
	// OpenAI/Gemini message payloads.
	if isJSONContentType(contentType) {
		var value interface{}
		if err := common.Unmarshal(body, &value); err == nil {
			value = sanitizeTaskJSONValue(value, "", "")
			if encoded, err := common.Marshal(value); err == nil {
				body = encoded
			}
		}
	}

	text := strings.ToValidUTF8(string(body), "\uFFFD")
	text = taskRequestDataURLPattern.ReplaceAllString(text, "data:omitted")
	text = taskRequestSecretPattern.ReplaceAllString(text, "sk-***")
	body = []byte(strings.TrimSpace(text))

	if len(body) > maxTaskRequestCurlBody {
		body = truncateValidUTF8(body, maxTaskRequestCurlBody)
		return body, true
	}
	return body, false
}

func sanitizeTaskJSONValue(value interface{}, key, parentKey string) interface{} {
	switch typed := value.(type) {
	case string:
		if isTaskDataURL(typed) {
			return "data:omitted"
		}
		if isLikelyTaskBase64(typed, key, parentKey) {
			return "[base64 omitted]"
		}
		return typed
	case []interface{}:
		for i := range typed {
			typed[i] = sanitizeTaskJSONValue(typed[i], key, parentKey)
		}
		return typed
	case map[string]interface{}:
		for childKey, childValue := range typed {
			typed[childKey] = sanitizeTaskJSONValue(childValue, childKey, key)
		}
		return typed
	default:
		return value
	}
}

func isTaskDataURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return false
	}
	return strings.Contains(strings.ToLower(trimmed), ";base64,")
}

func isLikelyTaskBase64(value, key, parentKey string) bool {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 64 || !taskRequestBase64Pattern.MatchString(trimmed) {
		return false
	}
	if taskRequestBase64KeyPattern.MatchString(key) {
		return true
	}
	// Raw Gemini inline data is nested as {"inlineData":{"data":"..."}} or
	// {"inline_data":{"data":"..."}}. The child key is just "data", so use
	// the parent key as the media hint.
	if strings.EqualFold(key, "data") {
		return strings.EqualFold(parentKey, "inlineData") ||
			strings.EqualFold(parentKey, "inline_data")
	}
	return false
}

func truncateValidUTF8(value []byte, max int) []byte {
	if len(value) <= max {
		return value
	}
	value = value[:max]
	for len(value) > 0 && !utf8.Valid(value) {
		value = value[:len(value)-1]
	}
	return value
}

func isJSONContentType(contentType string) bool {
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	return strings.HasPrefix(contentType, "application/json") ||
		strings.Contains(contentType, "+json")
}

func taskRequestURL(c *gin.Context) string {
	base := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
	if base == "" || base == "http://localhost:3000" {
		scheme := "http"
		if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		base = scheme + "://" + c.Request.Host
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	path := c.Request.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	return base + path
}

func shellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// taskRequestCurlForLog is kept small and separate for easier unit testing.
func taskRequestCurlForLog(method, url, contentType, auth, body string) string {
	var builder strings.Builder
	builder.WriteString("curl ")
	builder.WriteString(shellSingleQuote(url))
	if !strings.EqualFold(method, "POST") {
		builder.WriteString(" \\\n  -X ")
		builder.WriteString(strings.ToUpper(method))
	}
	builder.WriteString(" \\\n  -H ")
	builder.WriteString(shellSingleQuote(fmt.Sprintf("Content-Type: %s", contentType)))
	if strings.TrimSpace(auth) != "" {
		builder.WriteString(" \\\n  -H ")
		builder.WriteString(shellSingleQuote("Authorization: Bearer sk-***"))
	}
	if body != "" {
		builder.WriteString(" \\\n  --data-raw ")
		builder.WriteString(shellSingleQuote(body))
	}
	return builder.String()
}
