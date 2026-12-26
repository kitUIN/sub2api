//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGPT63AstraAccountSwitch(t *testing.T) {
	const key = OpenAIGPT63AstraThirdPriceEnabledKey
	for _, kind := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeAPIKey} {
		a := &Account{ID: 1, Platform: PlatformOpenAI, Type: kind}
		require.True(t, a.IsOpenAIGPT63AstraThirdPriceEnabled())
		a.Extra = map[string]any{key: false}
		svc := &adminServiceImpl{accountRepo: &longContextBillingRepoStub{account: a}}
		updated, err := svc.UpdateAccount(t.Context(), a.ID, &UpdateAccountInput{Extra: map[string]any{"unrelated": true}})
		require.NoError(t, err)
		require.False(t, updated.IsOpenAIGPT63AstraThirdPriceEnabled())
		updated, err = svc.UpdateAccount(t.Context(), a.ID, &UpdateAccountInput{Extra: map[string]any{key: true}})
		require.NoError(t, err)
		require.True(t, updated.IsOpenAIGPT63AstraThirdPriceEnabled())
	}
	require.False(t, (&Account{Platform: PlatformGrok, Type: AccountTypeAPIKey}).IsOpenAIGPT63AstraThirdPriceEnabled())
	for _, invalid := range []any{nil, "false", 1} {
		require.Error(t, ValidateOpenAIAccountBillingExtra(PlatformOpenAI, map[string]any{key: invalid}))
	}
	parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	shadow := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parent.ID}
	repo := &accountRepoStubForBulkUpdate{getByIDsAccounts: []*Account{parent}}
	svc := &adminServiceImpl{accountRepo: repo}
	input := &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Extra: map[string]any{key: false}}
	_, err := svc.BulkUpdateAccounts(t.Context(), input)
	require.NoError(t, err)
	require.Equal(t, false, repo.lastBulkUpdate.Extra[key])
	repo.getByIDsAccounts = []*Account{parent, shadow}
	input.AccountIDs = []int64{1, 2}
	_, err = svc.BulkUpdateAccounts(t.Context(), input)
	require.Error(t, err)
	require.Equal(t, 1, repo.bulkUpdateCalls)
}

func TestGPT63AstraChargesFollowCredentialAndWeeklyRate(t *testing.T) {
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	user := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(logs, user, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
	g := &Group{ID: 11, Platform: PlatformOpenAI, RateMultiplier: 1.7, WeeklyRateMode: WeeklyRateWeekend}
	key := &APIKey{ID: 10, GroupID: &g.ID, Group: g}
	parent := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	disabled := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAIGPT63AstraThirdPriceEnabledKey: false}}
	shadow := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &disabled.ID}
	svc.accountRepo = &longContextBillingRepoStub{account: disabled}
	usage := OpenAIUsage{InputTokens: 190, OutputTokens: 50, CacheCreationInputTokens: 60,
		CacheCreation30mInputTokens: 40, CacheCreation12hInputTokens: 20, CacheReadInputTokens: 30}
	const standard = (100*8 + 50*40 + 40*10 + 20*20 + 30*0.4) / 1e6
	const model = "gpt-6.3-astra"
	for _, tc := range []struct {
		name, model   string
		account       *Account
		rate, divisor float64
	}{
		{"default", model, parent, 1.8, 3},
		{"off", model, disabled, 1.8, 1},
		{"parent_off", model, shadow, 1.8, 1},
		{"other_astra", "gpt-6.2-astra", parent, 1.8, 1},
		{"dated", "gpt-6.3-astra-2026-12-11", parent, 0.001, 3},
		{"on", model, &Account{ID: 4, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{OpenAIGPT63AstraThirdPriceEnabledKey: true}}, 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g.WeeklyRate = &WeeklyRateQuote{Status: "active", Multiplier: tc.rate}
			err := svc.RecordUsage(t.Context(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{RequestID: tc.name, Usage: usage, Model: tc.model},
				APIKey: key, User: &User{ID: 20}, Account: tc.account,
			})
			require.NoError(t, err)
			require.NotNil(t, logs.lastLog)
			require.InDelta(t, standard, logs.lastLog.TotalCost, 1e-12)
			require.InDelta(t, tc.rate/tc.divisor, logs.lastLog.RateMultiplier, 1e-12)
			require.InDelta(t, standard*tc.rate/tc.divisor, logs.lastLog.ActualCost, 1e-12)
			require.InDelta(t, logs.lastLog.ActualCost, user.lastAmount, 1e-12)
			require.Equal(t, tc.rate, g.DefaultRateMultiplier())
		})
	}
}

func TestGPT63AstraSubscriptionAndKeyCharges(t *testing.T) {
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	bills := &openAIRecordUsageBillingRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, bills, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	g := &Group{ID: 11, Platform: PlatformOpenAI, RateMultiplier: 1.5, SubscriptionType: SubscriptionTypeSubscription}
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	err := svc.RecordUsage(t.Context(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			Model: "gpt-6.3-astra", RequestID: "astra-subscription", Usage: OpenAIUsage{InputTokens: 1000},
			// Same base price but higher customer charge: keep the discounted baseline.
			UpstreamResponseModel: "gpt-6.2-astra",
		},
		ChannelUsageFields: ChannelUsageFields{BillingModelSource: BillingModelSourceResponse},
		APIKey:             &APIKey{ID: 100, GroupID: &g.ID, Group: g, Quota: 100},
		APIKeyService:      &openAIRecordUsageAPIKeyQuotaStub{},
		User:               &User{ID: 200}, Subscription: &UserSubscription{ID: 99},
		Account: &Account{ID: 300, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			RateMultiplier: testPtrFloat64(0.75), Extra: map[string]any{"quota_limit": 100.0}},
	})
	require.NoError(t, err)
	require.NotNil(t, bills.lastCmd)
	require.Zero(t, bills.lastCmd.BalanceCost)
	require.InDelta(t, 0.008*1.5/3, bills.lastCmd.SubscriptionCost, 1e-12)
	require.InDelta(t, 0.008*1.5/3, bills.lastCmd.APIKeyQuotaCost, 1e-12)
	require.InDelta(t, 0.008*0.75, bills.lastCmd.AccountQuotaCost, 1e-12)
}

func TestGPT63AstraFastTurnsAndSearch(t *testing.T) {
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	user := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(logs, user, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	g := &Group{ID: 11, Platform: PlatformOpenAI, RateMultiplier: 1.5, SearchPricePer1k: testPtrFloat64(10)}
	for _, free := range []bool{false, true} {
		g.FreeOpenAIFast = free
		fast := OpenAIUsage{InputTokens: 1000, HasBillingServiceTier: true, BillingServiceTier: "priority"}
		standard := OpenAIUsage{InputTokens: 1000, HasBillingServiceTier: true}
		err := svc.RecordUsage(t.Context(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{RequestID: "fast", Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 2000},
				OpenAIWSMode: true, TurnUsages: []OpenAIUsage{fast, standard}, SearchCount: 100},
			APIKey: &APIKey{ID: 10, GroupID: &g.ID, Group: g}, User: &User{ID: 20},
			Account: &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeSetupToken},
		})
		require.NoError(t, err)
		require.InDelta(t, 1+0.024, logs.lastLog.TotalCost, 1e-12)
		tokens := 0.024
		if free {
			tokens = 0.016
		}
		require.InDelta(t, (1+tokens/3)*1.5, user.lastAmount, 1e-12)
	}
}

func TestGPT63AstraProfitFollowsCandidateAndModel(t *testing.T) {
	const model = "gpt-6.3-astra"
	g := profitControlTestGroup(7, 0.1, 0)
	svc := &OpenAIGatewayService{billingService: newTestBillingService()}
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	a := profitControlTestAccountWithRate(&Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, 0.4)
	base := profitControlTestCtx(g)
	ctx, _ := svc.WithOpenAIRequestPricingContext(WithOpenAIProfitModel(base, model, model, ChannelMappingResult{}), &g.ID)
	vetoed, _ := OpenAIProfitControlVeto(ctx, a)
	require.True(t, vetoed, "cost 0.4 exceeds discounted threshold 0.3")
	a.Extra = map[string]any{OpenAIGPT63AstraThirdPriceEnabledKey: false}
	vetoed, _ = OpenAIProfitControlVeto(ctx, a)
	require.False(t, vetoed, "a refreshed opt-out can use the full threshold")
	a.Extra = nil
	turn, _ := svc.WithOpenAITurnPricingContext(WithOpenAIProfitModel(ctx, "gpt-6.2-astra", model, ChannelMappingResult{BillingModelSource: BillingModelSourceRequested}), &g.ID)
	vetoed, _ = OpenAIProfitControlVeto(turn, a)
	require.False(t, vetoed, "billing switched to the requested 6.2 model")
	a.Credentials = map[string]any{"model_mapping": map[string]any{"public": model}}
	mapped, _ := svc.WithOpenAIRequestPricingContext(WithOpenAIProfitModel(base, "public", "public", ChannelMappingResult{}), &g.ID)
	vetoed, _ = OpenAIProfitControlVeto(mapped, a)
	require.True(t, vetoed)
	g.ModelPricing = []ChannelModelPricing{{Models: []string{model}, BillingMode: BillingModeToken, InputPrice: testPtrFloat64(4e-6)}}
	manual, _ := svc.WithOpenAIRequestPricingContext(WithOpenAIProfitModel(base, model, model, ChannelMappingResult{}), &g.ID)
	vetoed, _ = OpenAIProfitControlVeto(manual, a)
	require.False(t, vetoed, "manual prices are not discounted")
}

func TestGPT63AstraCatalogAndManualPrices(t *testing.T) {
	const catalog = `{"gpt-6.3-astra":{"input_cost_per_token":12e-6,"output_cost_per_token":60e-6},"alias":{"alias_of":"gpt-6.3-astra"}}`
	prices := newStubPricingServiceFromJSON(t, catalog)
	billing := NewBillingService(nil, prices)
	resolver := NewModelPricingResolver(nil, billing)
	input := CostInput{Ctx: t.Context(), Model: "gpt-6.3-astra", Tokens: UsageTokens{InputTokens: 1000}, RateMultiplier: 1, Resolver: resolver, astraThirdPrice: true}
	check := func(want, charged float64) {
		t.Helper()
		cost, err := billing.CalculateCostUnified(input)
		require.NoError(t, err)
		require.InDelta(t, want, cost.TotalCost, 1e-12)
		require.InDelta(t, charged, cost.ActualCost, 1e-12)
	}
	check(0.012, 0.004)
	input.Model = "alias"
	check(0.012, 0.004)
	input.Model = "gpt-6.3-astra"
	prices.pricingData = newStubPricingServiceFromJSON(t, `{"gpt-6.3-astra":{"input_cost_per_token":9e-6,"output_cost_per_token":45e-6}}`).pricingData
	check(0.009, 0.003)
	input.Group = &Group{ID: 100, ModelPricing: []ChannelModelPricing{{Models: []string{input.Model}, BillingMode: BillingModeToken, InputPrice: testPtrFloat64(5e-6)}}}
	input.GroupID = &input.Group.ID
	check(0.005, 0.005)
	input.Group = nil
	input.Resolver = newOpenAITokenImageChannelPricingResolverForTest(t, *input.GroupID, input.Model)
	check(0.003, 0.003)
	input.Resolver = resolver
	input.GroupID = nil
	overridden := newPricingServiceWithOverride(t, `{"gpt-6.3-astra":{"cache_creation_input_token_cost":2e-6}}`)
	var err error
	prices.pricingData, err = overridden.parsePricingData([]byte(catalog))
	require.NoError(t, err)
	check(0.012, 0.012)
}
