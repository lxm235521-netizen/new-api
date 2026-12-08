package service

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

// 从上游响应里只抽取"回复正文"。
//
// 日志正文留存只需要模型真正回复给用户的文本，不需要：
//   - 思考内容（Gemini 的 thought part、OpenAI 的 reasoning_content、Claude 的 thinking block）
//   - 响应信封里的其余参数（id / model / modelVersion / usage / safetyRatings ...）
//
// 上游协议可能是 OpenAI Chat Completions、Gemini generateContent、
// Claude Messages，或 OpenAI Responses，且同一个请求可能是非流式整体响应，
// 也可能是流式分片。这里按报文特征自动识别协议，避免依赖渠道类型，
// 从而对"OpenAI 客户端 + Gemini 上游"这类转换场景同样有效。

// pipePayload 去掉 SSE 行可能带的 "data:" 前缀。
// stream_scanner 传进来的是上游原始行（如 `data: {...}`），
// 而正文抽取需要的是纯 JSON 片段。
func pipePayload(payload []byte) []byte {
	data := bytes.TrimSpace(payload)
	if bytes.HasPrefix(data, []byte("data:")) {
		data = bytes.TrimSpace(data[len("data:"):])
	}
	return data
}

// ExtractReplyText 从一段非流式上游响应体里抽取回复正文。
func ExtractReplyText(payload []byte) string {
	data := pipePayload(payload)
	if len(data) == 0 || data[0] != '{' {
		return ""
	}
	root := gjson.ParseBytes(data)

	if candidates := root.Get("candidates"); candidates.IsArray() {
		return geminiReplyText(candidates)
	}
	if choices := root.Get("choices"); choices.IsArray() {
		return openAIReplyText(choices)
	}
	if content := root.Get("content"); content.IsArray() {
		return claudeReplyText(content)
	}
	if output := root.Get("output"); output.IsArray() {
		return responsesReplyText(output)
	}
	// 错误响应：把上游错误信息作为正文返回，便于排查"为什么没有回复"。
	if msg := root.Get("error.message"); msg.Exists() && msg.String() != "" {
		return "[upstream error] " + msg.String()
	}
	return ""
}

// ExtractReplyTextFromChunk 从一行流式分片（SSE 的 data 段）里抽取增量回复正文。
func ExtractReplyTextFromChunk(payload []byte) string {
	data := pipePayload(payload)
	if len(data) == 0 || data[0] != '{' {
		return ""
	}
	root := gjson.ParseBytes(data)

	if candidates := root.Get("candidates"); candidates.IsArray() {
		// Gemini 的流式与非流式报文结构一致。
		return geminiReplyText(candidates)
	}
	if choices := root.Get("choices"); choices.IsArray() {
		return openAIChunkText(choices)
	}

	eventType := root.Get("type").String()
	switch eventType {
	case "content_block_delta":
		if root.Get("delta.type").String() != "text_delta" {
			return ""
		}
		return root.Get("delta.text").String()
	case "response.output_text.delta":
		return root.Get("delta").String()
	}

	if content := root.Get("content"); content.IsArray() {
		return claudeReplyText(content)
	}
	if output := root.Get("output"); output.IsArray() {
		return responsesReplyText(output)
	}
	return ""
}

// ExtractFinishReason 抽取结束原因，用于标记"被截断/被安全过滤"。
// 只取一个短字符串，不属于"其他参数"的留存范畴，但它是区分
// "模型根本没回复" 和 "回复被 max_tokens 截断" 的关键信息。
func ExtractFinishReason(payload []byte) string {
	data := pipePayload(payload)
	if len(data) == 0 || data[0] != '{' {
		return ""
	}
	root := gjson.ParseBytes(data)

	for _, path := range []string{
		"choices.0.finish_reason",
		"candidates.0.finishReason",
		"delta.stop_reason",
		"stop_reason",
		"response.status",
	} {
		if value := root.Get(path); value.Exists() && value.String() != "" && value.String() != "<nil>" {
			return value.String()
		}
	}
	return ""
}

func geminiReplyText(candidates gjson.Result) string {
	var builder strings.Builder
	candidates.ForEach(func(_, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			// thought=true 的是思考内容，按需求不记录。
			if part.Get("thought").Bool() {
				return true
			}
			// 内联图片/音频（inlineData）与函数调用不属于正文，跳过。
			if part.Get("inlineData").Exists() || part.Get("functionCall").Exists() {
				return true
			}
			builder.WriteString(part.Get("text").String())
			return true
		})
		return true
	})
	return builder.String()
}

func openAIReplyText(choices gjson.Result) string {
	var builder strings.Builder
	choices.ForEach(func(_, choice gjson.Result) bool {
		builder.WriteString(openAIContentText(choice.Get("message.content")))
		return true
	})
	return builder.String()
}

func openAIChunkText(choices gjson.Result) string {
	var builder strings.Builder
	choices.ForEach(func(_, choice gjson.Result) bool {
		builder.WriteString(openAIContentText(choice.Get("delta.content")))
		return true
	})
	return builder.String()
}

// openAIContentText 处理 content 的两种形态：纯字符串，或分段数组
// （[{"type":"text","text":"..."}]）。reasoning_content 不在这里，天然被排除。
func openAIContentText(content gjson.Result) string {
	if !content.Exists() {
		return ""
	}
	if content.Type == gjson.String {
		return content.String()
	}
	if content.IsArray() {
		var builder strings.Builder
		content.ForEach(func(_, part gjson.Result) bool {
			partType := part.Get("type").String()
			if partType == "" || partType == "text" {
				builder.WriteString(part.Get("text").String())
			}
			return true
		})
		return builder.String()
	}
	if content.IsObject() {
		return content.Get("text").String()
	}
	return ""
}

func claudeReplyText(content gjson.Result) string {
	var builder strings.Builder
	content.ForEach(func(_, block gjson.Result) bool {
		// 只取 text block，thinking / redacted_thinking / tool_use 全部跳过。
		if block.Get("type").String() != "text" {
			return true
		}
		builder.WriteString(block.Get("text").String())
		return true
	})
	return builder.String()
}

func responsesReplyText(output gjson.Result) string {
	var builder strings.Builder
	output.ForEach(func(_, item gjson.Result) bool {
		item.Get("content").ForEach(func(_, part gjson.Result) bool {
			if part.Get("type").String() != "output_text" {
				return true
			}
			builder.WriteString(part.Get("text").String())
			return true
		})
		return true
	})
	return builder.String()
}
