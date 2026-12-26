package dto

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWeeklyRatePublicAndAdminViews(t *testing.T) {
	group := &service.Group{ID: 10, Platform: service.PlatformOpenAI, RateMultiplier: 1.25,
		WeeklyRateMode: service.WeeklyRateWeekend,
		WeeklyRate:     &service.WeeklyRateQuote{Status: "active", Multiplier: 0.7321, RemainingPercent: 76},
	}
	public := marshalToMap(t, GroupFromService(group))
	require.Equal(t, 0.7321, public["rate_multiplier"])
	require.NotContains(t, public, "weekly_rate")
	require.NotContains(t, public, "weekly_rate_mode")
	require.NotContains(t, public, "weekly_rate_config")
	admin := GroupFromServiceAdmin(group)
	require.Equal(t, service.WeeklyRateConfig{}.Effective(), *admin.WeeklyRateConfig)
	require.Nil(t, GroupFromServiceAdmin(&service.Group{Platform: service.PlatformAnthropic}).WeeklyRateConfig)
	require.Equal(t, 1.25, admin.RateMultiplier)
	require.Equal(t, 0.7321, admin.WeeklyRate.Multiplier)
	require.Equal(t, 76.0, admin.WeeklyRate.RemainingPercent)
}
