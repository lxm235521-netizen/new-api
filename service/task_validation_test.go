package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateTaskRequestParameters(t *testing.T) {
	cfg, ok := config.GlobalConfig.Get("task_validation_setting").(*operation_setting.TaskValidationSetting)
	require.True(t, ok)
	oldRules := cfg.Rules
	cfg.Rules = []operation_setting.TaskValidationRule{
		{
			ID:       "channel-219",
			Scope:    "channel",
			Channels: []int{219},
			Enabled:  true,
			Required: []string{"seconds", "resolution", "prompt", "aspect_ratio"},
			Seconds:  operation_setting.TaskValidationSecondsRule{Mode: "range", Min: 5, Max: 15},
			Resolutions: []string{
				"480p", "720p", "768p", "1080p", "2k", "4k",
			},
			AspectRatios: []string{"16:9", "9:16"},
		},
	}
	defer func() { cfg.Rules = oldRules }()

	gin.SetMode(gin.TestMode)
	newContext := func(req common.TaskSubmitReq) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("task_request", req)
		return c
	}
	info := &common.RelayInfo{ChannelMeta: &common.ChannelMeta{ChannelId: 219}}

	t.Run("missing seconds with duration", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "768p", AspectRatio: "16:9", Duration: 1,
		}), info, "m")
		require.ErrorContains(t, err, "seconds")
		require.ErrorContains(t, err, "duration=1")
	})

	t.Run("seconds must be positive integer", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "768p", AspectRatio: "16:9", Seconds: "0",
		}), info, "m")
		require.ErrorContains(t, err, "大于等于 1 的整数")
	})

	t.Run("seconds decimal rejected", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "768p", AspectRatio: "16:9", Seconds: "10.5",
		}), info, "m")
		require.ErrorContains(t, err, "整数")
	})

	t.Run("invalid aspect ratio", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "768p", AspectRatio: "1920x1080", Seconds: "10",
		}), info, "m")
		require.ErrorContains(t, err, "x:x")
	})

	t.Run("invalid resolution", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "360p", AspectRatio: "16:9", Seconds: "10",
		}), info, "m")
		require.ErrorContains(t, err, "resolution")
		require.ErrorContains(t, err, "480p")
	})

	t.Run("missing prompt", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Resolution: "768p", AspectRatio: "16:9", Seconds: "10",
		}), info, "m")
		require.ErrorContains(t, err, "prompt")
	})

	t.Run("valid request", func(t *testing.T) {
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Prompt: "p", Resolution: "768p", AspectRatio: "9:16", Seconds: "10",
			Images: []string{"https://example.com/a.jpg"},
		}), info, "m")
		require.NoError(t, err)
	})

	t.Run("other channel not affected", func(t *testing.T) {
		other := &common.RelayInfo{ChannelMeta: &common.ChannelMeta{ChannelId: 999}}
		err := ValidateTaskRequestParameters(newContext(common.TaskSubmitReq{
			Model: "m", Resolution: "768p", AspectRatio: "16:9", Seconds: "1",
		}), other, "m")
		require.NoError(t, err)
	})
}

func TestFindTaskValidationRulePrecedence(t *testing.T) {
	cfg, ok := config.GlobalConfig.Get("task_validation_setting").(*operation_setting.TaskValidationSetting)
	require.True(t, ok)
	oldRules := cfg.Rules
	cfg.Rules = []operation_setting.TaskValidationRule{
		{ID: "global", Scope: "model", Model: "m", Enabled: true},
		{ID: "channel", Scope: "channel", Channels: []int{219}, Enabled: true},
		{ID: "specific", Scope: "model", Model: "m", Channels: []int{219}, Enabled: false},
	}
	defer func() { cfg.Rules = oldRules }()

	rule := operation_setting.FindTaskValidationRule(219, "m")
	require.NotNil(t, rule)
	require.Equal(t, "specific", rule.ID)
	require.False(t, rule.Enabled)
}

func TestBuildTaskRequestCurlRedactsSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = &http.Request{
		Method: "POST",
		URL:    mustParseURL(t, "/v1/videos?x=1"),
		Header: http.Header{
			"Content-Type":  []string{"application/json"},
			"Authorization": []string{"Bearer sk-secret-1234567890123456"},
		},
		Body: io.NopCloser(strings.NewReader(`{"model":"m","seconds":"10"}`)),
	}
	curl := BuildTaskRequestCurl(c)
	require.Contains(t, curl, "curl ")
	require.Contains(t, curl, "Authorization: Bearer sk-***")
	require.NotContains(t, curl, "sk-secret-1234567890123456")
	require.Contains(t, curl, `"seconds":"10"`)
}

func TestSanitizeTaskRequestBodyReplacesMediaBase64(t *testing.T) {
	rawBase64 := strings.Repeat("aGVsbG8=", 80)
	body := `{
		"images":["data:image/png;base64,` + rawBase64 + `"],
		"videos":["data:video/mp4;base64,` + rawBase64 + `"],
		"audios":["` + rawBase64 + `"],
		"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + rawBase64 + `"}}]}],
		"b64_json":"` + rawBase64 + `"
	}`
	sanitized, _ := sanitizeTaskRequestBody([]byte(body), "application/json")
	text := string(sanitized)
	require.NotContains(t, text, rawBase64)
	require.Contains(t, text, "data:omitted")
	require.Contains(t, text, "[base64 omitted]")
}

func TestSanitizeTaskRequestBodyTruncatesAtValidUTF8(t *testing.T) {
	body := `{"prompt":"` + strings.Repeat("测试视频参数", 4000) + `"}`
	sanitized, truncated := sanitizeTaskRequestBody([]byte(body), "application/json")
	require.True(t, truncated)
	require.LessOrEqual(t, len(sanitized), maxTaskRequestCurlBody)
	require.True(t, utf8.Valid(sanitized))
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	return parsed
}
