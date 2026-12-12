package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type resetScheduleTestStore struct {
	OpenAIQuotaResetScheduleRepository
	saved    *OpenAIQuotaResetSchedule
	previous string
	finished chan OpenAIQuotaResetSchedule
}

func (r *resetScheduleTestStore) Save(_ context.Context, job *OpenAIQuotaResetSchedule, previous string) error {
	r.saved, r.previous = job, previous
	return nil
}

func (r *resetScheduleTestStore) ClaimDue(context.Context) (*OpenAIQuotaResetSchedule, error) {
	job := r.saved
	if job == nil || job.ScheduledAt.After(time.Now()) {
		return nil, nil
	}
	r.saved = nil
	job.Status = "running"
	return job, nil
}

func (r *resetScheduleTestStore) Finish(_ context.Context, job *OpenAIQuotaResetSchedule) error {
	r.finished <- *job
	return nil
}

func TestOpenAIResetScheduleValidatesTimeAndOwner(t *testing.T) {
	s, repo, quota := newResetThresholdTestFixture(t, nil, 1)
	store := &resetScheduleTestStore{}
	s.schedules = store
	ctx := context.Background()
	at := time.Now().In(time.FixedZone("UTC+8", 8*3600)).Add(24 * time.Hour).Truncate(time.Second)
	for _, invalid := range []time.Time{{}, time.Now().Add(-time.Second).Truncate(time.Second), at.Add(time.Millisecond)} {
		_, err := s.ScheduleReset(ctx, 501, invalid, "")
		require.Error(t, err)
	}
	for _, change := range []func(*Account){
		func(a *Account) { a.Type = AccountTypeAPIKey },
		func(a *Account) { a.Platform = PlatformAnthropic },
		func(a *Account) { a.Status = StatusDisabled },
		func(a *Account) { a.ParentAccountID = &a.ID },
		func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &at },
	} {
		orig := *repo.account
		change(repo.account)
		_, err := s.ScheduleReset(ctx, 501, at, "")
		require.Error(t, err)
		repo.account = &orig
	}
	require.Nil(t, store.saved)
	job, err := s.ScheduleReset(ctx, 501, at, "")
	require.NoError(t, err)
	require.NotEmpty(t, job.ID)
	require.Equal(t, at.UTC(), job.ScheduledAt)
	require.Equal(t, "pending", job.Status)
	updated, err := s.ScheduleReset(ctx, 501, at.Add(time.Second), job.ID)
	require.NoError(t, err)
	require.Equal(t, job.ID, store.previous)
	require.NotEqual(t, job.ID, updated.ID)
	require.Zero(t, quota.queryCalls.Load())
	require.Zero(t, quota.resetCalls.Load())
}

func TestOpenAIResetScheduleRunsOnceWithoutThreshold(t *testing.T) {
	s, repo, quota := newResetThresholdTestFixture(t, nil, 3)
	repo.setExtraForTest(OpenAIAutoResetCreditEnabledExtraKey, false)
	quota.usage.RateLimit.SecondaryWindow.UsedPercent = 1
	quota.usage.autoResetCandidates = []openAIAutoResetCreditCandidate{
		{ID: "expired", ExpiresAt: time.Now().Add(-time.Hour).Format(time.RFC3339)},
		{ID: "later", ExpiresAt: time.Now().Add(2 * time.Hour).Format(time.RFC3339)},
		{ID: "first", ExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339)},
	}
	store := &resetScheduleTestStore{
		saved:    &OpenAIQuotaResetSchedule{ID: "one", AccountID: 501, ScheduledAt: time.Now().Add(-time.Second), Status: "pending"},
		finished: make(chan OpenAIQuotaResetSchedule, 1),
	}
	s.schedules = store
	s.wg.Add(1)
	go s.runResetSchedules()
	defer s.Stop()
	select {
	case result := <-store.finished:
		require.Equal(t, "success", result.Status)
		require.Empty(t, result.ErrorCode)
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not process due schedule")
	}
	require.Equal(t, int32(2), quota.queryCalls.Load(), "preflight and post-reset refresh")
	require.Equal(t, int32(1), quota.resetCalls.Load())
	require.Equal(t, "first", quota.resetArgs[0][0])
	require.NotEmpty(t, quota.resetArgs[0][1])
}

func TestOpenAIResetScheduleSharedIdempotencyWithThreshold(t *testing.T) {
	s, _, quota := newResetThresholdTestFixture(t, nil, 1)
	quota.usage.autoResetCandidates = []openAIAutoResetCreditCandidate{{ID: "one", ExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339)}}
	ctx := context.Background()
	require.NoError(t, s.evaluateAccount(ctx, 501))
	require.Equal(t, int32(1), quota.resetCalls.Load())
	status, _ := s.executeScheduledReset(ctx, 501)
	require.Equal(t, "success", status)
	require.Equal(t, int32(1), quota.resetCalls.Load())
}

func TestOpenAIResetScheduleOutcomes(t *testing.T) {
	for _, tc := range []struct {
		scenario, status string
		calls            int32
	}{
		{"disabled during query", "failed", 0}, {"no credit", "no_credit", 0},
		{"expired", "no_credit", 0}, {"missing details", "failed", 0},
		{"query failure", "failed", 0}, {"timeout", "unknown", 1},
		{"recovery warning", "success", 1},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			s, repo, quota := newResetThresholdTestFixture(t, nil, 1)
			quota.usage.autoResetCandidates = []openAIAutoResetCreditCandidate{{ID: "one", ExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339)}}
			switch tc.scenario {
			case "disabled during query":
				quota.onQueryUsage = func() { repo.account.Status = StatusDisabled }
			case "no credit":
				quota.usage.RateLimitResetCredits.AvailableCount = 0
			case "expired":
				quota.usage.autoResetCandidates[0].ExpiresAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
			case "missing details":
				quota.usage.autoResetCandidates = nil
			case "query failure":
				quota.queryErr = errors.New("private upstream message")
			case "timeout":
				quota.failFirst = true
			case "recovery warning":
				s.recoverer = nil
			}
			status, code := s.executeScheduledReset(context.Background(), 501)
			require.Equal(t, tc.status, status)
			require.Equal(t, tc.calls, quota.resetCalls.Load())
			require.NotContains(t, code, "private")
			if tc.scenario == "recovery warning" {
				require.Equal(t, OpenAIQuotaResetWarningAccountRecoveryFailed, code)
			}
		})
	}
}
