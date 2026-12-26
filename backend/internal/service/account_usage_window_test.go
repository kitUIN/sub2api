package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexWeeklyWindowTransitions(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	end := now.Add(3 * time.Hour).Truncate(time.Minute).Add(29 * time.Second)
	a := &Account{ID: 817, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{
		"codex_7d_reset_at": end.Format(time.RFC3339), "codex_7d_used_percent": 70.0,
	}}
	initial := codexWeeklyID(a, now)
	require.NotEmpty(t, initial)
	require.NotEqual(t, initial, codexWeeklyID(&Account{ID: 818, Extra: a.Extra}, now))
	observe := func(at time.Time, used float64, changed bool) string {
		t.Helper()
		before := codexWeeklyID(a, now)
		updates := map[string]any{"codex_7d_reset_at": at.Format(time.RFC3339), "codex_7d_used_percent": used}
		id, rotated := observeCodexWeek(a, updates, now)
		require.Equal(t, changed, rotated)
		require.Equal(t, changed, before != id)
		mergeAccountExtra(a, updates)
		require.Equal(t, id, codexWeeklyID(a, now))
		return id
	}
	observe(end.Add(2*time.Second), 71, false)
	observe(end, 70, false)
	id, rotated := observeCodexWeek(a, map[string]any{"codex_5h_used_percent": 0.0}, now)
	require.False(t, rotated)
	require.Equal(t, initial, id)
	cleared := observe(end, 0, true)
	observe(end, 0, false)
	observe(end, 12, false)
	require.NotEqual(t, cleared, observe(end, 2, true))
	observe(end.Add(-time.Hour), 2, true)
	require.Empty(t, codexWeeklyID(a, end))
	now = end
	observe(end.Add(7*24*time.Hour), 1, true)
}

func TestCodexWeeklyWindowHeaderMatchesBatch(t *testing.T) {
	for _, primary := range []bool{false, true} {
		t.Run(fmt.Sprintf("weekly_primary=%t", primary), func(t *testing.T) {
			a := Account{ID: 721, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{a.ID: &a}}
			svc := OpenAIGatewayService{accountRepo: repo, codexSnapshotThrottle: newAccountWriteThrottle(time.Hour)}
			weekly, short := "secondary", "primary"
			if primary {
				weekly, short = short, weekly
			}
			h := http.Header{}
			h.Set("x-codex-"+short+"-used-percent", "10")
			h.Set("x-codex-"+short+"-window-minutes", "300")
			h.Set("x-codex-"+weekly+"-window-minutes", "10080")
			h.Set("x-codex-"+weekly+"-reset-after-seconds", "180000")
			var old string
			for _, pct := range []string{"82", "0"} {
				h.Set("x-codex-"+weekly+"-used-percent", pct)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				svc.observeCodexResponse(t.Context(), c, &a, h, true)
				id := c.Writer.Header().Get("X-Sub2API-7d-Window-ID")
				require.Equal(t, "721", c.Writer.Header().Get("X-Sub2API-Account-ID"))
				require.NotEmpty(t, id)
				require.NotEqual(t, old, id)
				old = id
				mergeAccountExtra(&a, repo.extraUpdates[a.ID])
				reader := AccountUsageService{accountRepo: &stubOpenAIAccountRepo{accounts: []Account{a}}, cache: NewUsageCache()}
				batch, errs, err := reader.GetUsageBatch(t.Context(), []int64{a.ID}, false)
				require.NoError(t, err)
				require.Empty(t, errs)
				raw, err := json.Marshal(batch)
				require.NoError(t, err)
				require.Equal(t, id, gjson.GetBytes(raw, "721.seven_day.window_id").String())
				require.False(t, gjson.GetBytes(raw, "721.five_hour.window_id").Exists())
			}
		})
	}
}

func TestWeeklyWindowFallbackFailoverAndShadow(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	now := time.Now().UTC().Truncate(time.Second)
	parent := int64(909)
	a := &Account{ID: 910, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parent, Extra: map[string]any{
		"codex_7d_reset_after_seconds": 95000, "codex_usage_updated_at": now.Format(time.RFC3339),
	}}
	svc := OpenAIGatewayService{}
	h := http.Header{}
	h.Set("x-codex-primary-reset-after-seconds", "21000")
	svc.observeCodexResponse(t.Context(), c, a, h, true)
	info := &UsageInfo{}
	applyCodexWeek(info, a, now)
	require.True(t, info.SevenDay.UtilizationUnknown)
	require.NotEmpty(t, info.SevenDay.WindowID)
	require.Equal(t, info.SevenDay.WindowID, c.Writer.Header().Get("X-Sub2API-7d-Window-ID"))
	delete(a.Extra, "codex_usage_updated_at")
	a.ID++
	svc.observeCodexResponse(t.Context(), c, a, h, true)
	require.Equal(t, "911", c.Writer.Header().Get("X-Sub2API-Account-ID"))
	require.Empty(t, c.Writer.Header().Get("X-Sub2API-7d-Window-ID"))
	a = &Account{ID: 912, Platform: PlatformAnthropic, Type: AccountTypeSetupToken}
	h.Set("anthropic-ratelimit-unified-7d-reset", strconv.FormatInt(now.Add(time.Hour).Unix(), 10))
	setModelUsageHeaders(c, a, h)
	require.Equal(t, weeklyIDForEnd(a.ID, now.Add(time.Hour), now), c.Writer.Header().Get("X-Sub2API-7d-Window-ID"))
}

func TestCodexWeeklyWindowRedeem(t *testing.T) {
	for _, tc := range []struct {
		name, result     string
		targeted, rotate bool
	}{
		{"manual", `{"code":"ok","windows_reset":2}`, false, true},
		{"automatic", `{"code":"ok","windows_reset":2}`, true, true},
		{"one_window", `{"code":"ok","windows_reset":1}`, false, false},
		{"no_credit", `{"code":"no_credit","windows_reset":0}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			end := now.Add(48 * time.Hour)
			a := &Account{
				ID: 222, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"chatgpt_account_id": "test"},
				Extra: map[string]any{
					OpenAIAutoResetCreditEnabledExtraKey: tc.targeted,
					"codex_7d_used_percent":              82.0, "codex_7d_reset_at": end.Format(time.RFC3339),
				},
			}
			before := codexWeeklyID(a, now)
			repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{a.ID: a}}
			tokens := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(a): "fake-token"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == manualResetCreditsPath {
					_, _ = w.Write([]byte(`{"credits":[]}`))
					return
				}
				_, _ = w.Write([]byte(tc.result))
			}))
			defer srv.Close()
			svc := NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, tokens, nil), newQuotaRedirectingFactory(srv), nil)
			if tc.targeted {
				_, err := svc.ResetCreditTargeted(t.Context(), a.ID, "card", "request-id")
				require.NoError(t, err)
			} else {
				_, err := svc.ResetCredit(t.Context(), a.ID)
				require.NoError(t, err)
			}
			mergeAccountExtra(a, repo.extraUpdates[a.ID])
			after := codexWeeklyID(a, now)
			require.Equal(t, tc.rotate, before != after)
			if !tc.rotate {
				return
			}
			require.NotEmpty(t, after)
			interim := &UsageInfo{SevenDay: &UsageProgress{Utilization: 82}}
			applyCodexWeek(interim, a, now)
			require.Equal(t, after, interim.SevenDay.WindowID)
			require.True(t, interim.SevenDay.UtilizationUnknown)
			post := &OpenAIQuotaUsage{RateLimitResetCredits: &OpenAIRateLimitResetCredits{}, RateLimit: &OpenAIRateLimit{
				PrimaryWindow: &OpenAIRateLimitWindow{LimitWindowSeconds: 604800, ResetAt: end.Unix(), UsedPercent: 0},
			}}
			for range 2 {
				require.NoError(t, svc.CachePostResetSnapshot(t.Context(), a.ID, post))
				mergeAccountExtra(a, repo.extraUpdates[a.ID])
				require.Equal(t, false, a.Extra[CodexWeeklyResetPendingKey])
				require.Equal(t, after, codexWeeklyID(a, now))
			}
		})
	}
}
