package operation_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func TestTaskValidationSettingUpdate(t *testing.T) {
	oldRules := taskValidationSetting.Rules
	defer func() { taskValidationSetting.Rules = oldRules }()

	err := config.UpdateConfigFromMap(&taskValidationSetting, map[string]string{
		"rules": `[{"id":"r1","scope":"channel","channels":[219],"enabled":true,"required":["seconds","resolution","prompt","aspect_ratio"],"seconds":{"mode":"range","min":5,"max":15},"resolutions":["480p","768p"],"aspect_ratios":["16:9"]}]`,
	})
	require.NoError(t, err)
	NormalizeTaskValidationSetting()

	rule := FindTaskValidationRule(219, "anything")
	require.NotNil(t, rule)
	require.Equal(t, "r1", rule.ID)
	require.True(t, rule.Enabled)
	require.Equal(t, 5, rule.Seconds.Min)

	require.Nil(t, FindTaskValidationRule(220, "anything"))
}

func TestTaskValidationRuleException(t *testing.T) {
	oldRules := taskValidationSetting.Rules
	defer func() { taskValidationSetting.Rules = oldRules }()

	taskValidationSetting.Rules = []TaskValidationRule{
		{ID: "channel", Scope: "channel", Channels: []int{219}, Enabled: true},
		{ID: "exception", Scope: "model", Model: "m", Channels: []int{219}, Enabled: false},
	}

	rule := FindTaskValidationRule(219, "m")
	require.NotNil(t, rule)
	require.Equal(t, "exception", rule.ID)
	require.False(t, rule.Enabled)
}
