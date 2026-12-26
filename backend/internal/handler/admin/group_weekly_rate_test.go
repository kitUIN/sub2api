package admin

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWeeklyRateConfigRequest(t *testing.T) {
	var update UpdateGroupRequest
	require.NoError(t, json.Unmarshal([]byte(`{"weekly_rate_mode":"weekend"}`), &update))
	require.Nil(t, update.WeeklyRateConfig)
	require.NoError(t, json.Unmarshal([]byte(`{"weekly_rate_config":{"night_percent":0,"fade_hours":null}}`), &update))
	require.Zero(t, update.WeeklyRateConfig.NightPercent)
	require.Negative(t, update.WeeklyRateConfig.WeekendPercent)
	require.Negative(t, update.WeeklyRateConfig.FadeHours)
	config := service.WeeklyRateConfig{MinMultiplier: 0.2, MaxMultiplier: 2, Sensitivity: 1}
	raw, err := json.Marshal(map[string]any{"weekly_rate_config": config})
	require.NoError(t, err)
	var create CreateGroupRequest
	require.NoError(t, json.Unmarshal(raw, &create))
	require.Equal(t, config, service.WeeklyRateConfig(*create.WeeklyRateConfig))
}
