package service

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

var (
	defaultTaskValidationRequired = []string{"seconds", "resolution", "prompt", "aspect_ratio"}
	taskAspectRatioPattern        = regexp.MustCompile(`^[1-9][0-9]*:[1-9][0-9]*$`)
	strictTaskResolutions         = []string{"480p", "720p", "768p", "1080p", "2k", "4k"}
)

// ValidateTaskRequestParameters enforces an optional strict validation rule on
// a task request. Rules are configured per model or per channel and only
// configured models/channels are affected.
//
// Parameter names are canonical: seconds, resolution, prompt, aspect_ratio,
// images, audios, videos. Legacy aliases such as duration/size/image are
// rejected with a Chinese message when a rule is active.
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
		if err := validateTaskSeconds(req); err != nil {
			return err
		}
	}
	if isTaskFieldRequired(required, "resolution") {
		if err := validateTaskResolution(req); err != nil {
			return err
		}
	}
	if isTaskFieldRequired(required, "prompt") && !req.HasPrompt() {
		return fmt.Errorf("缺少必填参数 prompt（提示词）")
	}
	if isTaskFieldRequired(required, "aspect_ratio") {
		if err := validateTaskAspectRatio(req); err != nil {
			return err
		}
	}
	if err := validateTaskLegacyAliases(req); err != nil {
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

func validateTaskSeconds(req relaycommon.TaskSubmitReq) error {
	rawSeconds := strings.TrimSpace(req.Seconds)
	if rawSeconds == "" {
		if req.Duration > 0 {
			return fmt.Errorf("参数名 duration 不正确，请使用 seconds（秒数）；当前 duration=%d", req.Duration)
		}
		return fmt.Errorf("缺少必填参数 seconds（秒数）")
	}
	seconds, err := strconv.Atoi(rawSeconds)
	if err != nil || seconds < 1 {
		return fmt.Errorf("参数 seconds 必须是大于等于 1 的整数，不能是小数或负数，当前值：%s", rawSeconds)
	}
	return nil
}

func validateTaskResolution(req relaycommon.TaskSubmitReq) error {
	rawResolution := strings.TrimSpace(req.Resolution)
	if rawResolution == "" {
		if strings.TrimSpace(req.Size) != "" {
			return fmt.Errorf("参数名 size 不正确，请使用 resolution（分辨率）；当前 size=%s", req.Size)
		}
		return fmt.Errorf("缺少必填参数 resolution（分辨率），可选值：%s", formatStringList(strictTaskResolutions))
	}
	if strings.TrimSpace(req.Size) != "" {
		return fmt.Errorf("参数名 size 不正确，请使用 resolution（分辨率）")
	}
	normalized := strings.ToLower(rawResolution)
	for _, allowed := range strictTaskResolutions {
		if normalized == allowed {
			return nil
		}
	}
	return fmt.Errorf("参数 resolution 不支持 %s，可选值：%s", rawResolution, formatStringList(strictTaskResolutions))
}

func validateTaskAspectRatio(req relaycommon.TaskSubmitReq) error {
	rawAspectRatio := strings.TrimSpace(req.AspectRatio)
	if rawAspectRatio == "" {
		return fmt.Errorf("缺少必填参数 aspect_ratio（比例），格式必须是 x:x，例如 16:9")
	}
	if !taskAspectRatioPattern.MatchString(rawAspectRatio) {
		return fmt.Errorf("参数 aspect_ratio 格式不正确，必须是 x:x（例如 16:9），当前值：%s", rawAspectRatio)
	}
	return nil
}

func validateTaskLegacyAliases(req relaycommon.TaskSubmitReq) error {
	if strings.TrimSpace(req.Mode) != "" {
		return fmt.Errorf("参数名 mode 不正确，严格模式只支持 model、seconds、resolution、prompt、aspect_ratio、images、audios、videos")
	}
	if strings.TrimSpace(req.Image) != "" && len(req.Images) == 0 {
		return fmt.Errorf("参数名 image 不正确，请使用 images（参考图片数组）")
	}
	if strings.TrimSpace(req.InputReference) != "" && len(req.Images) == 0 {
		return fmt.Errorf("参数名 input_reference 不正确，请使用 images（参考图片数组）")
	}
	return nil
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
