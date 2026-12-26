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
	require.Equal(t, map[string]any{
		"weekend": true, "config": marshalToMap(t, service.WeeklyRateConfig{}.Effective()), "fallback_multiplier": 1.25,
	}, public["weekly_rate_policy"])
	admin := GroupFromServiceAdmin(group)
	require.Equal(t, service.WeeklyRateConfig{}.Effective(), *admin.WeeklyRateConfig)
	require.Nil(t, GroupFromServiceAdmin(&service.Group{Platform: service.PlatformAnthropic}).WeeklyRateConfig)
	require.Equal(t, 1.25, admin.RateMultiplier)
	require.Equal(t, 0.7321, admin.WeeklyRate.Multiplier)
	require.Equal(t, 76.0, admin.WeeklyRate.RemainingPercent)
	require.Nil(t, admin.WeeklyRatePolicy)
}

func TestWeeklyRatePolicyUsesOnlyEnabledGroupRules(t *testing.T) {
	g := &service.Group{Platform: service.PlatformOpenAI, WeeklyRateMode: service.WeeklyRateStandard,
		RateMultiplier: 1.3, WeeklyRateConfig: service.WeeklyRateConfig{}.Effective()}
	g.WeeklyRateConfig.NightPercent = 0
	g.WeeklyRateConfig.MaxMultiplier = 1.6
	// The policy still explains how the group works while fallback pricing is in use.
	out := GroupFromServiceShallow(g)
	require.Equal(t, 1.3, out.RateMultiplier)
	require.Equal(t, &service.WeeklyRatePolicy{Weekend: false, Config: g.WeeklyRateConfig, FallbackMultiplier: 1.3}, out.WeeklyRatePolicy)
	g.WeeklyRateConfig.MaxMultiplier = 3
	require.Equal(t, 1.6, out.WeeklyRatePolicy.Config.MaxMultiplier)
	require.NotContains(t, marshalToMap(t, GroupFromService(g)), "weekly_rate_policy")
	g.WeeklyRateConfig = service.WeeklyRateConfig{}
	g.WeeklyRateMode = ""
	require.NotContains(t, marshalToMap(t, GroupFromService(g)), "weekly_rate_policy")
	g.WeeklyRateMode, g.Platform = service.WeeklyRateWeekend, service.PlatformAnthropic
	require.Nil(t, GroupFromService(g).WeeklyRatePolicy)
}
