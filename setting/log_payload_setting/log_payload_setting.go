package log_payload_setting

import (
	"path"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/setting/config"
)

// 使用日志正文留存（Log Payload Retention）配置。
//
// 作用：把指定模型的请求输入与响应输出留存下来，供"使用日志"页面按条查看。
// 输入只有具备审计权限的管理员可见；输出可以通过 UserVisibleModels 指定
// 哪些模型对普通用户可见。保留期以**小时**为单位，过期由后台任务清理。
//
// 该配置通过 config.GlobalConfig 注册后会以 log_payload_setting.<json key>
// 的形式落在 options 表，后台保存后由 updateOptionMap 直接刷新内存，
// 无需重启即可生效。
type LogPayloadSetting struct {
	Enabled           bool   `json:"enabled"`             // 总开关，默认关闭（关闭时采集路径零开销）
	Models            string `json:"models"`              // 采集白名单，逗号分隔，支持 * 通配与前缀匹配；留空表示不采集（fail-safe）
	Mode              string `json:"mode"`                // always（默认）| anomaly | sample | off
	SamplePercent     int    `json:"sample_percent"`      // mode=sample 时的采样比例，1-100
	MaxInputBytes     int    `json:"max_input_bytes"`     // 单条输入缓冲上限，超限截断
	MaxOutputBytes    int    `json:"max_output_bytes"`    // 单条输出缓冲上限，超限截断
	RedactBase64      bool   `json:"redact_base64"`       // 是否把 base64 大块替换为占位符（省空间）
	RetentionHours    int    `json:"retention_hours"`     // 保留小时数，<=0 时回落到默认值
	MaxTotalMB        int64  `json:"max_total_mb"`        // 全局存储预算（MB），超过后停止采集
	UserVisibleModels string `json:"user_visible_models"` // 输出对普通用户可见的模型，其余模型仅管理员可见
	InputRootOnly     bool   `json:"input_root_only"`     // 输入正文仅 root 可见（默认 false = 具备审计权限的管理员也可看）
}

const (
	ModeOff     = "off"
	ModeAlways  = "always"
	ModeAnomaly = "anomaly"
	ModeSample  = "sample"

	// DefaultMaxInputBytes 单条输入默认上限
	DefaultMaxInputBytes = 128 * 1024
	// DefaultMaxOutputBytes 单条输出默认上限
	DefaultMaxOutputBytes = 128 * 1024
	// DefaultRetentionHours 默认保留 7 天
	DefaultRetentionHours = 168
	// DefaultMaxTotalMB 默认全局预算 2GiB
	DefaultMaxTotalMB = 2048
)

var logPayloadSetting = LogPayloadSetting{
	Enabled:           false,
	Models:            "",
	Mode:              ModeAlways,
	SamplePercent:     100,
	MaxInputBytes:     DefaultMaxInputBytes,
	MaxOutputBytes:    DefaultMaxOutputBytes,
	RedactBase64:      true,
	RetentionHours:    DefaultRetentionHours,
	MaxTotalMB:        DefaultMaxTotalMB,
	UserVisibleModels: "",
	InputRootOnly:     false,
}

func init() {
	config.GlobalConfig.Register("log_payload_setting", &logPayloadSetting)
}

// GetLogPayloadSetting 返回注册的配置对象本身（调用方只读）。
func GetLogPayloadSetting() *LogPayloadSetting {
	return &logPayloadSetting
}

// Snapshot 是配置的规范化只读快照，避免热路径反复解析模型列表。
// 注意：Models 为空表示"不采集"，而不是"采集全部"，避免出现
// "只打开了开关、忘了填白名单"就把全站请求都存下来的事故。
// 需要采集全部模型时显式填写 `*`。
type Snapshot struct {
	Enabled        bool
	Mode           string
	SamplePercent  int
	MaxInputBytes  int
	MaxOutputBytes int
	RedactBase64   bool
	RetentionHours int
	MaxTotalBytes  int64
	InputRootOnly  bool

	models      []string
	userVisible []string

	rawModels      string
	rawUserVisible string
}

var (
	snapshotMu    sync.Mutex
	snapshotCache *Snapshot
)

// GetSnapshot 返回当前配置的快照。仅在配置字符串发生变化时重新解析，
// 流式分片逐条调用也不会产生额外分配（直接比对原始配置字符串，不拼接 key）。
func GetSnapshot() Snapshot {
	s := &logPayloadSetting

	snapshotMu.Lock()
	defer snapshotMu.Unlock()

	if snapshotCache != nil &&
		snapshotCache.rawModels == s.Models &&
		snapshotCache.rawUserVisible == s.UserVisibleModels &&
		snapshotCache.Enabled == s.Enabled &&
		snapshotCache.Mode == s.Mode &&
		snapshotCache.SamplePercent == s.SamplePercent &&
		snapshotCache.MaxInputBytes == s.MaxInputBytes &&
		snapshotCache.MaxOutputBytes == s.MaxOutputBytes &&
		snapshotCache.RedactBase64 == s.RedactBase64 &&
		snapshotCache.RetentionHours == s.RetentionHours &&
		snapshotCache.MaxTotalBytes == s.MaxTotalMB &&
		snapshotCache.InputRootOnly == s.InputRootOnly {
		return *snapshotCache
	}

	snap := &Snapshot{
		Enabled:        s.Enabled,
		Mode:           normalizeMode(s.Mode),
		SamplePercent:  clampInt(s.SamplePercent, 1, 100),
		MaxInputBytes:  normalizeBytes(s.MaxInputBytes, DefaultMaxInputBytes),
		MaxOutputBytes: normalizeBytes(s.MaxOutputBytes, DefaultMaxOutputBytes),
		RedactBase64:   s.RedactBase64,
		RetentionHours: normalizeRetention(s.RetentionHours),
		MaxTotalBytes:  normalizeBudgetBytes(s.MaxTotalMB),
		InputRootOnly:  s.InputRootOnly,
		models:         ParseModelList(s.Models),
		userVisible:    ParseModelList(s.UserVisibleModels),
		rawModels:      s.Models,
		rawUserVisible: s.UserVisibleModels,
	}
	snapshotCache = snap
	return *snap
}

// EnabledNow 供调用方在拼接大字符串前短路判断，避免无谓开销。
func EnabledNow() bool {
	return logPayloadSetting.Enabled
}

// IsCaptured 判断某次请求是否需要进入内存缓冲。
// 条件：总开关开启 + 模式不是 off + 命中白名单（白名单为空视为未配置，不采集）。
func (s Snapshot) IsCaptured(model string, upstreamModel string) bool {
	if !s.Enabled || s.Mode == ModeOff {
		return false
	}
	if len(s.models) == 0 {
		return false
	}
	return MatchModelList(s.models, model, upstreamModel)
}

// MatchesModel 仅判断模型是否命中白名单，不检查开关。
func (s Snapshot) MatchesModel(models ...string) bool {
	if len(s.models) == 0 {
		return false
	}
	return MatchModelList(s.models, models...)
}

// UserCanSeeOutput 判断普通用户能否查看该模型的响应输出。
// 未配置时默认全部仅管理员可见（安全默认）。
func (s Snapshot) UserCanSeeOutput(modelName string) bool {
	if len(s.userVisible) == 0 {
		return false
	}
	return MatchModelList(s.userVisible, modelName)
}

// UserCanSeeOutputByModel 是包级别便捷函数，供 model 层收敛日志字段。
func UserCanSeeOutputByModel(modelName string) bool {
	return GetSnapshot().UserCanSeeOutput(modelName)
}

// ParseModelList 解析逗号分隔的模型列表，统一小写并去掉空项。
func ParseModelList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, item := range parts {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		result = append(result, item)
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// MatchModelList 判断 models 中是否有任意一个命中 patterns。
// 规则与 prompt audit 保持一致：精确匹配、* 通配、不带 * 时按前缀匹配。
func MatchModelList(patterns []string, models ...string) bool {
	for _, model := range models {
		model = strings.ToLower(strings.TrimSpace(model))
		if model == "" {
			continue
		}
		for _, pattern := range patterns {
			if pattern == model {
				return true
			}
			if strings.Contains(pattern, "*") {
				if matched, err := path.Match(pattern, model); err == nil && matched {
					return true
				}
				continue
			}
			if strings.HasPrefix(model, pattern) {
				return true
			}
		}
	}
	return false
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ModeOff:
		return ModeOff
	case ModeAnomaly:
		return ModeAnomaly
	case ModeSample:
		return ModeSample
	default:
		return ModeAlways
	}
}

func normalizeBytes(value int, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}

// normalizeRetention 把非法/缺省值兜底成默认保留期。
// 注意：<=0 一律回落到默认值，不允许"0 = 永不清理"，
// 否则一次误填就会让磁盘无声无息涨满。
func normalizeRetention(hours int) int {
	if hours <= 0 {
		return DefaultRetentionHours
	}
	return hours
}

func normalizeBudgetBytes(mb int64) int64 {
	if mb <= 0 {
		return DefaultMaxTotalMB * 1024 * 1024
	}
	return mb * 1024 * 1024
}

func clampInt(value int, min int, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}
