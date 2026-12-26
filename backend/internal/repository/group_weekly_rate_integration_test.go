//go:build integration

package repository

import (
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWeeklyRateRequiresExactlyOneBoundAccount(t *testing.T) {
	ctx := t.Context()
	repo := newGroupRepositoryWithSQL(integrationEntClient, integrationDB)
	g := mustCreateGroup(t, integrationEntClient, &service.Group{
		Name: fmt.Sprintf("weekly-%d", time.Now().UnixNano()), Platform: service.PlatformOpenAI,
		RateMultiplier: 1.2, WeeklyRateMode: service.WeeklyRateStandard,
	})
	ids := []int64{g.ID}
	user := mustCreateUser(t, integrationEntClient, &service.User{Email: g.Name + "@example.com"})
	key := mustCreateApiKey(t, integrationEntClient, &service.APIKey{UserID: user.ID, GroupID: &g.ID, Key: "sk-" + g.Name})
	keys := service.NewAPIKeyService(NewAPIKeyRepository(integrationEntClient, integrationDB), nil, repo, nil, nil, nil, nil)
	var accountIDs []int64
	t.Cleanup(func() {
		_, err := integrationDB.Exec("DELETE FROM api_keys WHERE id = $1", key.ID)
		require.NoError(t, err)
		_, err = integrationDB.Exec("DELETE FROM users WHERE id = $1", user.ID)
		require.NoError(t, err)
		_, err = integrationDB.Exec("DELETE FROM account_groups WHERE group_id = $1", g.ID)
		require.NoError(t, err)
		for _, id := range accountIDs {
			_, err = integrationDB.Exec("DELETE FROM accounts WHERE id = $1", id)
			require.NoError(t, err)
		}
		_, err = integrationDB.Exec("DELETE FROM groups WHERE id = $1", g.ID)
		require.NoError(t, err)
	})
	snapshots := func() map[int64]map[string]any {
		out, err := repo.WeeklyRateSnapshots(ctx, ids)
		require.NoError(t, err)
		return out
	}
	requestGroup := func() *service.Group {
		got, err := keys.GetByKey(ctx, key.Key)
		require.NoError(t, err)
		require.NotNil(t, got.Group)
		require.Equal(t, 1.2, got.Group.RateMultiplier)
		return got.Group
	}
	bind := func(name string) int64 {
		a := mustCreateAccount(t, integrationEntClient, &service.Account{
			Name: g.Name + name, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			Extra: map[string]any{
				"codex_7d_used_percent": 32.5,
				"codex_7d_reset_at":     time.Now().Add(84 * time.Hour).UTC().Format(time.RFC3339),
				"private":               "not projected",
			},
		})
		accountIDs = append(accountIDs, a.ID)
		mustBindAccountToGroup(t, integrationEntClient, a.ID, g.ID, 1)
		return a.ID
	}
	require.Empty(t, snapshots())
	require.Equal(t, 1.2, requestGroup().DefaultRateMultiplier())
	first := bind("-one")
	snap := snapshots()[g.ID]
	require.Equal(t, 32.5, snap["codex_7d_used_percent"])
	require.NotContains(t, snap, "private")
	slow := requestGroup()
	require.Less(t, slow.DefaultRateMultiplier(), 1.0)
	_, err := integrationDB.ExecContext(ctx, `UPDATE accounts SET extra = extra || '{"codex_7d_used_percent":99}'::jsonb WHERE id = $1`, first)
	require.NoError(t, err)
	require.Equal(t, 2.0, requestGroup().DefaultRateMultiplier())
	require.Less(t, slow.DefaultRateMultiplier(), 1.0, "earlier requests keep their quote")
	second := bind("-two")
	require.Empty(t, snapshots())
	require.Equal(t, 1.2, requestGroup().DefaultRateMultiplier())
	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET schedulable = FALSE WHERE id = $1", second)
	require.NoError(t, err)
	require.Empty(t, snapshots())
	_, err = integrationDB.ExecContext(ctx, "UPDATE accounts SET deleted_at = NOW() WHERE id = $1", second)
	require.NoError(t, err)
	require.Contains(t, snapshots(), g.ID)
	require.Equal(t, 2.0, requestGroup().DefaultRateMultiplier())

	// Updating the group must change the auth projection, including intentional
	// zeros, without changing the static rate or any account metadata.
	saved, err := repo.GetByID(ctx, g.ID)
	require.NoError(t, err)
	config := saved.WeeklyRateConfig.Effective()
	config.MaxMultiplier = 1.625
	config.NightPercent = 0
	saved.WeeklyRateConfig = config
	require.NoError(t, repo.Update(ctx, saved))
	reloaded, err := repo.GetByID(ctx, g.ID)
	require.NoError(t, err)
	require.Equal(t, config, reloaded.WeeklyRateConfig)
	require.Equal(t, 1.625, requestGroup().DefaultRateMultiplier())
	require.Equal(t, 99.0, snapshots()[g.ID]["codex_7d_used_percent"])
}
