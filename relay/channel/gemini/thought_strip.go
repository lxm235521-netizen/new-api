package gemini

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

// Gemini 原生响应里的思考摘要过滤。
//
// 背景：部分第三方 Gemini 兼容上游即使请求里写了 includeThoughts=false，
// 仍然会返回 thought=true 的 part（思考摘要）。原生 Gemini 通道是**原样透传**
// 上游报文的，客户端如果把 candidates[].content.parts[] 里的 text 直接拼接，
// 就会把思考摘要当成回复正文显示在开头。
//
// 这里提供定点删除：只把 thought=true 的 part 从 parts 数组里摘掉，
// 其余字节保持原样（不重新序列化整个报文），从而：
//   - 保留字段顺序与未知字段，不破坏客户端兼容性；
//   - 不改变 token 统计、finishReason、usageMetadata 等任何其他数据。
//
// 由渠道设置 strip_gemini_thoughts 控制，默认关闭。

// jsonReplacement 表示一次原文替换。
type jsonReplacement struct {
	start int
	end   int
	text  []byte
}

// stripThoughtParts 移除 Gemini 响应中 thought=true 的 part。
// 未发生修改时直接返回传入的切片（不分配）。
func stripThoughtParts(data []byte) []byte {
	// 快速路径：绝大多数分片不含 thought 字段，避免任何解析开销。
	if len(data) == 0 || !bytes.Contains(data, []byte("thought")) {
		return data
	}

	candidates := gjson.GetBytes(data, "candidates")
	if !candidates.IsArray() {
		return data
	}

	replacements := make([]jsonReplacement, 0, 2)
	candidates.ForEach(func(_, candidate gjson.Result) bool {
		parts := candidate.Get("content.parts")
		if !parts.IsArray() {
			return true
		}

		kept := make([]string, 0, 4)
		changed := false
		parts.ForEach(func(_, part gjson.Result) bool {
			if part.Get("thought").Bool() {
				changed = true
				return true
			}
			kept = append(kept, part.Raw)
			return true
		})
		if !changed {
			return true
		}
		replacements = append(replacements, jsonReplacement{
			start: parts.Index,
			end:   parts.Index + len(parts.Raw),
			text:  []byte("[" + strings.Join(kept, ",") + "]"),
		})
		return true
	})

	if len(replacements) == 0 {
		return data
	}

	var builder bytes.Buffer
	builder.Grow(len(data))
	cursor := 0
	for _, replacement := range replacements {
		// 位置异常时放弃该次替换，宁可少过滤也不要产出坏报文。
		if replacement.start < cursor || replacement.end > len(data) {
			continue
		}
		builder.Write(data[cursor:replacement.start])
		builder.Write(replacement.text)
		cursor = replacement.end
	}
	builder.Write(data[cursor:])

	if builder.Len() == 0 {
		return data
	}
	return builder.Bytes()
}

// stripThoughtPartsString 是流式场景的字符串版本。
// 不含 thought 时零分配直接返回原串。
func stripThoughtPartsString(data string) string {
	if !strings.Contains(data, "thought") {
		return data
	}
	return string(stripThoughtParts([]byte(data)))
}
