package service

import (
	"fmt"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

var defaultTaskValidationRequired = []string{"seconds", "resolution", "prompt", "aspect_ratio"}

// ValidateTaskRequestParameters enforces an optional strict validation rule on
// a task request. Rules are configured per model or per channel and only
// configured models/channels are affected.
//
// The returned errors are intentionally Chinese and name the exact parameter,
// because they are shown directly to API callers.
func ValidateTaskRequestParameters(c *gin.Context, info *relaycommon.RelayInfo, modelName string) error {
	if info == nil {
		return nil
	}
	rule := operation_setting.FindTaskValidationRule(info.ChannelId, modelName)
	if rule == nil || !rule.Enabled {
		return nil
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return err
	}

	required := rule.Required
	if len(required) == 0 {
		required = defaultTaskValidationRequired
	}

	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("缺少必填参数 model（模型名称）")
	}

	if isTaskFieldRequired(required, "seconds") {
		if err := validateTaskSeconds(req, rule); err != nil {
			return err
		}
	}
	if isTaskFieldRequired(required, "resolution") {
		if err := validateTaskResolution(req, rule); err != nil {
			return err
		}
	}
	if isTaskFieldRequired(required, "prompt") && strings.TrimSpace(req.Prompt) == "" {
		return fmt.Errorf("缺少必填参数 prompt（提示词）")
	}
	if isTaskFieldRequired(required, "aspect_ratio") {
		if err := validateTaskAspectRatio(req, rule); err != nil {
			return err
		}
	}
	if err := validateTaskArray("images", req.Images, rule.MaxImages); err != nil {
		return err
	}
	if err := validateTaskArray("audios", req.Audios, rule.MaxAudios); err != nil {
		return err
	}
	if err := validateTaskArray("videos", req.Videos, rule.MaxVideos); err != nil {
		return err
	}
	return nil
}

func isTaskFieldRequired(required []string, field string) bool {
	for _, item := range required {
		if strings.EqualFold(strings.TrimSpace(item), field) {
			return true
		}
	}
	return false
}

func validateTaskSeconds(req relaycommon.TaskSubmitReq, rule *operation_setting.TaskValidationRule) error {
	rawSeconds := strings.TrimSpace(req.Seconds)
	if rawSeconds == "" {
		if req.Duration > 0 {
			return fmt.Errorf("缺少必填参数 seconds（秒数）；检测到 duration=%d，本模型必须使用 seconds 字段", req.Duration)
		}
		return fmt.Errorf("缺少必填参数 seconds（秒数）")
	}
	seconds, err := strconv.Atoi(rawSeconds)
	if err != nil || seconds <= 0 {
		return fmt.Errorf("参数 seconds 必须是整数秒，当前值：%s", rawSeconds)
	}

	secondsRule := rule.Seconds
	switch strings.ToLower(strings.TrimSpace(secondsRule.Mode)) {
	case "values":
		if len(secondsRule.Values) > 0 && !intInList(seconds, secondsRule.Values) {
			return fmt.Errorf("参数 seconds 不支持 %d，仅支持：%s", seconds, formatIntList(secondsRule.Values))
		}
	case "range":
		minSeconds := secondsRule.Min
		maxSeconds := secondsRule.Max
		if minSeconds <= 0 {
			minSeconds = 1
		}
		if maxSeconds > 0 && (seconds < minSeconds || seconds > maxSeconds) {
			return fmt.Errorf("参数 seconds 超出允许范围（%d–%d 秒），当前值：%d", minSeconds, maxSeconds, seconds)
		}
	}
	return nil
}

func validateTaskResolution(req relaycommon.TaskSubmitReq, rule *operation_setting.TaskValidationRule) error {
	rawResolution := strings.TrimSpace(req.Resolution)
	allowed := rule.Resolutions
	allowedText := formatStringList(allowed)
	if rawResolution == "" {
		if allowedText != "" {
			return fmt.Errorf("缺少必填参数 resolution（分辨率），可选值：%s", allowedText)
		}
		return fmt.Errorf("缺少必填参数 resolution（分辨率）")
	}
	if len(allowed) == 0 {
		return nil
	}
	normalized := billing_setting.NormalizeResolutionKey(rawResolution)
	for _, item := range allowed {
		if billing_setting.NormalizeResolutionKey(item) == normalized {
			return nil
		}
	}
	return fmt.Errorf("参数 resolution 不支持 %s，可选值：%s", rawResolution, allowedText)
}

func validateTaskAspectRatio(req relaycommon.TaskSubmitReq, rule *operation_setting.TaskValidationRule) error {
	rawAspectRatio := strings.TrimSpace(req.AspectRatio)
	allowed := rule.AspectRatios
	allowedText := formatStringList(allowed)
	if rawAspectRatio == "" {
		if allowedText != "" {
			return fmt.Errorf("缺少必填参数 aspect_ratio（比例），可选值：%s", allowedText)
		}
		return fmt.Errorf("缺少必填参数 aspect_ratio（比例）")
	}
	if len(allowed) == 0 {
		return nil
	}
	for _, item := range allowed {
		if strings.EqualFold(strings.TrimSpace(item), rawAspectRatio) {
			return nil
		}
	}
	return fmt.Errorf("参数 aspect_ratio 不支持 %s，可选值：%s", rawAspectRatio, allowedText)
}

func validateTaskArray(name string, values []string, max int) error {
	if max > 0 && len(values) > max {
		return fmt.Errorf("参数 %s 最多允许 %d 个，当前：%d 个", name, max, len(values))
	}
	for index, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("参数 %s 第 %d 个元素不能为空", name, index+1)
		}
	}
	return nil
}

func intInList(value int, values []int) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func formatIntList(values []int) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.Itoa(value))
	}
	return strings.Join(parts, "、")
}

func formatStringList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, "、")
}
