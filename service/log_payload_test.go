package service

import (
	"strings"
	"testing"

	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"
)

func TestLogPayloadExtractText(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name: "openai 非流式只取 content，丢弃 reasoning_content",
			payload: `{"id":"chatcmpl-1","model":"gpt-5.5","choices":[{"index":0,` +
				`"message":{"role":"assistant","content":"最终答案","reasoning_content":"这是思考过程"},` +
				`"finish_reason":"stop"}],"usage":{"completion_tokens":120}}`,
			want: "最终答案",
		},
		{
			name: "openai 非流式 content 为分段数组",
			payload: `{"choices":[{"message":{"content":[` +
				`{"type":"text","text":"第一段"},{"type":"text","text":"第二段"}]}}]}`,
			want: "第一段第二段",
		},
		{
			name: "gemini 非流式跳过 thought part 与 inlineData",
			payload: `{"candidates":[{"content":{"parts":[` +
				`{"text":"思考中","thought":true},` +
				`{"text":"回复正文"},` +
				`{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]},` +
				`"finishReason":"STOP"}],"modelVersion":"gemini-3.8-flash"}`,
			want: "回复正文",
		},
		{
			name: "claude 非流式只取 text block",
			payload: `{"id":"msg_1","type":"message","content":[` +
				`{"type":"thinking","thinking":"思考内容"},` +
				`{"type":"text","text":"最终答复"}],"stop_reason":"end_turn"}`,
			want: "最终答复",
		},
		{
			name: "responses 非流式只取 output_text",
			payload: `{"object":"response","output":[{"type":"message","content":[` +
				`{"type":"output_text","text":"答复"}]}],"status":"completed"}`,
			want: "答复",
		},
		{
			name:    "上游错误响应回退为错误信息",
			payload: `{"error":{"message":"quota exceeded","type":"insufficient_quota"}}`,
			want:    "[upstream error] quota exceeded",
		},
		{
			name:    "空响应",
			payload: ``,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractReplyText([]byte(tc.payload))
			if got != tc.want {
				t.Fatalf("ExtractReplyText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLogPayloadExtractChunk(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "openai 分片只取 delta.content",
			payload: `{"choices":[{"index":0,"delta":{"content":"增量","reasoning_content":"思考增量"}}]}`,
			want:    "增量",
		},
		{
			name:    "openai 分片只含思考内容时返回空",
			payload: `{"choices":[{"index":0,"delta":{"reasoning_content":"只有思考"}}]}`,
			want:    "",
		},
		{
			name:    "gemini 分片跳过 thought part",
			payload: `{"candidates":[{"content":{"parts":[{"text":"思考","thought":true}]}}]}`,
			want:    "",
		},
		{
			name:    "gemini 分片取普通 text",
			payload: `{"candidates":[{"content":{"parts":[{"text":"正文增量"}]}}]}`,
			want:    "正文增量",
		},
		{
			name:    "claude 分片取 text_delta",
			payload: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"增量"}}`,
			want:    "增量",
		},
		{
			name:    "claude 分片忽略 thinking_delta",
			payload: `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"思考"}}`,
			want:    "",
		},
		{
			name:    "responses 分片取 output_text.delta",
			payload: `{"type":"response.output_text.delta","delta":"增量"}`,
			want:    "增量",
		},
		{
			name:    "DONE 标记与空行",
			payload: `[DONE]`,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractReplyTextFromChunk([]byte(tc.payload))
			if got != tc.want {
				t.Fatalf("ExtractReplyTextFromChunk() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLogPayloadExtractFinishReason(t *testing.T) {
	cases := []struct {
		payload string
		want    string
	}{
		{`{"choices":[{"finish_reason":"length"}]}`, "length"},
		{`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`, "MAX_TOKENS"},
		{`{"delta":{"stop_reason":"max_tokens"}}`, "max_tokens"},
		{`{"stop_reason":"end_turn"}`, "end_turn"},
		{`{"choices":[{"finish_reason":null}]}`, ""},
		{`{}`, ""},
	}
	for _, tc := range cases {
		if got := ExtractFinishReason([]byte(tc.payload)); got != tc.want {
			t.Fatalf("ExtractFinishReason(%s) = %q, want %q", tc.payload, got, tc.want)
		}
	}
}

func TestLogPayloadRedactBase64(t *testing.T) {
	longBase64 := strings.Repeat("A", 5000)
	payload := []byte(`{"url":"data:image/png;base64,` + longBase64 + `","text":"普通文本"}`)

	redacted := string(redactBase64Runs(payload, base64RunThreshold))
	if strings.Contains(redacted, longBase64) {
		t.Fatalf("base64 长串未被替换")
	}
	if !strings.Contains(redacted, "<omitted 5000 bytes of base64>") {
		t.Fatalf("占位符不正确: %s", redacted)
	}
	// 前缀与其余正文必须保留，否则请求体不可读。
	if !strings.Contains(redacted, "data:image/png;base64,") {
		t.Fatalf("base64 前缀被误删")
	}
	if !strings.Contains(redacted, "普通文本") {
		t.Fatalf("正文被误删")
	}
}

func TestLogPayloadEncodeDecode(t *testing.T) {
	original := []byte(`{"messages":[{"role":"user","content":"你好"}]}`)
	encoded := encodeLogPayloadBody(original, false)
	if encoded.content == "" {
		t.Fatalf("编码结果为空")
	}
	if len(encoded.content) > maxStoredEncodedLen {
		t.Fatalf("编码结果超过上限: %d", len(encoded.content))
	}
	decoded, err := DecodeLogPayloadBody(encoded.content)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if string(decoded) != string(original) {
		t.Fatalf("解码结果不一致: %q", string(decoded))
	}
}

func TestLogPayloadEncodeLimit(t *testing.T) {
	// 必须用**不可压缩**的数据：gzip 能把 400KB 的重复模式压到 60KB 以内，
	// 那样根本走不到"缩短原文后重试"的分支。
	huge := make([]byte, 400*1024)
	state := uint32(2463534242)
	for i := range huge {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		huge[i] = byte(state)
	}

	encoded := encodeLogPayloadBody(huge, false)
	if len(encoded.content) > maxStoredEncodedLen {
		t.Fatalf("编码结果超过上限: %d", len(encoded.content))
	}
	if !encoded.truncated {
		t.Fatalf("不可压缩的超限内容应标记 truncated (stored=%d)", encoded.stored)
	}
	if encoded.stored >= len(huge) {
		t.Fatalf("超限内容未被裁剪: stored=%d raw=%d", encoded.stored, len(huge))
	}
	// 裁剪后的内容仍然必须可解码，否则前端会显示"解码失败"。
	if _, err := DecodeLogPayloadBody(encoded.content); err != nil {
		t.Fatalf("裁剪后无法解码: %v", err)
	}
}

func TestLogPayloadWhitelistSemantics(t *testing.T) {
	original := *log_payload_setting.GetLogPayloadSetting()
	t.Cleanup(func() {
		*log_payload_setting.GetLogPayloadSetting() = original
	})

	setting := log_payload_setting.GetLogPayloadSetting()

	// 白名单为空 -> 一律不采集（fail-safe，避免"只开开关"把全站请求存下来）。
	setting.Enabled = true
	setting.Models = ""
	if log_payload_setting.GetSnapshot().IsCaptured("gemini-3.8-flash", "") {
		t.Fatalf("白名单为空时不应采集")
	}

	// 显式 * 才表示全量。
	setting.Models = "*"
	if !log_payload_setting.GetSnapshot().IsCaptured("gemini-3.8-flash", "") {
		t.Fatalf("白名单为 * 时应采集")
	}

	// 前缀匹配。
	setting.Models = "gemini-3.8-flash"
	if !log_payload_setting.GetSnapshot().IsCaptured("gemini-3.8-flash-high", "") {
		t.Fatalf("前缀匹配失败")
	}
	if log_payload_setting.GetSnapshot().IsCaptured("gpt-5.5", "") {
		t.Fatalf("未命中的模型被误采集")
	}

	// 退出开关后不采集。
	setting.Enabled = false
	if log_payload_setting.GetSnapshot().IsCaptured("gemini-3.8-flash", "") {
		t.Fatalf("开关关闭后仍采集")
	}
}

func TestLogPayloadExtractChunkWithSSEPrefix(t *testing.T) {
	// stream_scanner 传进来的是上游原始行，带 `data: ` 前缀。
	// 这是 E2E 里发现的真实回归：不剥离前缀会导致流式正文完全抓不到。
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "openai 带 data 前缀",
			payload: `data: {"choices":[{"index":0,"delta":{"content":"增量"}}]}`,
			want:    "增量",
		},
		{
			name:    "gemini 带 data 前缀",
			payload: `data: {"candidates":[{"content":{"parts":[{"text":"正文"}]}}]}`,
			want:    "正文",
		},
		{
			name:    "claude 带 data 前缀",
			payload: `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"增量"}}`,
			want:    "增量",
		},
		{
			name:    "DONE 前缀行",
			payload: `data: [DONE]`,
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractReplyTextFromChunk([]byte(tc.payload))
			if got != tc.want {
				t.Fatalf("ExtractReplyTextFromChunk(%q) = %q, want %q", tc.payload, got, tc.want)
			}
		})
	}

	// finish_reason 同样要能吃带前缀的分片
	if got := ExtractFinishReason([]byte(`data: {"choices":[{"finish_reason":"stop"}]}`)); got != "stop" {
		t.Fatalf("ExtractFinishReason = %q, want stop", got)
	}
}

func TestLogPayloadOutputVisibility(t *testing.T) {
	original := *log_payload_setting.GetLogPayloadSetting()
	t.Cleanup(func() {
		*log_payload_setting.GetLogPayloadSetting() = original
	})

	setting := log_payload_setting.GetLogPayloadSetting()
	setting.UserVisibleModels = "gemini-4-argon"

	snapshot := log_payload_setting.GetSnapshot()
	if !snapshot.UserCanSeeOutput("gemini-4-argon-2026") {
		t.Fatalf("配置为可见的模型应允许用户查看输出")
	}
	if snapshot.UserCanSeeOutput("gemini-3.8-flash") {
		t.Fatalf("未配置的模型默认应仅管理员可见")
	}

	// 留空 = 全部仅管理员可见。
	setting.UserVisibleModels = ""
	if log_payload_setting.GetSnapshot().UserCanSeeOutput("gemini-4-argon") {
		t.Fatalf("未配置用户可见模型时不应放行")
	}
}
