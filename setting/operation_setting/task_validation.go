package operation_setting

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

const taskValidationConfigName = "task_validation_setting"

// TaskValidationSecondsRule configures the allowed seconds values for a task
// validation rule. Mode is either "values" (explicit list) or "range" (min/max
// inclusive).
type TaskValidationSecondsRule struct {
	Mode   string `json:"mode,omitempty"`
	Values []int  `json:"values,omitempty"`
	Min    int    `json:"min,omitempty"`
	Max    int    `json:"max,omitempty"`
}

// TaskValidationRule is a strict request validation rule for task models.
// Scope "channel" applies to every model on the selected channels; scope
// "model" applies to the named model (optionally restricted to channels).
type TaskValidationRule struct {
	ID           string                    `json:"id,omitempty"`
	Scope        string                    `json:"scope"`
	Model        string                    `json:"model,omitempty"`
	Channels     []int                     `json:"channels,omitempty"`
	Enabled      bool                      `json:"enabled"`
	Required     []string                  `json:"required,omitempty"`
	Seconds      TaskValidationSecondsRule `json:"seconds"`
	Resolutions  []string                  `json:"resolutions,omitempty"`
	AspectRatios []string                  `json:"aspect_ratios,omitempty"`
	MaxImages    int                       `json:"max_images,omitempty"`
	MaxAudios    int                       `json:"max_audios,omitempty"`
	MaxVideos    int                       `json:"max_videos,omitempty"`
}

type TaskValidationSetting struct {
	Rules []TaskValidationRule `json:"rules"`
}

var taskValidationSetting = TaskValidationSetting{
	Rules: []TaskValidationRule{},
}

func init() {
	config.GlobalConfig.Register(taskValidationConfigName, &taskValidationSetting)
}

// GetTaskValidationRulesCopy returns a copy safe for read-only callers.
func GetTaskValidationRulesCopy() []TaskValidationRule {
	rules := make([]TaskValidationRule, 0, len(taskValidationSetting.Rules))
	for _, rule := range taskValidationSetting.Rules {
		copied := rule
		copied.Channels = append([]int(nil), rule.Channels...)
		copied.Required = append([]string(nil), rule.Required...)
		copied.Resolutions = append([]string(nil), rule.Resolutions...)
		copied.AspectRatios = append([]string(nil), rule.AspectRatios...)
		copied.Seconds.Values = append([]int(nil), rule.Seconds.Values...)
		rules = append(rules, copied)
	}
	return rules
}

// FindTaskValidationRule returns the most specific matching rule.
//
// Specificity: channel+model (3) > entire channel (2) > model global (1).
// A higher-specificity disabled rule is returned too, so it can act as an
// exception to a broader enabled rule.
func FindTaskValidationRule(channelID int, modelName string) *TaskValidationRule {
	modelName = strings.TrimSpace(modelName)
	var best *TaskValidationRule
	bestScore := 0
	for i := range taskValidationSetting.Rules {
		rule := &taskValidationSetting.Rules[i]
		score := 0
		switch strings.ToLower(strings.TrimSpace(rule.Scope)) {
		case "channel":
			if containsInt(rule.Channels, channelID) {
				score = 2
			}
		case "model":
			if strings.TrimSpace(rule.Model) == modelName {
				if len(rule.Channels) == 0 {
					score = 1
				} else if containsInt(rule.Channels, channelID) {
					score = 3
				}
			}
		}
		// Later rules win on equal specificity, making the UI's list order
		// predictable when there are duplicate entries.
		if score > 0 && score >= bestScore {
			best = rule
			bestScore = score
		}
	}
	return best
}

func containsInt(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// NormalizeTaskValidationSetting trims values and applies safe defaults to
// rules saved through the generic options API.
func NormalizeTaskValidationSetting() {
	normalized := make([]TaskValidationRule, 0, len(taskValidationSetting.Rules))
	for _, rule := range taskValidationSetting.Rules {
		rule.Scope = strings.ToLower(strings.TrimSpace(rule.Scope))
		if rule.Scope != "channel" && rule.Scope != "model" {
			continue
		}
		rule.Model = strings.TrimSpace(rule.Model)
		if rule.Scope == "model" && rule.Model == "" {
			continue
		}
		rule.Channels = normalizeIntList(rule.Channels)
		if rule.Scope == "channel" && len(rule.Channels) == 0 {
			continue
		}
		if rule.ID == "" {
			rule.ID = fmt.Sprintf("rule-%d-%d", len(normalized)+1, len(rule.Channels))
		}
		if len(rule.Required) == 0 {
			rule.Required = []string{"seconds", "resolution", "prompt", "aspect_ratio"}
		}
		rule.Seconds.Mode = strings.ToLower(strings.TrimSpace(rule.Seconds.Mode))
		if rule.Seconds.Mode != "values" && rule.Seconds.Mode != "range" {
			rule.Seconds = TaskValidationSecondsRule{Mode: "range", Min: 5, Max: 15}
		}
		if rule.Seconds.Mode == "range" && rule.Seconds.Min <= 0 && rule.Seconds.Max <= 0 {
			rule.Seconds.Min = 5
			rule.Seconds.Max = 15
		}
		if len(rule.Resolutions) == 0 {
			rule.Resolutions = []string{"480p", "720p", "768p", "1080p", "2k", "4k"}
		}
		if len(rule.AspectRatios) == 0 {
			rule.AspectRatios = []string{"16:9", "9:16"}
		}
		rule.Resolutions = normalizeStringList(rule.Resolutions)
		rule.AspectRatios = normalizeStringList(rule.AspectRatios)
		normalized = append(normalized, rule)
	}
	taskValidationSetting.Rules = normalized
}

func normalizeIntList(values []int) []int {
	seen := make(map[int]bool, len(values))
	result := make([]int, 0, len(values))
	for _, value := range values {
		if value <= 0 || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func normalizeStringList(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}
