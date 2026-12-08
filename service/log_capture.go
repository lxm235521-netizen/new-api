package service

import (
	"math/rand"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"

	"github.com/gin-gonic/gin"
)

// 使用日志正文采集。
//
// 与 prompt audit（JSONL 文件审计）的区别：
//   - 本模块把正文落到数据库表 log_payloads，并绑定 request_id，供"使用日志"页面按条查看；
//   - 输入保存完整请求体（仅管理员可见）；
//   - 输出**只保存模型回复正文**，不保存思考内容与响应信封里的其他参数。
//
// 采集只对白名单命中的模型生效（白名单为空视为未配置，一律不采集），
// 未命中时整个路径只是几个字符串比较，不产生任何分配与 IO。

const (
	contextKeyLogCapture        = "key_log_capture"
	contextKeyLogCaptureChecked = "key_log_capture_checked"
)

type logCapture struct {
	mu sync.Mutex

	snapshot log_payload_setting.Snapshot

	input      []byte
	inputTotal int
	inputTrunc bool

	reply      []byte
	replyTotal int
	replyTrunc bool

	finishReason string
	attempt      int
	finalized    bool

	requestID string
	userId    int
	username  string
	tokenName string
	modelName string
	upstream  string
	channelId int
	isStream  bool
}

// RequestCaptureEnabled 供调用方在拼接大字符串前短路判断。
// prompt audit 与正文留存任一开启即需要读取/采集正文。
func RequestCaptureEnabled() bool {
	return PromptAuditEnabled() || log_payload_setting.EnabledNow()
}

// capturePromptPayload 由 AuditPrompt 调用，把正文同时喂给正文留存采集器。
func capturePromptPayload(c *gin.Context, info *relaycommon.RelayInfo, direction string, payload []byte) {
	if c == nil {
		return
	}
	capture := logCaptureFor(c, info)
	if capture == nil {
		return
	}
	switch direction {
	case PromptAuditDirectionInput:
		capture.setInput(payload)
	case PromptAuditDirectionOutput:
		capture.appendReplyText(ExtractReplyText(payload))
		capture.setFinishReason(ExtractFinishReason(payload))
	case PromptAuditDirectionOutputChunk:
		capture.appendReplyText(ExtractReplyTextFromChunk(payload))
		if reason := ExtractFinishReason(payload); reason != "" {
			capture.setFinishReason(reason)
		}
	}
}

// logCaptureFor 返回当前请求的采集器；未命中白名单时返回 nil。
// 判定结果缓存在 gin.Context 里，流式分片逐条调用也只判一次。
func logCaptureFor(c *gin.Context, info *relaycommon.RelayInfo) *logCapture {
	if value, exists := c.Get(contextKeyLogCapture); exists {
		capture, _ := value.(*logCapture)
		return capture
	}
	if _, checked := c.Get(contextKeyLogCaptureChecked); checked {
		return nil
	}
	c.Set(contextKeyLogCaptureChecked, true)

	snapshot := log_payload_setting.GetSnapshot()
	modelName, upstream := resolveCaptureModelName(c, info)
	if !snapshot.IsCaptured(modelName, upstream) {
		return nil
	}

	capture := &logCapture{
		snapshot:  snapshot,
		requestID: c.GetString(common.RequestIdKey),
		userId:    c.GetInt("id"),
		username:  c.GetString("username"),
		tokenName: c.GetString("token_name"),
		modelName: modelName,
		upstream:  upstream,
		channelId: c.GetInt("channel_id"),
	}
	if info != nil {
		capture.isStream = info.IsStream
	}
	c.Set(contextKeyLogCapture, capture)
	return capture
}

func resolveCaptureModelName(c *gin.Context, info *relaycommon.RelayInfo) (string, string) {
	var modelName, upstream string
	if info != nil {
		modelName = info.OriginModelName
		// ChannelMeta 是内嵌指针，未初始化时不能直接读字段。
		if info.ChannelMeta != nil {
			upstream = info.ChannelMeta.UpstreamModelName
		}
	}
	if modelName == "" && c != nil {
		modelName = c.GetString("original_model")
	}
	return modelName, upstream
}

// setInput 覆盖式写入输入正文。
// 覆盖而不是追加是刻意的：同一个 gin.Context 会被重试循环复用
// （controller/relay.go 的 retry 循环），新的一次输入必然意味着新的一次尝试，
// 必须把上一轮残留的回复正文一起清掉，否则两轮内容会拼成一段不可读的垃圾。
func (lc *logCapture) setInput(payload []byte) {
	lc.mu.Lock()
	defer lc.mu.Unlock()

	lc.input = lc.input[:0]
	lc.inputTotal = 0
	lc.inputTrunc = false
	lc.reply = lc.reply[:0]
	lc.replyTotal = 0
	lc.replyTrunc = false
	lc.finishReason = ""
	lc.attempt++

	maxBytes := lc.snapshot.MaxInputBytes
	lc.inputTotal = len(payload)
	if len(payload) > maxBytes {
		lc.input = append(lc.input, trimIncompleteTrailingRune(payload[:maxBytes])...)
		lc.inputTrunc = true
		return
	}
	lc.input = append(lc.input, payload...)
}

// appendReplyText 追加模型回复正文（已剔除思考内容）。
func (lc *logCapture) appendReplyText(text string) {
	if text == "" {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()

	lc.replyTotal += len(text)
	if len(lc.reply) >= lc.snapshot.MaxOutputBytes {
		lc.replyTrunc = true
		return
	}
	remaining := lc.snapshot.MaxOutputBytes - len(lc.reply)
	if len(text) > remaining {
		lc.reply = append(lc.reply, trimIncompleteTrailingRune([]byte(text[:remaining]))...)
		lc.replyTrunc = true
		return
	}
	lc.reply = append(lc.reply, text...)
}

func (lc *logCapture) setFinishReason(reason string) {
	if reason == "" {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.finishReason = reason
}

// FinalizeLogPayload 在计费日志落库前调用，把正文交给异步写入队列。
// 同时返回需要附加到日志 other 里的小标记（当前不写标记，保留返回签名便于扩展）。
func FinalizeLogPayload(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	lc := popLogCapture(c)
	if lc == nil {
		return
	}
	lc.finalize(info, usage, c.Writer.Status())
}

// FinalizeLogPayloadOnRequestEnd 请求结束时的兜底：
// 覆盖"没有走到计费日志"的路径（直接报错、音频/WS、客户端中断等）。
func FinalizeLogPayloadOnRequestEnd(c *gin.Context) {
	lc := popLogCapture(c)
	if lc == nil {
		return
	}
	lc.finalize(nil, nil, c.Writer.Status())
}

func popLogCapture(c *gin.Context) *logCapture {
	if c == nil {
		return nil
	}
	value, exists := c.Get(contextKeyLogCapture)
	if !exists {
		return nil
	}
	c.Set(contextKeyLogCapture, nil)
	capture, _ := value.(*logCapture)
	if capture == nil {
		return nil
	}
	capture.mu.Lock()
	if capture.finalized {
		capture.mu.Unlock()
		return nil
	}
	capture.finalized = true
	capture.mu.Unlock()
	return capture
}

func (lc *logCapture) finalize(info *relaycommon.RelayInfo, usage *dto.Usage, statusCode int) {
	if info != nil {
		if lc.modelName == "" {
			lc.modelName = info.OriginModelName
		}
		if info.ChannelMeta != nil && lc.upstream == "" {
			lc.upstream = info.ChannelMeta.UpstreamModelName
		}
		lc.isStream = info.IsStream
	}

	lc.mu.Lock()
	finishReason := lc.finishReason
	input := lc.input
	inputTotal := lc.inputTotal
	inputTrunc := lc.inputTrunc
	reply := lc.reply
	replyTotal := lc.replyTotal
	replyTrunc := lc.replyTrunc
	lc.mu.Unlock()

	anomalies := detectReplyAnomalies(replyTotal, usage, finishReason, statusCode)
	if !lc.shouldPersist(anomalies, statusCode) {
		return
	}

	enqueueLogPayload(&logPayloadRecord{
		requestId:      lc.requestID,
		userId:         lc.userId,
		username:       lc.username,
		tokenName:      lc.tokenName,
		modelName:      lc.modelName,
		upstreamModel:  lc.upstream,
		channelId:      lc.channelId,
		isStream:       lc.isStream,
		attempt:        lc.attempt,
		input:          input,
		inputTotal:     inputTotal,
		inputTruncated: inputTrunc,
		reply:          reply,
		replyTotal:     replyTotal,
		replyTruncated: replyTrunc,
		finishReason:   finishReason,
		anomalies:      anomalies,
		redactBase64:   lc.snapshot.RedactBase64,
		maxInputBytes:  lc.snapshot.MaxInputBytes,
		maxOutputBytes: lc.snapshot.MaxOutputBytes,
	})
}

// shouldPersist 决定这一次请求是否需要落库。
func (lc *logCapture) shouldPersist(anomalies []string, statusCode int) bool {
	if lc.requestID == "" {
		// 没有 request_id 就无法与日志行关联，存下来也查不到。
		return false
	}
	if !lc.snapshot.Enabled {
		return false
	}
	switch lc.snapshot.Mode {
	case log_payload_setting.ModeOff:
		return false
	case log_payload_setting.ModeAnomaly:
		return len(anomalies) > 0
	case log_payload_setting.ModeSample:
		percent := lc.snapshot.SamplePercent
		if percent >= 100 {
			return true
		}
		return rand.Intn(100) < percent
	default: // ModeAlways
		return true
	}
}

// detectReplyAnomalies 用很低的成本标记出"值得回看"的请求。
func detectReplyAnomalies(replyBytes int, usage *dto.Usage, finishReason string, statusCode int) []string {
	anomalies := make([]string, 0, 4)
	appendAnomaly := func(code string) {
		for _, existing := range anomalies {
			if existing == code {
				return
			}
		}
		anomalies = append(anomalies, code)
	}

	if statusCode >= 400 {
		appendAnomaly("upstream_error")
	}

	switch finishReason {
	case "length", "max_tokens", "MAX_TOKENS":
		appendAnomaly("length_cut")
	case "content_filter", "SAFETY", "refusal", "BLOCKLIST", "PROHIBITED_CONTENT":
		appendAnomaly("safety_block")
	}

	if usage != nil {
		reasoningTokens := usage.CompletionTokenDetails.ReasoningTokens
		if usage.CompletionTokens > 0 && replyBytes == 0 {
			appendAnomaly("no_reply")
			// 计费了输出 token、却完全没有正文，且这些 token 里包含思考 token，
			// 说明思考过程把输出预算吃光了 —— 这正是用户反馈"没有推理回复"的典型形态。
			if reasoningTokens > 0 {
				appendAnomaly("thinking_only")
			}
		}
	}
	return anomalies
}
