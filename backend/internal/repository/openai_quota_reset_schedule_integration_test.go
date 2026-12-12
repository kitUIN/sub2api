//go:build integration

package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResetScheduleClaimsAndRevisions(t *testing.T) {
	ctx := context.Background()
	account := mustCreateAccount(t, testEntClient(t), &service.Account{
		Name: "reset-schedule-" + uuid.NewString(), Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
	})
	t.Cleanup(func() {
		_, err := integrationDB.ExecContext(ctx, "DELETE FROM accounts WHERE id = $1", account.ID)
		require.NoError(t, err)
	})
	repo := NewOpenAIQuotaResetScheduleRepository(integrationDB)
	makeJob := func(offset time.Duration) *service.OpenAIQuotaResetSchedule {
		return &service.OpenAIQuotaResetSchedule{AccountID: account.ID, ID: uuid.NewString(), ScheduledAt: time.Now().UTC().Add(offset).Truncate(time.Second)}
	}
	future := makeJob(time.Hour)
	require.NoError(t, repo.Save(ctx, future, ""))
	job, err := repo.ClaimDue(ctx)
	require.NoError(t, err)
	require.Nil(t, job, "a future schedule must not be claimed")
	due := makeJob(-time.Second)
	require.ErrorIs(t, repo.Save(ctx, due, ""), service.ErrOpenAIResetScheduleChanged)
	require.NoError(t, repo.Save(ctx, due, future.ID))
	require.ErrorIs(t, repo.Cancel(ctx, account.ID, future.ID), service.ErrOpenAIResetScheduleChanged)

	// Race independent claimers against the same due row.
	var wg sync.WaitGroup
	var claims [2]*service.OpenAIQuotaResetSchedule
	var errs [2]error
	for i := range claims {
		wg.Go(func() { claims[i], errs[i] = repo.ClaimDue(ctx) })
	}
	wg.Wait()
	for i, claimed := range claims {
		require.NoError(t, errs[i])
		if claimed != nil {
			require.Nil(t, job, "only one process may redeem")
			job = claimed
		}
	}
	require.NotNil(t, job)
	require.Equal(t, due.ID, job.ID)
	require.Equal(t, "running", job.Status)
	require.ErrorIs(t, repo.Cancel(ctx, account.ID, job.ID), service.ErrOpenAIResetScheduleChanged)
	require.ErrorIs(t, repo.Save(ctx, makeJob(time.Hour), job.ID), service.ErrOpenAIResetScheduleChanged)
	job.Status = "success"
	require.NoError(t, repo.Finish(ctx, job))
	listed, err := repo.List(ctx, []int64{account.ID})
	require.NoError(t, err)
	require.Equal(t, "success", listed[account.ID].Status)
	require.NotNil(t, listed[account.ID].FinishedAt)
	require.NoError(t, repo.Save(ctx, future, ""))
	require.NoError(t, repo.Cancel(ctx, account.ID, future.ID))
	listed, err = repo.List(ctx, []int64{account.ID})
	require.NoError(t, err)
	require.Empty(t, listed)

	require.NoError(t, repo.Save(ctx, makeJob(-10*time.Minute), ""))
	job, err = repo.ClaimDue(ctx)
	require.NoError(t, err)
	require.Equal(t, "missed", job.Status)
	require.NoError(t, repo.Save(ctx, makeJob(-time.Second), ""))
	job, err = repo.ClaimDue(ctx)
	require.NoError(t, err)
	require.Equal(t, "running", job.Status)
	_, err = integrationDB.ExecContext(ctx, `UPDATE openai_quota_reset_schedules SET started_at = NOW() - INTERVAL '3 minutes' WHERE account_id = $1`, account.ID)
	require.NoError(t, err)
	job, err = repo.ClaimDue(ctx)
	require.NoError(t, err)
	require.Equal(t, "unknown", job.Status, "never retry a possibly spent credit after a crash")
}
