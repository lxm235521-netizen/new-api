package service

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	log_payload_setting "github.com/QuantumNous/new-api/setting/log_payload_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

// 正文的异步写入队列。
//
// 设计约束：
//   - 绝不阻塞中转请求：队列满直接丢弃并计数，宁可丢日志也不拖慢响应；
//   - 压缩在 worker 里做，不占用请求收尾时间；
//   - 批量写入，降低数据库事务次数；
//   - 单条压缩 + base64 后硬上限 60000 字符。MySQL 的 TEXT 上限是 65535
//     **字节**，而 longtext 在 PostgreSQL 里没有对应类型，为了三库通用
//     只能用 TEXT，于是反过来约束写入长度。
const (
	logPayloadQueueSize  = 256
	logPayloadBatchSize  = 100
	logPayloadFlushEvery = 2 * time.Second

	// maxStoredEncodedLen 单列压缩后 base64 的最大字符数（ASCII，字符数即字节数）
	maxStoredEncodedLen = 60000

	// base64RunThreshold 连续 base64 字符达到该长度就替换为占位符
	base64RunThreshold = 4096

	// logPayloadAvgRowBytes 估算平均单行大小，用于把字节预算折算成行数预算。
	// 用行数而不是 SUM(LENGTH()) 作为闸门，是因为后者会把整张表的 TEXT 页
	// 全读一遍，几百万行时足以把 buffer pool 冲干净。
	logPayloadAvgRowBytes = 16 * 1024

	// logPayloadRowCountRefresh 行数预算的校准周期
	logPayloadRowCountRefresh = 10 * time.Minute
)

type logPayloadRecord struct {
	requestId     string
	userId        int
	username      string
	tokenName     string
	modelName     string
	upstreamModel string
	channelId     int
	isStream      bool
	attempt       int

	input          []byte
	inputTotal     int
	inputTruncated bool

	reply          []byte
	replyTotal     int
	replyTruncated bool

	finishReason string
	anomalies    []string

	redactBase64   bool
	maxInputBytes  int
	maxOutputBytes int
}

var (
	logPayloadQueue     chan *logPayloadRecord
	logPayloadStartOnce sync.Once

	logPayloadDropped  atomic.Int64
	logPayloadRowCount atomic.Int64
)

// StartLogPayloadWriter 启动异步写入与预算校准。
// 进程启动时调用一次；enqueue 内部也会惰性兜底启动。
func StartLogPayloadWriter() {
	logPayloadStartOnce.Do(startLogPayloadWriter)
}

func startLogPayloadWriter() {
	logPayloadQueue = make(chan *logPayloadRecord, logPayloadQueueSize)
	gopool.Go(logPayloadWriterLoop)
	gopool.Go(logPayloadRowCountRefreshLoop)
}

func logPayloadWriterLoop() {
	ticker := time.NewTicker(logPayloadFlushEvery)
	defer ticker.Stop()

	batch := make([]*model.LogPayload, 0, logPayloadBatchSize)

	flush := func() {
		if len(batch) == 0 {
			return
		}
		rows := batch
		batch = make([]*model.LogPayload, 0, logPayloadBatchSize)
		if err := model.CreateLogPayloadBatch(rows); err != nil {
			common.SysError("failed to write log payloads: " + err.Error())
			return
		}
		logPayloadRowCount.Add(int64(len(rows)))
	}

	for {
		select {
		case record := <-logPayloadQueue:
			if row := buildLogPayloadRow(record); row != nil {
				batch = append(batch, row)
			}
			if len(batch) >= logPayloadBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func logPayloadRowCountRefreshLoop() {
	for {
		refreshLogPayloadRowCount()
		time.Sleep(logPayloadRowCountRefresh)
	}
}

func refreshLogPayloadRowCount() {
	count, err := model.CountLogPayloads()
	if err != nil {
		common.SysError("failed to count log payloads: " + err.Error())
		return
	}
	logPayloadRowCount.Store(count)
}

// AdjustLogPayloadRowCount 供清理任务回写删除的行数。
func AdjustLogPayloadRowCount(delta int64) {
	if delta == 0 {
		return
	}
	logPayloadRowCount.Add(-delta)
}

func enqueueLogPayload(record *logPayloadRecord) {
	if record == nil {
		return
	}
	StartLogPayloadWriter()
	if logPayloadBudgetExceeded() {
		logPayloadDropped.Add(1)
		return
	}
	select {
	case logPayloadQueue <- record:
	default:
		// 队列满：丢弃并计数。绝不在请求路径上阻塞或等待。
		logPayloadDropped.Add(1)
	}
}

func logPayloadBudgetExceeded() bool {
	snapshot := log_payload_setting.GetSnapshot()
	if snapshot.MaxTotalBytes <= 0 {
		return false
	}
	maxRows := snapshot.MaxTotalBytes / logPayloadAvgRowBytes
	if maxRows <= 0 {
		return false
	}
	return logPayloadRowCount.Load() >= maxRows
}

func buildLogPayloadRow(record *logPayloadRecord) *model.LogPayload {
	if record == nil || record.requestId == "" {
		return nil
	}
	input := encodeLogPayloadBody(record.input, record.redactBase64)
	reply := encodeLogPayloadBody(record.reply, record.redactBase64)

	summary := make(map[string]any, 4)
	if record.finishReason != "" {
		summary["finish_reason"] = record.finishReason
	}
	if len(record.anomalies) > 0 {
		summary["anomalies"] = record.anomalies
	}
	if record.replyTotal > 0 {
		summary["reply_bytes"] = record.replyTotal
	}
	summaryBytes, err := common.Marshal(summary)
	if err != nil {
		summaryBytes = []byte("{}")
	}

	return &model.LogPayload{
		RequestId:       record.requestId,
		CreatedAt:       common.GetTimestamp(),
		UserId:          record.userId,
		Username:        record.username,
		TokenName:       record.tokenName,
		ModelName:       record.modelName,
		UpstreamModel:   record.upstreamModel,
		ChannelId:       record.channelId,
		IsStream:        record.isStream,
		Attempt:         record.attempt,
		InputBytes:      record.inputTotal,
		InputStored:     input.stored,
		InputTruncated:  record.inputTruncated || input.truncated,
		InputBody:       input.content,
		OutputBytes:     record.replyTotal,
		OutputStored:    reply.stored,
		OutputTruncated: record.replyTruncated || reply.truncated,
		OutputBody:      reply.content,
		Compression:     "gzip+base64",
		Summary:         string(summaryBytes),
	}
}

type encodedLogPayloadBody struct {
	content   string
	stored    int
	truncated bool
}

// encodeLogPayloadBody 压缩 + base64，并保证结果不超过 maxStoredEncodedLen。
// gzip 的压缩率不可预知，所以超限时按比例缩短原文后重试，直到能放进 TEXT 列。
func encodeLogPayloadBody(raw []byte, redactBase64 bool) encodedLogPayloadBody {
	if len(raw) == 0 {
		return encodedLogPayloadBody{}
	}
	data := raw
	if redactBase64 {
		data = redactBase64Runs(data, base64RunThreshold)
	}
	truncated := len(data) < len(raw)

	for {
		encoded := gzipBase64(data)
		if len(encoded) <= maxStoredEncodedLen || len(data) <= 512 {
			return encodedLogPayloadBody{
				content:   encoded,
				stored:    len(data),
				truncated: truncated,
			}
		}
		next := len(data) * 3 / 4
		data = trimIncompleteTrailingRune(data[:next])
		truncated = true
	}
}

func gzipBase64(data []byte) string {
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	_, _ = writer.Write(data)
	_ = writer.Close()
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

// DecodeLogPayloadBody 还原正文，供读取接口使用。
func DecodeLogPayloadBody(content string) ([]byte, error) {
	if content == "" {
		return nil, nil
	}
	compressed, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return nil, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	// 限制解压上限，避免异常数据造成内存放大。
	return io.ReadAll(io.LimitReader(reader, 8<<20))
}

func isBase64Char(ch byte) bool {
	switch {
	case ch >= 'A' && ch <= 'Z':
		return true
	case ch >= 'a' && ch <= 'z':
		return true
	case ch >= '0' && ch <= '9':
		return true
	case ch == '+' || ch == '/' || ch == '=':
		return true
	}
	return false
}

// RedactBase64Runs 把连续的大段 base64 内容替换为占位符。
//
// 一个带 4 张图片的请求，base64 之后可以到十几 MB，单条就能把表撑爆。
// 这里不用正则，只是按"连续 base64 字符长度"判断，识别
// `data:image/png;base64,xxxx` 与 Gemini 的 `"data":"xxxx"` 两种形态。
func redactBase64Runs(data []byte, minRun int) []byte {
	if len(data) < minRun {
		return data
	}
	result := make([]byte, 0, len(data))
	index := 0
	for index < len(data) {
		if isBase64Char(data[index]) {
			end := index
			for end < len(data) && isBase64Char(data[end]) {
				end++
			}
			if end-index >= minRun {
				result = append(result, fmt.Sprintf("<omitted %d bytes of base64>", end-index)...)
			} else {
				result = append(result, data[index:end]...)
			}
			index = end
			continue
		}
		result = append(result, data[index])
		index++
	}
	return result
}

// LogPayloadQueueStats 暴露队列运行状态，便于排查"为什么没存下来"。
func LogPayloadQueueStats() map[string]int64 {
	return map[string]int64{
		"queued":   int64(len(logPayloadQueue)),
		"dropped":  logPayloadDropped.Load(),
		"rows":     logPayloadRowCount.Load(),
		"capacity": logPayloadQueueSize,
	}
}
