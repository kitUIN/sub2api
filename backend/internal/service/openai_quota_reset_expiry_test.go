package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResetExpiryConfig(t *testing.T) {
	extra := map[string]any{
		OpenAIAutoResetCreditEnabledExtraKey:       true,
		OpenAIAutoResetCredit5hDisabledExtraKey:    true,
		OpenAIAutoResetCredit7dDisabledExtraKey:    true,
		OpenAIAutoResetCreditExpiryEnabledExtraKey: true,
	}
	parent := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.False(t, ResolveOpenAIAutoResetCreditConfig(parent).ExpiryEnabled)
	var err error
	parent.Extra, err = normalizeOpenAIAutoResetCreditExtra(parent.Platform, parent.Type, false, extra)
	require.NoError(t, err)
	c := ResolveOpenAIAutoResetCreditConfig(parent)
	require.True(t, c.ExpiryEnabled && c.Disabled5h && c.Disabled7d)
	require.Equal(t, 10, c.ExpiryMinutes)
	require.Empty(t, stripOpenAIAutoResetCreditManagedExtra(parent.Extra, true))
	for _, raw := range []any{nil, -1, 0, 1.1, 10081, true, "bad"} {
		extra[OpenAIAutoResetCreditExpiryMinutesExtraKey] = raw
		_, err := normalizeOpenAIAutoResetCreditExtra(parent.Platform, parent.Type, false, extra)
		require.Error(t, err)
		parent.Extra = extra
		require.False(t, ResolveOpenAIAutoResetCreditConfig(parent).ExpiryEnabled)
	}
	for _, raw := range []any{1, 10.0, json.Number("10080")} {
		extra[OpenAIAutoResetCreditExpiryMinutesExtraKey] = raw
		_, err := normalizeOpenAIAutoResetCreditExtra(parent.Platform, parent.Type, false, extra)
		require.NoError(t, err)
	}
	_, err = normalizeOpenAIAutoResetCreditExtra(parent.Platform, parent.Type, true, extra)
	require.Error(t, err)
	extra[OpenAIAutoResetCreditExpiryEnabledExtraKey] = "true"
	_, err = normalizeOpenAIAutoResetCreditExtra(parent.Platform, parent.Type, false, extra)
	require.Error(t, err)
	require.False(t, ResolveOpenAIAutoResetCreditConfig(parent).ExpiryEnabled)
}

func newExpiryFixture(t *testing.T, remaining ...time.Duration) (*OpenAIQuotaAutoResetService, *autoResetTestAccountRepo, *autoResetTestQuota) {
	t.Helper()
	s, repo, q := newResetThresholdTestFixture(t, nil, len(remaining))
	t.Cleanup(s.Stop)
	repo.setExtraForTest(OpenAIAutoResetCreditExpiryEnabledExtraKey, true)
	repo.setExtraForTest(OpenAIAutoResetCredit5hDisabledExtraKey, true)
	repo.setExtraForTest(OpenAIAutoResetCredit7dDisabledExtraKey, true)
	q.usage.RateLimit.SecondaryWindow.UsedPercent = 0
	now := time.Now()
	for i, d := range remaining {
		at := now.Add(d).UTC().Format(time.RFC3339)
		q.usage.autoResetCandidates = append(q.usage.autoResetCandidates, openAIAutoResetCreditCandidate{ID: fmt.Sprintf("private-%d", i), ExpiresAt: at})
		q.usage.RateLimitResetCredits.Credits = append(q.usage.RateLimitResetCredits.Credits, OpenAIRateLimitResetCreditDetail{ExpiresAt: at})
	}
	if len(remaining) > 0 {
		repo.setExtraForTest(openaiQuotaResetCreditsKey, q.usage.RateLimitResetCredits)
	}
	return s, repo, q
}

func TestOpenAIResetExpiryLocalChecks(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	c := OpenAIAutoResetCreditConfig{Enabled: true, ExpiryEnabled: true, ExpiryMinutes: 10}
	extra := map[string]any{openaiQuotaResetCreditsKey: map[string]any{
		"available_count": 1, "credits": []any{map[string]any{"expires_at": now.Add(10 * time.Minute).Format(time.RFC3339)}},
	}}
	require.False(t, openAIResetExpiryCheckDue(extra, c, nil, now.Add(-time.Nanosecond)))
	require.True(t, openAIResetExpiryCheckDue(extra, c, nil, now))
	require.False(t, c.expiryDue(now, now))
	require.False(t, c.expiryDue(now.Add(-time.Second), now))
	require.True(t, c.expiryDue(now.Add(time.Second), now))
	noCredit := &OpenAIAutoResetCreditState{Status: OpenAIAutoResetStatusNoCredit, CheckedAt: now.Format(time.RFC3339)}
	require.False(t, openAIResetExpiryCheckDue(nil, c, noCredit, now.Add(9*time.Minute)))
	require.True(t, openAIResetExpiryCheckDue(nil, c, noCredit, now.Add(10*time.Minute)))
	require.True(t, openAIResetExpiryCheckDue(extra, c, noCredit, now))
	s, repo, q := newExpiryFixture(t, 24*time.Hour)
	repo.setExtraForTest("codex_usage_updated_at", now.Add(-time.Hour).Format(time.RFC3339))
	for range 12 {
		require.NoError(t, s.evaluateAccount(t.Context(), 501))
	}
	require.Zero(t, q.queryCalls.Load(), "expiry-only account with a known distant expiry")
	s, _, q = newExpiryFixture(t)
	for range 12 {
		require.NoError(t, s.evaluateAccount(t.Context(), 501))
	}
	require.EqualValues(t, 1, q.queryCalls.Load(), "one discovery, then reuse the no-credit result")
}

func TestOpenAIResetExpiryRestartsAfterFailedDiscovery(t *testing.T) {
	s, repo, quota := newExpiryFixture(t, 5*time.Minute)
	repo.setExtraForTest(openaiQuotaResetCreditsKey, nil)
	quota.queryErr = errors.New("upstream unavailable")
	require.Error(t, s.evaluateAccount(t.Context(), 501))
	require.NoError(t, s.evaluateAccount(t.Context(), 501))
	require.EqualValues(t, 1, quota.queryCalls.Load())
	state := repo.stateForTest()
	state.ExpiryRetryAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	state.LastResultAt = time.Now().Add(-3 * time.Minute).Format(time.RFC3339)
	repo.setExtraForTest(OpenAIAutoResetCreditStateExtraKey, state)
	quota.queryErr = nil
	require.NoError(t, s.evaluateAccount(t.Context(), 501))
	require.EqualValues(t, 1, quota.resetCalls.Load())
}

func TestOpenAIResetExpiryOrderAndSharedRedemption(t *testing.T) {
	s, repo, q := newExpiryFixture(t, 3*time.Minute, 3*time.Minute)
	q.usage.autoResetCandidates[0], q.usage.autoResetCandidates[1] = q.usage.autoResetCandidates[1], q.usage.autoResetCandidates[0]
	require.NoError(t, s.evaluateAccount(t.Context(), 501))
	require.Equal(t, "private-0", q.resetArgs[0][0], "equal expiry times must be deterministic")
	status, _ := s.executeScheduledReset(t.Context(), 501)
	require.Equal(t, "success", status)
	require.EqualValues(t, 1, q.resetCalls.Load(), "the same account, card and quota cycle share one idempotency key")
	repo.setExtraForTest(OpenAIAutoResetCreditExpiryEnabledExtraKey, false)
	q.usage.RateLimit.SecondaryWindow.UsedPercent = 0
	require.NoError(t, s.evaluateAccount(t.Context(), 501))
	require.EqualValues(t, 1, q.resetCalls.Load())
}

func TestOpenAIResetExpiryEarliestFirst(t *testing.T) {
	for _, combined := range []bool{false, true} {
		t.Run(fmt.Sprint("threshold=", combined), func(t *testing.T) {
			s, repo, q := newExpiryFixture(t, 8*time.Minute, -time.Minute, 2*time.Minute, 48*time.Hour)
			if combined {
				repo.setExtraForTest(OpenAIAutoResetCredit7dDisabledExtraKey, false)
				q.usage.RateLimit.SecondaryWindow.UsedPercent = 99
			}
			require.NoError(t, s.evaluateAccount(t.Context(), 501))
			require.EqualValues(t, 1, q.resetCalls.Load())
			require.EqualValues(t, 2, q.queryCalls.Load(), "one preflight and the normal post-reset refresh")
			require.Equal(t, "private-2", q.resetArgs[0][0])
			state := repo.stateForTest()
			require.Equal(t, OpenAIAutoResetStatusSuccess, state.Status)
			require.Equal(t, openAIResetExpiryTrigger, state.TriggerWindow)
			raw, err := json.Marshal(state)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private-")
			require.True(t, state.AttemptConfirmed)

			// A later scan may use another independently due card, even if
			// upstream did not change the quota window on the first reset.
			state.CheckedAt = time.Now().Add(-2 * time.Minute).Format(time.RFC3339)
			repo.setExtraForTest(OpenAIAutoResetCreditStateExtraKey, state)
			q.usage.autoResetCandidates = q.usage.autoResetCandidates[:1]
			q.usage.RateLimitResetCredits.AvailableCount = 1
			q.usage.RateLimit.SecondaryWindow.UsedPercent = 0
			require.NoError(t, s.evaluateAccount(t.Context(), 501))
			require.EqualValues(t, 2, q.resetCalls.Load())
			require.Equal(t, "private-0", q.resetArgs[1][0])
		})
	}
}

func TestOpenAIResetExpiryRefusesWrongCredit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*autoResetTestAccountRepo, *autoResetTestQuota)
	}{
		{"expiry disabled during query", func(r *autoResetTestAccountRepo, _ *autoResetTestQuota) {
			r.setExtraForTest(OpenAIAutoResetCreditExpiryEnabledExtraKey, false)
		}},
		{"lead shortened", func(r *autoResetTestAccountRepo, _ *autoResetTestQuota) {
			r.setExtraForTest(OpenAIAutoResetCreditExpiryMinutesExtraKey, 1)
		}},
		{"account paused", func(r *autoResetTestAccountRepo, _ *autoResetTestQuota) { r.account.Schedulable = false }},
		{"missing ID", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) { q.usage.autoResetCandidates[0].ID = "" }},
		{"invalid date", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) {
			q.usage.autoResetCandidates[0].ExpiresAt = "bad"
		}},
		{"just expired", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) {
			q.usage.autoResetCandidates[0].ExpiresAt = time.Now().Add(-time.Second).Format(time.RFC3339)
		}},
		{"only far credit left", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) {
			q.usage.autoResetCandidates = q.usage.autoResetCandidates[1:]
			q.usage.RateLimitResetCredits.AvailableCount = 1
		}},
		{"incomplete data", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) {
			q.usage.autoResetCandidates = q.usage.autoResetCandidates[:1]
		}},
		{"duplicate ID", func(_ *autoResetTestAccountRepo, q *autoResetTestQuota) {
			q.usage.autoResetCandidates[1].ID = q.usage.autoResetCandidates[0].ID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, q := newExpiryFixture(t, 4*time.Minute, 24*time.Hour)
			q.onQueryUsage = func() { tc.change(repo, q) }
			_ = s.evaluateAccount(t.Context(), 501)
			require.EqualValues(t, 1, q.queryCalls.Load())
			require.Zero(t, q.resetCalls.Load())
		})
	}
}

func TestOpenAIResetExpiryTimeoutAndBackoff(t *testing.T) {
	for _, disappear := range []bool{false, true} {
		t.Run(fmt.Sprint("disappear=", disappear), func(t *testing.T) {
			s, repo, q := newExpiryFixture(t, 4*time.Minute, 8*time.Minute)
			s.idempotency.cfg.FailedRetryBackoff = 0
			q.failFirst = true
			require.Error(t, s.evaluateAccount(t.Context(), 501))
			require.NoError(t, s.evaluateAccount(t.Context(), 501))
			require.EqualValues(t, 1, q.queryCalls.Load(), "do not requery during retry cooldown")
			state := repo.stateForTest()
			require.NotEmpty(t, state.PendingExpiry)
			state.ExpiryRetryAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
			repo.setExtraForTest(OpenAIAutoResetCreditStateExtraKey, state)
			q.usage.RateLimit.SecondaryWindow.ResetAt += 3600
			if disappear {
				q.usage.autoResetCandidates = q.usage.autoResetCandidates[1:]
				q.usage.RateLimitResetCredits.AvailableCount = 1
				require.Error(t, s.evaluateAccount(t.Context(), 501))
				require.EqualValues(t, 1, q.resetCalls.Load(), "never fall through to a second card after timeout")
			} else {
				require.NoError(t, s.evaluateAccount(t.Context(), 501))
				require.Len(t, q.resetArgs, 2)
				require.Equal(t, q.resetArgs[0], q.resetArgs[1])
			}
		})
	}
	now := time.Now()
	state := &OpenAIAutoResetCreditState{PendingExpiry: now.Add(9 * time.Minute).Format(time.RFC3339)}
	require.Equal(t, now.Add(2*time.Minute), openAIResetExpiryRetryAt(state, errors.New("timeout"), now))
	state.PendingExpiry = now.Add(4 * time.Minute).Format(time.RFC3339)
	require.Equal(t, now.Add(time.Minute), openAIResetExpiryRetryAt(state, errors.New("timeout"), now))
}

type expiryScanRepo struct {
	*autoResetTestAccountRepo
	accounts []Account
}

func (r *expiryScanRepo) ListWithFilters(_ context.Context, _ pagination.PaginationParams, platform, accountType, status, _ string, _ int64, _ string) ([]Account, *pagination.PaginationResult, error) {
	if platform != PlatformOpenAI || accountType != AccountTypeOAuth || status != "" {
		return nil, nil, errors.New("would omit a rate-limited account")
	}
	return r.accounts, nil, nil
}

func TestOpenAIResetExpiryScanIncludesRateLimitedParents(t *testing.T) {
	s, repo, q := newExpiryFixture(t, 3*time.Minute)
	until := time.Now().Add(time.Hour)
	acc := *repo.account
	acc.RateLimitResetAt = &until
	accounts := []Account{acc}
	for i, change := range []func(*Account){
		func(a *Account) { a.Schedulable = false },
		func(a *Account) { a.Status = StatusDisabled },
		func(a *Account) { a.ParentAccountID = &a.ID },
		func(a *Account) { a.Platform = PlatformAnthropic },
		func(a *Account) { a.Extra[OpenAIAutoResetCreditExpiryEnabledExtraKey] = false },
		func(a *Account) { a.Extra[OpenAIAutoResetCreditEnabledExtraKey] = false },
		func(a *Account) {
			expired := time.Now().Add(-time.Hour)
			a.ExpiresAt = &expired
			a.AutoPauseOnExpired = true
		},
	} {
		other := acc
		other.ID += int64(i + 1)
		other.Extra = cloneOpenAIAutoResetExtra(acc.Extra)
		change(&other)
		accounts = append(accounts, other)
	}
	s.accountRepo = &expiryScanRepo{repo, accounts}
	s.scanEnabledAccounts(t.Context())
	require.Len(t, s.queue, 1)
	require.Equal(t, acc.ID, <-s.queue)
	require.Zero(t, q.queryCalls.Load())
}

func TestOpenAIResetExpiryUpstream(t *testing.T) {
	for _, scenario := range []string{"success", "changed at POST", "too many usage requests", "too many details requests", "too many consume requests", "mismatched receipt", "unconfirmed"} {
		t.Run(scenario, func(t *testing.T) {
			s, repo, q := newExpiryFixture(t, 7*time.Minute, 3*time.Minute)
			repo.account.Credentials = map[string]any{"chatgpt_account_id": "fake-test"}
			cache := &stubQuotaTokenCache{tokens: map[string]string{OpenAITokenCacheKey(repo.account): "fake-token"}}
			var gets, posts, clients atomic.Int32
			limited := func(w http.ResponseWriter) {
				w.Header().Set("Retry-After", "210")
				w.WriteHeader(http.StatusTooManyRequests)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/backend-api/wham/usage":
					gets.Add(1)
					if scenario == "too many usage requests" {
						limited(w)
						return
					}
					fmt.Fprint(w, `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`)
				case manualResetCreditsPath:
					gets.Add(1)
					if scenario == "too many details requests" {
						limited(w)
						return
					}
					if posts.Load() > 0 {
						fmt.Fprint(w, `{"available_count":0,"credits":[]}`)
						return
					}
					fmt.Fprintf(w, `{"available_count":2,"credits":[{"id":"private-0","expires_at":%q},{"id":"private-1","expires_at":%q}]}`, q.usage.autoResetCandidates[0].ExpiresAt, q.usage.autoResetCandidates[1].ExpiresAt)
				case manualResetConsumePath:
					posts.Add(1)
					var body map[string]string
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || body["credit_id"] != "private-1" || body["redeem_request_id"] == "" {
						t.Error("expected a targeted POST for the earlier credit")
					}
					switch scenario {
					case "too many consume requests":
						limited(w)
					case "mismatched receipt":
						fmt.Fprint(w, `{"code":"ok","credit":{"id":"private-0"}}`)
					case "unconfirmed":
						fmt.Fprint(w, `{"code":"pending"}`)
					default:
						fmt.Fprint(w, `{"code":"ok","credit":{"id":"private-1"},"windows_reset":1}`)
					}
				default:
					t.Errorf("unexpected request to %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			factory := func(proxy string) (*req.Client, error) {
				if clients.Add(1) == 2 && scenario == "changed at POST" {
					repo.setExtraForTest(OpenAIAutoResetCreditExpiryMinutesExtraKey, 1)
				}
				return newQuotaRedirectingFactory(srv)(proxy)
			}
			s.quota = NewOpenAIQuotaService(repo, nil, NewOpenAITokenProvider(repo, cache, nil), factory, nil)
			start := time.Now()
			err := s.evaluateAccount(t.Context(), 501)
			switch scenario {
			case "success":
				require.NoError(t, err)
				require.EqualValues(t, 4, gets.Load(), "usage and details before and after the reset")
				require.EqualValues(t, 1, posts.Load())
				require.Equal(t, OpenAIAutoResetStatusSuccess, repo.stateForTest().Status)
			case "changed at POST":
				require.Error(t, err)
				require.Zero(t, posts.Load())
			case "unconfirmed", "mismatched receipt":
				require.Error(t, err)
				require.EqualValues(t, 1, posts.Load())
				require.Equal(t, OpenAIAutoResetStatusFailed, repo.stateForTest().Status)
			default:
				require.Error(t, err)
				next, parseErr := time.Parse(time.RFC3339, repo.stateForTest().ExpiryRetryAt)
				require.NoError(t, parseErr)
				require.GreaterOrEqual(t, next.Sub(start), 210*time.Second)
				before := gets.Load() + posts.Load()
				require.NoError(t, s.evaluateAccount(t.Context(), 501))
				require.Equal(t, before, gets.Load()+posts.Load(), "no queries during upstream cooldown")
			}
		})
	}
}
