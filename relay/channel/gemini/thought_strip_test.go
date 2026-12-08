package gemini

import (
	"bytes"
	"testing"

	"github.com/tidwall/gjson"
)

func TestStripThoughtParts(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "丢弃 thought 保留正文",
			input: `{"candidates":[{"content":{"parts":[{"text":"思考摘要","thought":true},{"text":"你好！"}],"role":"model"},"index":0}],"modelVersion":"gemini-3.8-flash"}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"你好！"}],"role":"model"},"index":0}],"modelVersion":"gemini-3.8-flash"}`,
		},
		{
			name:  "全部是 thought 时 parts 变空数组",
			input: `{"candidates":[{"content":{"parts":[{"text":"只有思考","thought":true}]},"index":0}]}`,
			want:  `{"candidates":[{"content":{"parts":[]},"index":0}]}`,
		},
		{
			name:  "多个 thought 交错",
			input: `{"candidates":[{"content":{"parts":[{"text":"a","thought":true},{"text":"b"},{"text":"c","thought":true},{"text":"d"}]}}]}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"b"},{"text":"d"}]}}]}`,
		},
		{
			name:  "thought=false 的 part 保留",
			input: `{"candidates":[{"content":{"parts":[{"text":"正文","thought":false}]}}]}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"正文","thought":false}]}}]}`,
		},
		{
			name:  "多个 candidate 各自过滤",
			input: `{"candidates":[{"content":{"parts":[{"text":"t1","thought":true},{"text":"x"}]}},{"content":{"parts":[{"text":"y"},{"text":"t2","thought":true}]}}]}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"x"}]}},{"content":{"parts":[{"text":"y"}]}}]}`,
		},
		{
			name:  "保留 finishReason 与 usageMetadata",
			input: `{"candidates":[{"content":{"parts":[{"text":"t","thought":true},{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":120,"thoughtsTokenCount":38}}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":120,"thoughtsTokenCount":38}}`,
		},
		{
			name:  "无 thought 字段时原样返回",
			input: `{"candidates":[{"content":{"parts":[{"text":"普通回复"}]}}]}`,
			want:  `{"candidates":[{"content":{"parts":[{"text":"普通回复"}]}}]}`,
		},
		{
			name:  "OpenAI 报文不受影响",
			input: `{"choices":[{"delta":{"content":"hi","reasoning_content":"thinking"}}]}`,
			want:  `{"choices":[{"delta":{"content":"hi","reasoning_content":"thinking"}}]}`,
		},
		{
			name:  "非 JSON 原样返回",
			input: `not-json`,
			want:  `not-json`,
		},
		{
			name:  "空串原样返回",
			input: ``,
			want:  ``,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(stripThoughtParts([]byte(tc.input)))
			if got != tc.want {
				t.Fatalf("stripThoughtParts()\n got=%q\nwant=%q", got, tc.want)
			}
			// 只要原输入是合法 JSON，输出也必须是合法 JSON
			if gjson.Valid(tc.input) && tc.input != "" && !gjson.Valid(got) {
				t.Fatalf("输出不是合法 JSON: %q", got)
			}
		})
	}
}

func TestStripThoughtPartsNoAllocationWhenNoThought(t *testing.T) {
	data := []byte(`{"candidates":[{"content":{"parts":[{"text":"普通回复"}]}}]}`)
	got := stripThoughtParts(data)
	if len(got) == 0 || &got[0] != &data[0] {
		t.Fatalf("无 thought 时应直接返回原切片，不做拷贝")
	}
}

func TestStripThoughtPartsString(t *testing.T) {
	// 真实调用路径：StreamScannerHandler 已剥离 `data: ` 前缀，回调拿到的是纯 JSON。
	withThought := `{"candidates":[{"content":{"parts":[{"text":"t","thought":true},{"text":"正文"}]}}]}`
	want := `{"candidates":[{"content":{"parts":[{"text":"正文"}]}}]}`
	if got := stripThoughtPartsString(withThought); got != want {
		t.Fatalf("stripThoughtPartsString()\n got=%q\nwant=%q", got, want)
	}

	plain := `{"candidates":[{"content":{"parts":[{"text":"正文"}]}}]}`
	if got := stripThoughtPartsString(plain); got != plain {
		t.Fatalf("无 thought 时应原样返回")
	}

	if got := stripThoughtPartsString(""); got != "" {
		t.Fatalf("空串应原样返回")
	}
}

func TestStripThoughtPartsKeepsUnknownFields(t *testing.T) {
	input := `{"candidates":[{"content":{"parts":[{"text":"t","thought":true},{"text":"正文","thoughtSignature":"sig"}]},"citationMetadata":{"citationSources":[]}}],"unknownField":{"a":1}}`
	got := stripThoughtParts([]byte(input))
	if !bytes.Contains(got, []byte(`"thoughtSignature":"sig"`)) {
		t.Fatalf("未知字段/签名被误删: %s", got)
	}
	if !bytes.Contains(got, []byte(`"unknownField":{"a":1}`)) {
		t.Fatalf("顶层未知字段被误删: %s", got)
	}
	if bytes.Contains(got, []byte(`"text":"t"`)) {
		t.Fatalf("思考片段未被删除: %s", got)
	}
}
