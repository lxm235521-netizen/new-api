package service

import (
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

const maxTaskRequestCurlBody = 16 << 10

var (
	taskRequestSecretPattern  = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)
	taskRequestDataURLPattern = regexp.MustCompile(`data:[^"'\s]{1,120};base64,[A-Za-z0-9+/=]+`)
)

// BuildTaskRequestCurl captures the client's original task request as a
// copy-pasteable curl command. Sensitive values (Authorization and API keys)
// are redacted; large bodies are bounded so tasks do not store megabytes of
// base64 reference images.
func BuildTaskRequestCurl(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}

	body, truncated := readTaskRequestBody(c)
	body = sanitizeTaskRequestBody(body)

	requestURL := taskRequestURL(c)
	method := strings.ToUpper(strings.TrimSpace(c.Request.Method))
	if method == "" {
		method = "POST"
	}

	contentType := strings.TrimSpace(c.GetHeader("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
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
		builder.WriteString("\n# 请求体过大，已截断展示")
	}
	return builder.String()
}

func readTaskRequestBody(c *gin.Context) ([]byte, bool) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return nil, false
	}
	truncated := storage.Size() > maxTaskRequestCurlBody
	reader := io.LimitReader(storage, maxTaskRequestCurlBody+1)
	body, readErr := io.ReadAll(reader)
	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
		c.Request.Body = io.NopCloser(storage)
	}
	if readErr != nil && len(body) == 0 {
		return nil, false
	}
	if len(body) > maxTaskRequestCurlBody {
		body = body[:maxTaskRequestCurlBody]
		truncated = true
	}
	return body, truncated
}

func sanitizeTaskRequestBody(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	text := string(body)
	text = taskRequestDataURLPattern.ReplaceAllString(text, "data:<omitted>")
	text = taskRequestSecretPattern.ReplaceAllString(text, "sk-***")
	return []byte(strings.TrimSpace(text))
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
