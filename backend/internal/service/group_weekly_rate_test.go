//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func weeklyRateExtra(reset time.Time, used float64) map[string]any {
	return map[string]any{"codex_7d_used_percent": used, "codex_7d_reset_at": reset.Format(time.RFC3339Nano)}
}

func TestWeeklyRateMatchesSevenDaySchedule(t *testing.T) {
	// Reference values from the weeklyRate model, with a non-midnight reset.
	reset := time.Date(2026, 12, 28, 11, 30, 0, 0, weeklyRateBeijing)
	g := Group{Platform: PlatformOpenAI, WeeklyRateMode: WeeklyRateWeekend, RateMultiplier: 1.7}
	for _, tc := range []struct{ hoursLeft, used, want float64 }{
		{168, 0, 1}, {126, 15, 0.8387}, {126, 88, 2}, {73, 54, 0.7698},
		{40, 55, 0.3998}, {24, 99, 2}, {13, 99, 1.236}, {6, 86, 0.4287},
		{2, 99.95, 1}, {1, 99.95, 1}, {0.001, 60, 0.001},
	} {
		now := reset.Add(-time.Duration(tc.hoursLeft * float64(time.Hour)))
		q := g.quoteWeeklyRate(weeklyRateExtra(reset.UTC(), tc.used), now)
		require.Equal(t, "active", q.Status)
		require.Equal(t, tc.want, q.Multiplier, "left=%v used=%v", tc.hoursLeft, tc.used)
	}
	for _, mode := range []string{WeeklyRateStandard, WeeklyRateWeekend} {
		g.WeeklyRateMode = mode
		var previous float64
		for minute := 1; minute <= 10080; minute++ {
			now := reset.Add(-time.Duration(minute) * time.Minute)
			planned := weeklyPlannedRemaining(now, reset, mode == WeeklyRateWeekend, g.WeeklyRateConfig.Effective())
			require.Greater(t, planned, previous)
			previous = planned
			q := g.quoteWeeklyRate(weeklyRateExtra(reset, 100*(1-planned)), now)
			require.Equal(t, 1.0, q.Multiplier, "on schedule at %v", now)
		}
		require.Equal(t, 1.0, previous)
	}
}

func TestWeeklyRateBeijingQuotaAllocation(t *testing.T) {
	monday := time.Date(2026, 12, 21, 0, 0, 0, 0, weeklyRateBeijing).UTC()
	saturday := monday.Add(5 * 24 * time.Hour)
	quota := func(at time.Time, hours int, weekend bool) float64 {
		return weeklyPlannedRemaining(at, at.Add(time.Duration(hours)*time.Hour), weekend, WeeklyRateConfig{}.Effective())
	}
	for _, weekend := range []bool{false, true} {
		weekday := quota(monday, 24, weekend)
		weekendDay := quota(saturday, 24, weekend)
		require.InDelta(t, 1, 5*weekday+2*weekendDay, 1e-12)
		require.InDelta(t, weekday/9, quota(monday, 8, weekend), 1e-12)
		require.InDelta(t, weekendDay/3, quota(saturday, 8, weekend), 1e-12)
		ratio := 1.0
		if weekend {
			ratio = 0.5
		}
		require.InDelta(t, ratio, weekendDay/weekday, 1e-12)
	}
}

func TestWeeklyRateCustomSchedule(t *testing.T) {
	reset := time.Date(2026, 12, 28, 0, 0, 0, 0, weeklyRateBeijing)
	c := WeeklyRateConfig{MinMultiplier: 0.2, MaxMultiplier: 1.8, Sensitivity: 2, EarlyFinishHours: 4, FadeHours: 84}
	g := Group{Platform: PlatformOpenAI, WeeklyRateMode: WeeklyRateWeekend, WeeklyRateConfig: c}
	for _, tc := range []struct{ hoursLeft, used, planned, rate float64 }{
		{168, 0, 100, 1}, {84, 50, 35, 0.49}, {60, 90, 15, 1.56},
		{48, 99, 0, 0.2}, {1, 95, 0, 0.2},
	} {
		now := reset.Add(-time.Duration(tc.hoursLeft) * time.Hour)
		q := g.quoteWeeklyRate(weeklyRateExtra(reset, tc.used), now)
		require.Equal(t, "active", q.Status)
		require.Equal(t, now, *q.QuotedAt)
		require.InDelta(t, tc.planned, q.PlannedRemainingPercent, 1e-10)
		require.Equal(t, tc.rate, q.Multiplier)
	}
	g.WeeklyRateConfig.FadeHours, g.WeeklyRateConfig.EarlyFinishHours = 0, 0
	require.Equal(t, 1.8, g.quoteWeeklyRate(weeklyRateExtra(reset, 90), reset.Add(-60*time.Hour)).Multiplier)
	g.WeeklyRateConfig.BufferPercent = 10
	require.Equal(t, 0.5625, g.quoteWeeklyRate(weeklyRateExtra(reset, 50), reset.Add(-84*time.Hour)).Multiplier)

	// Weekend hours stay uniform even with zero night quota.
	c.WeekendPercent = 25
	saturday := reset.Add(-48 * time.Hour)
	require.InDelta(t, 0.25/5.5/3, weeklyPlannedRemaining(saturday, saturday.Add(8*time.Hour), true, c), 1e-12)
	require.Zero(t, weeklyPlannedRemaining(reset, reset.Add(8*time.Hour), true, c))
}

func TestWeeklyRateConfigValidation(t *testing.T) {
	base := WeeklyRateConfig{}.Effective()
	require.True(t, validWeeklyRateConfig(base))
	_, err := normalizeWeeklyRateConfig(PlatformAnthropic, WeeklyRateConfig{}, &base)
	require.Error(t, err)
	for _, change := range []func(*WeeklyRateConfig){
		func(c *WeeklyRateConfig) { c.MinMultiplier = 0 },
		func(c *WeeklyRateConfig) { c.MinMultiplier = 0.00101 },
		func(c *WeeklyRateConfig) { c.MaxMultiplier = 2.1 },
		func(c *WeeklyRateConfig) { c.MaxMultiplier = 0.9 },
		func(c *WeeklyRateConfig) { c.Sensitivity = 0 },
		func(c *WeeklyRateConfig) { c.BufferPercent = -1 },
		func(c *WeeklyRateConfig) { c.WeekendPercent = 101 },
		func(c *WeeklyRateConfig) { c.NightPercent = math.NaN() },
		func(c *WeeklyRateConfig) { c.EarlyFinishHours = 49; c.FadeHours = 50 },
		func(c *WeeklyRateConfig) { c.FadeHours = 1 },
		func(c *WeeklyRateConfig) { c.FadeHours = 169 },
	} {
		bad := base
		change(&bad)
		_, err := normalizeWeeklyRateConfig(PlatformOpenAI, base, &bad)
		require.Error(t, err)
	}
}

func TestWeeklyRateFallsBackToFixedRate(t *testing.T) {
	now := time.Now()
	g := Group{Platform: PlatformOpenAI, WeeklyRateMode: WeeklyRateStandard, RateMultiplier: 1.4}
	for _, tc := range []struct {
		key    string
		value  any
		status string
	}{
		{"codex_7d_used_percent", nil, "snapshot"}, {"codex_7d_used_percent", -1, "snapshot"},
		{"codex_7d_used_percent", math.NaN(), "snapshot"}, {"codex_7d_used_percent", "Inf", "snapshot"},
		{"codex_7d_used_percent", 100, "exhausted"}, {"codex_7d_window_minutes", 300, "snapshot"},
		{CodexWeeklyResetPendingKey, true, "snapshot"}, {"codex_7d_reset_at", "broken", "snapshot"},
		{"codex_7d_reset_at", now.Format(time.RFC3339Nano), "snapshot"},
		{"codex_7d_reset_at", now.Add(weeklyRateWindow + time.Second).Format(time.RFC3339Nano), "snapshot"},
	} {
		extra := weeklyRateExtra(now.Add(72*time.Hour), 85)
		extra[tc.key] = tc.value
		g.WeeklyRate = g.quoteWeeklyRate(extra, now)
		require.Equal(t, tc.status, g.WeeklyRate.Status)
		require.Equal(t, 1.4, g.DefaultRateMultiplier())
	}
	extra := map[string]any{"codex_7d_used_percent": "5", "codex_7d_reset_after_seconds": 3600}
	require.Equal(t, "snapshot", g.quoteWeeklyRate(extra, now).Status)
	extra["codex_usage_updated_at"] = now.Format(time.RFC3339Nano)
	require.Equal(t, "active", g.quoteWeeklyRate(extra, now).Status)
	require.Equal(t, "snapshot", g.quoteWeeklyRate(extra, now.Add(time.Hour)).Status)
	require.NoError(t, validateWeeklyRateMode(PlatformAnthropic, ""))
	require.Error(t, validateWeeklyRateMode(PlatformAnthropic, WeeklyRateStandard))
	require.Error(t, validateWeeklyRateMode(PlatformOpenAI, "unknown"))
}

type weeklyRateRepoStub struct {
	GroupRepository
	data  map[int64]map[string]any
	err   error
	calls int
}

func (r *weeklyRateRepoStub) WeeklyRateSnapshots(_ context.Context, _ []int64) (map[int64]map[string]any, error) {
	r.calls++
	return r.data, r.err
}

func TestWeeklyRatePreviewDoesNotActivateFixedGroups(t *testing.T) {
	reset := time.Now().Add(time.Hour).UTC()
	repo := &weeklyRateRepoStub{data: map[int64]map[string]any{
		1: weeklyRateExtra(reset, 32.7),
		2: weeklyRateExtra(reset, 101),
		3: weeklyRateExtra(reset.Add(-2*time.Hour), 80),
	}}
	fixed := &Group{ID: 1, Platform: PlatformOpenAI, RateMultiplier: 1.3}
	exhausted := &Group{ID: 2, Platform: PlatformOpenAI, RateMultiplier: 1.4, WeeklyRateMode: WeeklyRateWeekend}
	stale := &Group{ID: 3, Platform: PlatformOpenAI, RateMultiplier: 1.5, WeeklyRateMode: WeeklyRateStandard}
	attachWeeklyRates(t.Context(), repo, fixed)
	require.Zero(t, repo.calls)
	loadWeeklyRates(t.Context(), repo, true, fixed, exhausted, stale)
	require.Equal(t, 1, repo.calls)
	require.Nil(t, fixed.WeeklyRate)
	require.Nil(t, fixed.PublicWeeklyRatePolicy())
	require.Equal(t, 1.3, fixed.DefaultRateMultiplier())
	require.NotNil(t, fixed.WeeklyRatePreview)
	require.InDelta(t, 67.3, fixed.WeeklyRatePreview.RemainingPercent, 1e-10)
	require.True(t, fixed.WeeklyRatePreview.ResetAt.Equal(reset))
	require.NotNil(t, exhausted.PublicWeeklyRatePolicy().Snapshot)
	require.Zero(t, exhausted.PublicWeeklyRatePolicy().Snapshot.RemainingPercent)
	require.Equal(t, 1.4, exhausted.DefaultRateMultiplier())
	require.Nil(t, stale.PublicWeeklyRatePolicy().Snapshot)
	repo.data = nil
	loadWeeklyRates(t.Context(), repo, true, fixed)
	require.Nil(t, fixed.WeeklyRatePreview)
}

func TestWeeklyRateRequestSnapshotAndPersonalOverrideCache(t *testing.T) {
	ctx := t.Context()
	key := profitAuthTestAPIKey()
	key.Group.WeeklyRateMode = WeeklyRateWeekend
	key.Group.WeeklyRateConfig = WeeklyRateConfig{}.Effective()
	key.Group.WeeklyRateConfig.NightPercent = 7
	id := key.Group.ID
	reset := time.Now().Add(84 * time.Hour)
	groups := &weeklyRateRepoStub{data: map[int64]map[string]any{id: weeklyRateExtra(reset, 99)}}
	cache := &authCacheStub{}
	cfg := &config.Config{APIKeyAuth: config.APIKeyAuthCacheConfig{L2TTLSeconds: 60}}
	svc := NewAPIKeyService(&authRepoStub{}, nil, groups, nil, nil, cache, cfg)
	entry := &APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(ctx, key)}
	cache.getAuthCache = func(context.Context, string) (*APIKeyAuthCacheEntry, error) { return entry, nil }
	get := func() *APIKey {
		k, err := svc.GetByKey(ctx, "sk-weekly")
		require.NoError(t, err)
		return k
	}
	first := get()
	require.Equal(t, key.Group.WeeklyRateConfig, first.Group.WeeklyRateConfig)
	require.Equal(t, 2.0, first.Group.DefaultRateMultiplier())
	require.Equal(t, 0.06, first.Group.RateMultiplier)
	repo := &userGroupRateResolverRepoStub{}
	resolver := newUserGroupRateResolver(repo, nil, time.Minute, nil, "test")
	deps := inflightEstimateDeps{userGroupRate: resolver.Resolve}
	price, _ := deps.rates(ctx, first, time.Now())
	require.Equal(t, 2.0, price)
	groups.data[id] = weeklyRateExtra(reset, 1)
	second := get()
	price, _ = deps.rates(ctx, second, time.Now())
	require.Less(t, price, 1.0)
	require.Equal(t, second.Group.DefaultRateMultiplier(), price)
	require.Equal(t, 1, repo.calls, "cache absence of override, not the first quote")
	require.Equal(t, 2.0, first.Group.DefaultRateMultiplier(), "earlier usage must keep its price")
	require.Equal(t, 0.06, entry.Snapshot.Group.RateMultiplier)
	raw, err := json.Marshal(svc.snapshotFromAPIKey(ctx, first))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "remaining_percent")
	gateCtx := context.WithValue(ctx, ctxkey.Group, second.Group)
	gate := (&OpenAIGatewayService{}).resolveOpenAIProfitControlGate(gateCtx, second.GroupID)
	require.NotNil(t, gate)
	require.InDelta(t, price*0.75, gate.threshold, 1e-10)
	override := 0.75
	deps.userGroupRate = newUserGroupRateResolver(&userGroupRateResolverRepoStub{rate: &override}, nil, time.Minute, nil, "test").Resolve
	price, _ = deps.rates(ctx, first, time.Now())
	require.Equal(t, override, price)

	delete(groups.data, id)
	require.Equal(t, "account", get().Group.WeeklyRate.Status)
	groups.err = errors.New("database busy")
	require.Equal(t, 0.06, get().Group.DefaultRateMultiplier())
	entry.Snapshot.Group.WeeklyRateMode = ""
	require.Nil(t, get().Group.WeeklyRate)
	require.Equal(t, 4, groups.calls, "disabled mode must not query accounts")
}

func TestWeeklyRateSubscriptionAndKeyListsKeepStoredGroupsIntact(t *testing.T) {
	reset := time.Now().Add(84 * time.Hour)
	repo := &weeklyRateRepoStub{data: map[int64]map[string]any{
		1: weeklyRateExtra(reset, 99), 2: weeklyRateExtra(reset, 1),
	}}
	first := &Group{ID: 1, Platform: PlatformOpenAI, WeeklyRateMode: WeeklyRateWeekend, RateMultiplier: 1.7}
	second := &Group{ID: 2, Platform: PlatformOpenAI, WeeklyRateMode: WeeklyRateStandard, RateMultiplier: 1.7}
	fixed := &Group{ID: 3, Platform: PlatformOpenAI, RateMultiplier: 1.7}
	subs := []UserSubscription{{Group: first}, {Group: second}, {Group: fixed}, {}}
	keys := []APIKey{{Group: first}, {Group: second}, {Group: fixed}, {}}
	(&SubscriptionService{groupRepo: repo}).attachSubscriptionWeeklyRates(t.Context(), subs)
	(&APIKeyService{groupRepo: repo}).attachKeyWeeklyRates(t.Context(), keys)
	require.Equal(t, 2, repo.calls, "one quota lookup per list")
	for _, list := range [][]*Group{
		{subs[0].Group, subs[1].Group, subs[2].Group, subs[3].Group},
		{keys[0].Group, keys[1].Group, keys[2].Group, keys[3].Group},
	} {
		require.Equal(t, 2.0, list[0].DefaultRateMultiplier())
		require.Less(t, list[1].DefaultRateMultiplier(), 1.0)
		require.Same(t, fixed, list[2])
		require.Nil(t, list[3])
	}
	require.Nil(t, first.WeeklyRate)
	require.Nil(t, second.WeeklyRate)
}

func TestWeeklyRateSettlesDifferentPricesOnOneKey(t *testing.T) {
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	user := &openAIRecordUsageUserRepoStub{}
	overrides := &openAIUserGroupRateRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(logs, user, &openAIRecordUsageSubRepoStub{}, overrides)
	usage := OpenAIUsage{InputTokens: 5000, OutputTokens: 500}
	g := &Group{ID: 11, Platform: PlatformOpenAI, RateMultiplier: 1.7, WeeklyRateMode: WeeklyRateWeekend}
	for _, test := range []struct {
		id   string
		rate float64
	}{
		{"resp_fast", 1.8}, {"resp_slow", 0.2365}, {"resp_minimum", 0.001},
	} {
		g.WeeklyRate = &WeeklyRateQuote{Status: "active", Multiplier: test.rate}
		err := svc.RecordUsage(t.Context(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{RequestID: test.id, Usage: usage, Model: "gpt-5.1", Duration: time.Second},
			APIKey: &APIKey{ID: 1001, GroupID: &g.ID, Group: g},
			User:   &User{ID: 2001}, Account: &Account{ID: 3001},
		})
		require.NoError(t, err)
		require.NotNil(t, logs.lastLog)
		require.Equal(t, test.rate, logs.lastLog.RateMultiplier)
		want := expectedOpenAICost(t, svc, "gpt-5.1", usage, test.rate)
		require.InDelta(t, want.ActualCost, logs.lastLog.ActualCost, 1e-12)
		require.InDelta(t, want.ActualCost, user.lastAmount, 1e-12)
	}
	require.Equal(t, 1, overrides.calls)
}

func TestWeeklyRateAdminRoundTrip(t *testing.T) {
	repo := &groupRepoStubForAdmin{createID: 11}
	svc := &adminServiceImpl{groupRepo: repo}
	c := WeeklyRateConfig{}.Effective()
	c.WeekendPercent = 0
	c.MaxMultiplier = 1.625
	created, err := svc.CreateGroup(t.Context(), &CreateGroupInput{
		Name: "weekly", Platform: PlatformOpenAI, RateMultiplier: 1.7, WeeklyRateMode: WeeklyRateWeekend, WeeklyRateConfig: &c,
	})
	require.NoError(t, err)
	require.Equal(t, WeeklyRateWeekend, created.WeeklyRateMode)
	require.Equal(t, WeeklyRateWeekend, cloneGroupForDuplicate(created, "copy").WeeklyRateMode)
	require.Equal(t, c, cloneGroupForDuplicate(created, "copy").WeeklyRateConfig)
	repo.getByID = created
	updated, err := svc.UpdateGroup(t.Context(), created.ID, &UpdateGroupInput{Name: "renamed"})
	require.NoError(t, err)
	require.Equal(t, WeeklyRateWeekend, updated.WeeklyRateMode)
	require.Equal(t, c, updated.WeeklyRateConfig)
	c.NightPercent = 15
	updated, err = svc.UpdateGroup(t.Context(), created.ID, &UpdateGroupInput{WeeklyRateConfig: &c})
	require.NoError(t, err)
	require.Equal(t, c, updated.WeeklyRateConfig)
	updated, err = svc.UpdateGroup(t.Context(), created.ID, &UpdateGroupInput{WeeklyRateMode: ptrString("")})
	require.NoError(t, err)
	require.Empty(t, updated.WeeklyRateMode)
	require.Nil(t, updated.WeeklyRate)
	require.Equal(t, 1.7, updated.DefaultRateMultiplier())
	require.Equal(t, c, updated.WeeklyRateConfig)
	updated, err = svc.UpdateGroup(t.Context(), created.ID, &UpdateGroupInput{WeeklyRateMode: ptrString(WeeklyRateStandard)})
	require.NoError(t, err)
	require.Equal(t, c, updated.WeeklyRateConfig)
}
