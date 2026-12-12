package service

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Simulate the repository's generation guard and reads from another request.
type wsWeeklyRepo struct {
	AccountRepository
	mu      sync.Mutex
	account Account
}

func (r *wsWeeklyRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.account
	a.Extra = maps.Clone(r.account.Extra)
	return &a, nil
}

func (r *wsWeeklyRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if want, guarded := ExpectedCodexWeek(ctx); guarded && (want != storedCodexWeek(&r.account) || id != r.account.ID) {
		return ErrCodexWeekChanged
	}
	mergeAccountExtra(&r.account, updates)
	return nil
}

func TestOpenAIWSWeeklyMultiTurn(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough, OpenAIWSIngressModeHTTPBridge} {
		t.Run(mode, func(t *testing.T) {
			cfg := newWSFailLoudTestConfig()
			cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
			cfg.Gateway.OpenAIWS.IngressModeDefault = mode
			account := &Account{
				ID: 781, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Status: StatusActive, Concurrency: 1, Schedulable: true,
				Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "test"},
				Extra:       map[string]any{"openai_oauth_responses_websockets_v2_mode": mode},
			}
			repo := &wsWeeklyRepo{account: Account{ID: account.ID, Platform: account.Platform, Type: account.Type}}
			upstream := &openAIWSTTFTModeConn{openAIWSCaptureConn: &openAIWSCaptureConn{}, requests: make(chan struct{}, 1), nextTurn: true}
			httpUpstream := &httpUpstreamSequenceRecorder{}
			end := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
			first := codexWeekForEnd(account.ID, end)
			reset := weeklyID(account.ID, "reset:"+first)
			redeemed := weeklyID(account.ID, "card")
			// Bootstrap ctx_pool from its handshake and http_bridge from HTTP
			// headers. Passthrough learns the ID after its first created event.
			h := make(http.Header)
			h.Set("x-codex-secondary-window-minutes", "10080")
			h.Set("x-codex-secondary-used-percent", "78")
			h.Set("x-codex-secondary-reset-at", strconv.FormatInt(end.Unix(), 10))
			initial := first
			if mode == OpenAIWSIngressModePassthrough {
				initial = ""
			}
			steps := []struct {
				percent            int
				created, completed string
			}{
				{78, initial, first},     // first upstream observation
				{0, first, reset},        // unexpected reset, same expiry
				{-1, redeemed, redeemed}, // admin redemption, no new observation
				{1, redeemed, redeemed},  // confirm the new window without another rotation
			}
			var turns [][]string
			for i, step := range steps {
				pct := step.percent
				frames := []string{fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d"},"sub2api":{"account_id":-1,"seven_day_window_id":"forged"}}`, i)}
				if pct >= 0 {
					frames = append(frames, fmt.Sprintf(`{"type":"codex.rate_limits","rate_limits":{"primary":{"used_percent":7,"window_minutes":300,"reset_at":%d},"secondary":{"used_percent":%d,"window_minutes":10080,"reset_at":%d}}}`, end.Unix()-160000, pct, end.Unix()))
				}
				frames = append(frames, `{"type":"response.output_text.delta","delta":"hi"}`, fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":1}}}`, i))
				turns = append(turns, frames)
				for _, frame := range frames {
					upstream.events = append(upstream.events, []byte(frame))
				}
				headers := make(http.Header)
				if i == 0 {
					headers = h.Clone()
				}
				headers.Set("Content-Type", "text/event-stream")
				httpUpstream.responses = append(httpUpstream.responses, &http.Response{
					StatusCode: 200, Header: headers,
					Body: io.NopCloser(strings.NewReader("data: " + strings.Join(frames, "\n\ndata: ") + "\n\n")),
				})
			}
			dialer := &openAIWSSingleConnDialer{conn: upstream}
			pool := newOpenAIWSConnPool(cfg)
			t.Cleanup(pool.Close)
			pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: upstream.openAIWSCaptureConn, handshake: h})
			svc := &OpenAIGatewayService{
				cfg: cfg, accountRepo: repo, codexSnapshotThrottle: newAccountWriteThrottle(time.Hour),
				httpUpstream: httpUpstream, cache: &stubGatewayCache{},
				openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(),
				openaiWSPool: pool, openaiWSPassthroughDialer: dialer,
			}
			server, serverErr := startWSIngressTestServer(t, svc, account)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, resp, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			defer client.CloseNow()
			require.Empty(t, resp.Header.Get(responseheaders.AccountID))
			for i, frames := range turns {
				if i == 2 {
					require.NoError(t, repo.UpdateExtra(ctx, account.ID, map[string]any{CodexWeeklyWindowKey: redeemed, CodexWeeklyResetPendingKey: true}))
				}
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","input":"hi"}`)))
				for _, frame := range frames {
					_, msg, readErr := client.Read(ctx)
					if readErr != nil {
						select {
						case e := <-serverErr:
							t.Fatalf("turn %d: read: %v, server: %v", i, readErr, e)
						default:
							t.Fatal(readErr)
						}
					}
					typ := gjson.Get(frame, "type").String()
					require.Equal(t, typ, gjson.GetBytes(msg, "type").String())
					metadata := gjson.GetBytes(msg, "sub2api")
					var want string
					switch typ {
					case "response.created":
						want = steps[i].created
					case "response.completed":
						want = steps[i].completed
					default:
						require.False(t, metadata.Exists())
						require.JSONEq(t, frame, string(msg))
						continue
					}
					require.Equal(t, account.ID, metadata.Get("account_id").Int())
					require.Equal(t, want != "", metadata.Get("seven_day_window_id").Exists())
					require.Equal(t, want, metadata.Get("seven_day_window_id").String(), "turn %d: %s", i, msg)
					require.Equal(t, fmt.Sprintf("resp_%d", i), gjson.GetBytes(msg, "response.id").String())
				}
				a, _ := repo.GetByID(ctx, account.ID)
				reader := AccountUsageService{accountRepo: &stubOpenAIAccountRepo{accounts: []Account{*a}}, cache: NewUsageCache()}
				batch, errs, err := reader.GetUsageBatch(ctx, []int64{account.ID}, false)
				require.NoError(t, err)
				require.Empty(t, errs)
				require.NotNil(t, batch[account.ID].SevenDay)
				require.Equal(t, steps[i].completed, batch[account.ID].SevenDay.WindowID)
				if i >= 2 {
					require.Equal(t, i == 2, a.Extra[CodexWeeklyResetPendingKey], "never replay a previous handshake after redemption")
				}
			}
			require.NotContains(t, account.Extra, CodexWeeklyWindowKey)
			_ = client.Close(coderws.StatusNormalClosure, "done")
			select {
			case <-serverErr:
			case <-ctx.Done():
				t.Fatal("server did not exit")
			}
		})
	}
}

func TestOpenAIWSWeeklySources(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	end := now.Add(3 * time.Hour)
	h := make(http.Header)
	h.Set("x-codex-primary-reset-at", strconv.FormatInt(end.Unix(), 10))
	h.Set("x-codex-primary-window-minutes", "10080")
	h.Set("x-codex-primary-used-percent", "81")
	svc := &OpenAIGatewayService{}
	a := &Account{ID: 314, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	u := svc.newOpenAIWSUsage(t.Context(), a, false, h)
	want := codexWeekForEnd(a.ID, end)
	require.Equal(t, want, u.windowID)
	for _, invalid := range []string{
		`{"rate_limits":{"primary":{"window_minutes":10080,"used_percent":0}}`,
		`{"limit_name":"codex_bengalfox","rate_limits":{"primary":{"window_minutes":10080,"used_percent":0}}}`,
		`{"rate_limits":{"primary":{"window_minutes":10080,"reset_at":123,"used_percent":0}}}`,
		`{"rate_limits":{"primary":{"used_percent":0}}}`,
		`{"rate_limits":{"primary":{"window_minutes":300,"used_percent":0,"reset_after_seconds":100}}}`,
	} {
		u.observeEvent(t.Context(), "codex.rate_limits", []byte(invalid))
		require.Equal(t, want, u.windowID)
	}
	frame := []byte(`{"type":"codex.rate_limits","rate_limits":{"primary":{"window_minutes":10080,"used_percent":0,"reset_after_seconds":130000}}}`)
	u.observeEvent(t.Context(), "codex.rate_limits", frame)
	require.NotEmpty(t, u.windowID)
	require.NotEqual(t, want, u.windowID)
	done := u.clientEvent("response.done", []byte(`{"type":"response.done","sequence_number":9007199254740993}`))
	require.Equal(t, "9007199254740993", gjson.GetBytes(done, "sequence_number").Raw)
	require.Equal(t, u.windowID, gjson.GetBytes(done, "sub2api.seven_day_window_id").String())
	parent := int64(89)
	a.ParentAccountID = &parent
	a.Extra = map[string]any{"codex_7d_reset_at": end.Add(time.Hour).Format(time.RFC3339)}
	shadow := svc.newOpenAIWSUsage(t.Context(), a, false, h)
	shadow.observeEvent(t.Context(), "codex.rate_limits", frame)
	require.Equal(t, codexWeeklyID(a, now), shadow.windowID)
	key := svc.newOpenAIWSUsage(t.Context(), &Account{ID: 315, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, false, h)
	key.observeEvent(t.Context(), "codex.rate_limits", frame)
	forged := []byte(`{"type":"response.completed","sub2api":{"account_id":99,"seven_day_window_id":"forged"}}`)
	require.JSONEq(t, `{"type":"response.completed","sub2api":{"account_id":315}}`, string(key.clientEvent("response.completed", forged)))
}

func TestOpenAIWSWeeklyConcurrentReset(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	a := &Account{ID: 917, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{
		"codex_7d_reset_after_seconds": 7200, "codex_usage_updated_at": now.Add(-time.Hour).Format(time.RFC3339),
		"codex_7d_used_percent": 62.0, CodexWeeklyWindowKey: weeklyID(917, "old"),
	}}
	repo := &wsWeeklyRepo{account: *a}
	repo.account.Extra = maps.Clone(a.Extra)
	svc := &OpenAIGatewayService{accountRepo: repo, codexSnapshotThrottle: newAccountWriteThrottle(time.Hour)}
	u := svc.newOpenAIWSUsage(t.Context(), a, false, nil)
	// A 5h update cannot move a legacy 7d relative countdown forward.
	u.observeEvent(t.Context(), "codex.rate_limits", []byte(`{"rate_limits":{"primary":{"window_minutes":300,"used_percent":5}}}`))
	end, ok := openAICodexWindowResetAt(u.account.Extra, "7d")
	require.True(t, ok)
	require.True(t, end.Equal(now.Add(time.Hour)))
	// This turn started before a redemption. Its stale reset signal loses the
	// CAS; completion must report the winner, not an uncommitted third ID.
	winner := weeklyID(a.ID, "redeemed")
	require.NoError(t, repo.UpdateExtra(t.Context(), a.ID, map[string]any{CodexWeeklyWindowKey: winner, CodexWeeklyResetPendingKey: true}))
	u.observeEvent(t.Context(), "codex.rate_limits", []byte(`{"rate_limits":{"secondary":{"window_minutes":10080,"used_percent":0,"reset_after_seconds":90000}}}`))
	require.Equal(t, winner, u.windowID)
	require.Equal(t, true, u.account.Extra[CodexWeeklyResetPendingKey])
}

func TestOpenAIWSWeeklyHTTPDownstream(t *testing.T) {
	cfg := newWSFailLoudTestConfig()
	pool := newOpenAIWSConnPool(cfg)
	t.Cleanup(pool.Close)
	end := time.Now().Add(10 * time.Hour)
	capture := &openAIWSCaptureConn{events: [][]byte{
		[]byte(fmt.Sprintf(`{"type":"codex.rate_limits","rate_limits":{"secondary":{"window_minutes":10080,"used_percent":9,"reset_at":%d}}}`, end.Unix())),
		[]byte(`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.4","status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`),
	}}
	pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: capture})
	svc := &OpenAIGatewayService{
		cfg: cfg, httpUpstream: &httpUpstreamRecorder{}, cache: &stubGatewayCache{},
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(), openaiWSPool: pool,
	}
	account := &Account{
		ID: 782, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Concurrency: 1, Schedulable: true,
		Credentials: map[string]any{"access_token": "test-token"}, Extra: map[string]any{"openai_oauth_responses_websockets_v2_enabled": true},
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	result, err := svc.Forward(t.Context(), c, account, []byte(`{"model":"gpt-5.4","stream":true,"input":"hi"}`))
	require.NoError(t, err)
	require.True(t, result.OpenAIWSMode)
	require.Equal(t, "782", rec.Result().Header.Get(responseheaders.AccountID))
	require.Equal(t, codexWeekForEnd(account.ID, end), rec.Result().Header.Get(responseheaders.SevenDayWindowID))
	require.NotContains(t, rec.Body.String(), `"sub2api"`)
}
