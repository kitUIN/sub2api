package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newOpenAIWSExecutionScopeTestConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 2
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 2
	cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	return cfg
}

func dialOpenAIWSExecutionScopeClient(t *testing.T, wsURL, threadID string) *coderws.Conn {
	t.Helper()
	header := http.Header{}
	header.Set("session-id", "root-session")
	if threadID != "" {
		header.Set(openAIWSTurnMetadataHeader, `{"session_id":"root-session","thread_id":"`+threadID+`"}`)
	}
	dialCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsURL, "http"), &coderws.DialOptions{HTTPHeader: header})
	require.NoError(t, err)
	return conn
}

func writeOpenAIWSExecutionScopeRequest(t *testing.T, conn *coderws.Conn, body string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(body)))
}

func readOpenAIWSExecutionScopeEvent(t *testing.T, conn *coderws.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, ev, err := conn.Read(ctx)
	require.NoError(t, err)
	return ev
}

func captureOpenAIWSWrite(t *testing.T, conn *openAIWSCaptureConn, idx int) []byte {
	t.Helper()
	conn.mu.Lock()
	require.Greater(t, len(conn.writes), idx)
	raw, err := json.Marshal(conn.writes[idx])
	conn.mu.Unlock()
	require.NoError(t, err)
	return raw
}

// Assert the injected Codex prefix separately from the client's encrypted history.
func captureOpenAIWSLineageInput(t *testing.T, conn *openAIWSCaptureConn, idx int) []gjson.Result {
	t.Helper()
	raw := captureOpenAIWSWrite(t, conn, idx)
	requireCodexDeveloperInstructions(t, raw, 0, defaultCodexSynthInstructions("gpt-6.3-astra"))
	return gjson.GetBytes(raw, "input").Array()[1:]
}

// 场景：codex 子智能体与父线程共用 session-id 头，只有 x-codex-turn-metadata 的 thread_id 不同。
// ctx_pool 下的 turn state 绑定与 store=false 的上游连接绑定必须落在执行作用域键下，
// 不能落在按 session-id 算出的会话哈希下，否则子智能体会覆盖父线程的绑定。
func TestOpenAIGatewayService_ProxyResponsesWebSocketFromClient_StateBoundToExecutionScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := newOpenAIWSExecutionScopeTestConfig()

	captureConn := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_exec_scope","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}
	handshake := http.Header{}
	handshake.Set(openAIWSTurnStateHeader, "turn-state-from-upstream")
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: captureConn, handshake: handshake})
	defer pool.Close()

	stateStore := NewOpenAIWSStateStore(nil)
	svc := &OpenAIGatewayService{
		cfg:                cfg,
		httpUpstream:       &httpUpstreamRecorder{},
		cache:              &stubGatewayCache{},
		openaiWSResolver:   NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:      NewCodexToolCorrector(),
		openaiWSPool:       pool,
		openaiWSStateStore: stateStore,
	}
	groupID := int64(9)
	account := &Account{
		ID:          454,
		Name:        "openai-ingress-exec-scope",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}

	serverErrCh := make(chan error, 1)
	keysCh := make(chan [2]string, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			serverErrCh <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()
		rec := httptest.NewRecorder()
		ginCtx, _ := gin.CreateTestContext(rec)
		req := r.Clone(r.Context())
		req.Header = req.Header.Clone()
		req.Header.Set("User-Agent", "unit-test-agent/1.0")
		ginCtx.Request = req
		ginCtx.Set("api_key", &APIKey{ID: 21, GroupID: &groupID})
		readCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		_, firstMessage, readErr := conn.Read(readCtx)
		cancel()
		if readErr != nil {
			serverErrCh <- readErr
			return
		}
		scope, _ := resolveOpenAIWSExecutionScope(ginCtx, firstMessage, 21)
		keysCh <- [2]string{svc.GenerateSessionHash(ginCtx, firstMessage), scope}
		serverErrCh <- svc.ProxyResponsesWebSocketFromClient(r.Context(), ginCtx, conn, account, "sk-test", firstMessage, nil)
	}))
	defer wsServer.Close()

	clientConn := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "child-thread")
	defer func() { _ = clientConn.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, clientConn, `{"type":"response.create","model":"gpt-5.1","stream":false,"store":false,"input":[{"role":"user","content":"first"}]}`)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, completed, readErr := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, readErr)
	require.Equal(t, "resp_exec_scope", gjson.GetBytes(completed, "response.id").String())
	require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))

	select {
	case serverErr := <-serverErrCh:
		require.NoError(t, serverErr)
	case <-time.After(5 * time.Second):
		t.Fatal("等待 ingress websocket 结束超时")
	}
	keys := <-keysCh
	legacyHash, scope := keys[0], keys[1]
	require.NotEmpty(t, legacyHash)
	require.Len(t, scope, 16)
	require.NotEqual(t, legacyHash, scope)

	_, connBoundToLegacy := stateStore.GetSessionConn(groupID, legacyHash)
	require.False(t, connBoundToLegacy, "上游连接不得绑定到按 session-id 算出的会话哈希")
	_, connBoundToScope := stateStore.GetSessionConn(groupID, scope)
	require.True(t, connBoundToScope, "上游连接应绑定到执行作用域")
	_, turnStateOnLegacy := stateStore.GetSessionTurnState(groupID, legacyHash)
	require.False(t, turnStateOnLegacy, "turn state 不得绑定到会话哈希")
	turnState, turnStateOnScope := stateStore.GetSessionTurnState(groupID, scope)
	require.True(t, turnStateOnScope, "turn state 应绑定到执行作用域")
	require.Equal(t, "turn-state-from-upstream", turnState)
}

// Use real websocket handshakes on both sides of ctx_pool. A is held after
// response.created until B finishes, including a tool-result continuation.
func TestOpenAIWSIngressParallelExecutions(t *testing.T) {
	for _, tc := range []struct {
		name, session, threadA, threadB, kindA, kindB string
		preempt                                       bool
	}{
		{"cache only", "", "", "", "", "", false},
		{"shared session", "root", "", "", "", "", false},
		{"side question", "root", "", "", "", "btw", false},
		{"background", "root", "", "", "", "memory", false},
		{"different threads", "root", "thread-a", "thread-b", "", "", false},
		{"different lanes", "root", "thread-a", "thread-a", "", "memory", false},
		{"parallel memory", "root", "thread-a", "thread-a", "memory", "memory", false},
		{"same thread reconnect", "root", "thread-a", "thread-a", "", "turn", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runOpenAIWSExecutionPair(t, tc.session, tc.threadA, tc.threadB, tc.kindA, tc.kindB, tc.preempt)
		})
	}
}

func runOpenAIWSExecutionPair(t *testing.T, session, threadA, threadB, kindA, kindB string, preempt bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := newOpenAIWSExecutionScopeTestConfig()
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.IngressModeDefault = OpenAIWSIngressModeCtxPool
	if preempt {
		cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	gate := make(chan struct{})
	type upstreamRequest struct {
		header  http.Header
		payload []byte
	}
	requests := make(chan upstreamRequest, 6)
	var connections atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := connections.Add(1)
		w.Header().Set(openAIWSTurnStateHeader, fmt.Sprintf("state-%d", n))
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		send := func(format string) error {
			return conn.Write(ctx, coderws.MessageText, []byte(fmt.Sprintf(format, n)))
		}
		for turn := 1; turn <= 2; turn++ {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			requests <- upstreamRequest{r.Header.Clone(), data}
			if turn == 2 {
				_ = send(`{"type":"response.completed","response":{"id":"resp_tool_%d","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`)
				return
			}
			if send(`{"type":"response.created","response":{"id":"resp_%d"}}`) != nil {
				return
			}
			if n == 1 {
				select {
				case <-gate:
				case <-ctx.Done():
					return
				}
			}
			if send(`{"type":"response.output_text.delta","delta":"answer-%d"}`) != nil {
				return
			}
			if send(`{"type":"response.completed","response":{"id":"resp_%[1]d","model":"gpt-5.1","output":[{"type":"function_call","name":"lookup","call_id":"call_%[1]d","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":1}}}`) != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(codexWSRecoveryLocalDialer{url: "ws" + strings.TrimPrefix(upstream.URL, "http")})
	defer pool.Close()

	svc := &OpenAIGatewayService{
		cfg:                cfg,
		httpUpstream:       &httpUpstreamRecorder{},
		cache:              &stubGatewayCache{},
		openaiWSResolver:   NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:      NewCodexToolCorrector(),
		openaiWSPool:       pool,
		openaiWSStateStore: NewOpenAIWSStateStore(nil),
	}
	groupID := int64(9)
	account := &Account{
		ID:          455,
		Name:        "openai-ingress-thread-pair",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"access_token": "test-token"},
		Extra:       map[string]any{"openai_oauth_responses_websockets_v2_enabled": true},
	}

	serverErrCh := make(chan error, 2)
	settled := make(chan string, 6)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			serverErrCh <- err
			return
		}
		defer conn.CloseNow()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r
		c.Set("api_key", &APIKey{ID: 21, GroupID: &groupID})
		_, first, err := conn.Read(ctx)
		if err != nil {
			serverErrCh <- err
			return
		}
		attempt, cleanup, _ := svc.BeginOpenAIWSIngressSessionPreemptionWithClient(r.Context(), c, account, first, conn)
		defer cleanup()
		hooks := &OpenAIWSIngressHooks{AfterTurn: func(turn int, result *OpenAIForwardResult, err error) {
			if err != nil || result == nil {
				settled <- "interrupted"
				return
			}
			settled <- result.RequestID
		}}
		serverErrCh <- svc.ProxyResponsesWebSocketFromClient(attempt, c, conn, account, "test-token", first, hooks)
	}))
	defer wsServer.Close()
	read := func(conn *coderws.Conn, event string) []byte {
		t.Helper()
		_, data, err := conn.Read(ctx)
		require.NoError(t, err)
		require.Equal(t, event, gjson.GetBytes(data, "type").String())
		return data
	}
	nextRequest := func() upstreamRequest {
		t.Helper()
		select {
		case req := <-requests:
			return req
		case <-ctx.Done():
			t.Fatal("missing upstream frame")
			return upstreamRequest{}
		}
	}
	start := func(n int, thread, kind string) (*coderws.Conn, upstreamRequest) {
		t.Helper()
		header := http.Header{}
		if session != "" {
			header.Set("session-id", session)
		}
		if thread != "" {
			header.Set(openAIWSThreadIDHeader, thread)
		}
		if kind != "" {
			header.Set(openAIWSTurnMetadataHeader, `{"request_kind":"`+kind+`"}`)
		}
		client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), &coderws.DialOptions{HTTPHeader: header})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.CloseNow() })
		writeOpenAIWSExecutionScopeRequest(t, client, fmt.Sprintf(`{"type":"response.create","model":"gpt-5.1","store":false,"prompt_cache_key":"prefix","input":[{"role":"user","content":"question-%d"}]}`, n))
		created := read(client, "response.created")
		require.Equal(t, fmt.Sprintf("resp_%d", n), gjson.GetBytes(created, "response.id").String())
		req := nextRequest()
		require.Empty(t, req.header.Get(openAIWSTurnStateHeader), "never inherit another execution's turn state")
		require.Equal(t, thread, req.header.Get(openAIWSThreadIDHeader))
		require.Equal(t, header.Get(openAIWSTurnMetadataHeader), req.header.Get(openAIWSTurnMetadataHeader))
		require.NotEmpty(t, req.header.Get("session_id"))
		require.False(t, gjson.GetBytes(req.payload, "previous_response_id").Exists())
		require.Contains(t, string(req.payload), fmt.Sprintf("question-%d", n))
		return client, req
	}
	finish := func(client *coderws.Conn, n int) {
		t.Helper()
		delta := read(client, "response.output_text.delta")
		require.Equal(t, fmt.Sprintf("answer-%d", n), gjson.GetBytes(delta, "delta").String())
		id := fmt.Sprintf("resp_%d", n)
		require.Equal(t, id, gjson.GetBytes(read(client, "response.completed"), "response.id").String())
		writeOpenAIWSExecutionScopeRequest(t, client, fmt.Sprintf(`{"type":"response.create","model":"gpt-5.1","store":false,"prompt_cache_key":"prefix","previous_response_id":"resp_%[1]d","input":[{"type":"function_call_output","call_id":"call_%[1]d","output":"result-%[1]d"}]}`, n))
		require.Equal(t, fmt.Sprintf("resp_tool_%d", n), gjson.GetBytes(read(client, "response.completed"), "response.id").String())
		payload := nextRequest().payload
		require.Equal(t, id, gjson.GetBytes(payload, "previous_response_id").String())
		require.Contains(t, string(payload), fmt.Sprintf("result-%d", n))
		require.NoError(t, client.Close(coderws.StatusNormalClosure, "done"))
	}
	a, aReq := start(1, threadA, kindA)
	b, bReq := start(2, threadB, kindB)
	require.Equal(t, aReq.header.Get("session_id"), bReq.header.Get("session_id"))
	cacheKey := gjson.GetBytes(aReq.payload, "prompt_cache_key").String()
	require.NotEmpty(t, cacheKey)
	require.Equal(t, cacheKey, gjson.GetBytes(bReq.payload, "prompt_cache_key").String())
	finish(b, 2)
	want := []string{"resp_2", "resp_tool_2"}
	if preempt {
		_, _, err := a.Read(ctx)
		require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(err))
		require.ErrorContains(t, err, openAIWSSessionPreemptedCloseReason)
		want = append(want, "interrupted")
	} else {
		close(gate)
		finish(a, 1)
		want = append(want, "resp_1", "resp_tool_1")
	}
	lost := 0
	for i := 0; i < 2; i++ {
		select {
		case err := <-serverErrCh:
			if IsOpenAIWSSessionPreemptedError(err) {
				lost++
			} else {
				require.NoError(t, err)
			}
		case <-ctx.Done():
			t.Fatal("ingress did not exit")
		}
	}
	if preempt {
		require.Equal(t, 1, lost)
	} else {
		require.Zero(t, lost)
	}
	close(settled)
	var got []string
	for id := range settled {
		got = append(got, id)
	}
	require.ElementsMatch(t, want, got, "settle each completed or interrupted turn exactly once")
	require.EqualValues(t, 2, connections.Load(), "do not replay a started generation")
}

func startOpenAIWSLineageTestServer(
	t *testing.T,
	conns []openAIWSClientConn,
	groupID int64,
	route func() (*Account, int64, string),
) (*OpenAIGatewayService, *httptest.Server, chan error) {
	t.Helper()
	cfg := newOpenAIWSExecutionScopeTestConfig()
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&openAIWSQueueDialer{conns: conns})
	t.Cleanup(pool.Close)

	svc := &OpenAIGatewayService{
		cfg:                cfg,
		httpUpstream:       &httpUpstreamRecorder{},
		cache:              &stubGatewayCache{},
		openaiWSResolver:   NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:      NewCodexToolCorrector(),
		openaiWSPool:       pool,
		openaiWSStateStore: NewOpenAIWSStateStore(nil),
	}

	serverErrCh := make(chan error, len(conns))
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			serverErrCh <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()

		acc, keyID, cred := route()
		ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := r.Clone(r.Context())
		req.Header = req.Header.Clone()
		req.Header.Set("User-Agent", "codex_cli_rs/0.177.3")
		ginCtx.Request = req
		ginCtx.Set("api_key", &APIKey{ID: keyID, GroupID: &groupID})

		readCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		_, firstMessage, readErr := conn.Read(readCtx)
		cancel()
		if readErr != nil {
			serverErrCh <- readErr
			return
		}
		serverErrCh <- svc.ProxyResponsesWebSocketFromClient(r.Context(), ginCtx, conn, acc, cred, firstMessage, nil)
	}))
	t.Cleanup(wsServer.Close)
	return svc, wsServer, serverErrCh
}

// 同一分组、同一 API Key、同一账号下，自动审核线程触发带 item ID 的 invalid_encrypted_content 后，
// 主线程（不同 thread_id）应仅剥离该条目并保留其余加密历史；路由回原账号或切到其他 API Key 时不受影响。
func TestOpenAIGatewayService_ProxyResponsesWebSocketFromClient_InvalidEncryptedLineageTargetedAcrossThreads(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reviewUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_review_1","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
			[]byte(`{"type":"error","error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"The encrypted content could not be verified."}}`),
			[]byte(`{"type":"response.failed","response":{"id":"resp_review_2","model":"gpt-6.3-astra","error":{"code":"invalid_encrypted_content","message":"The encrypted content for item cmp_bad could not be verified. Reason: Encrypted content item_id did not match the target item id."}}}`),
		},
	}
	mainUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_main_1","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_main_2","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}
	otherAccountUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_orig_acct","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}
	otherKeyUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_other_key","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}

	groupID := int64(9)
	oauthAccountB := &Account{
		ID:          601,
		Name:        "openai-oauth-b",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"access_token": "tok-b"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}
	apiKeyAccountA := &Account{
		ID:          602,
		Name:        "openai-apikey-a",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"api_key": "sk-a"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}

	var mu sync.Mutex
	activeAccount := oauthAccountB
	activeAPIKeyID := int64(21)

	svc, wsServer, serverErrCh := startOpenAIWSLineageTestServer(
		t,
		[]openAIWSClientConn{reviewUpstream, mainUpstream, otherAccountUpstream, otherKeyUpstream},
		groupID,
		func() (*Account, int64, string) {
			mu.Lock()
			defer mu.Unlock()
			cred := "tok-b"
			if activeAccount.ID == apiKeyAccountA.ID {
				cred = "sk-a"
			}
			return activeAccount, activeAPIKeyID, cred
		},
	)

	// 自动审核线程 turn2 先收泛化 error 再收点名 response.failed。
	connReview := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-review")
	defer func() { _ = connReview.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connReview, `{"type":"response.create","model":"gpt-6.3-astra","store":false,"prompt_cache_key":"pc-1","input":[{"type":"message","role":"user","content":"warmup"}]}`)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connReview), "type").String())

	writeOpenAIWSExecutionScopeRequest(t, connReview, `{"type":"response.create","model":"gpt-6.3-astra","store":false,"prompt_cache_key":"pc-1","input":[{"type":"compaction","id":"cmp_bad","encrypted_content":"enc-cmp-bad"},{"type":"compaction","id":"cmp_good","encrypted_content":"enc-cmp-good"},{"type":"message","role":"user","content":"review"}]}`)
	require.Equal(t, "error", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connReview), "type").String())
	require.Equal(t, "response.failed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connReview), "type").String())
	require.NoError(t, connReview.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)

	// 同线程记录中不应带入未失效的 cmp_good。
	reviewHdrCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	reviewHdrReq := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	reviewHdrReq.Header.Set("session-id", "root-session")
	reviewHdrReq.Header.Set(openAIWSTurnMetadataHeader, `{"session_id":"root-session","thread_id":"thread-review"}`)
	reviewHdrCtx.Request = reviewHdrReq
	reviewScope, _ := resolveOpenAIWSExecutionScope(reviewHdrCtx, nil, 21)
	reviewDigests := svc.invalidEncryptedContentDigestsForAccount(groupID, reviewScope, 21, oauthAccountB.ID)
	require.Contains(t, reviewDigests, openAIEncryptedContentDigest("enc-cmp-bad"))
	require.NotContains(t, reviewDigests, openAIEncryptedContentDigest("enc-cmp-good"))

	// 主线程只剥离 cmp_bad，其余 compaction 与 reasoning 保留。
	mainPayload := `{"type":"response.create","model":"gpt-6.3-astra","store":false,"prompt_cache_key":"pc-1","input":[` +
		`{"type":"compaction","id":"cmp_bad","encrypted_content":"enc-cmp-bad"},` +
		`{"type":"compaction","id":"cmp_good","encrypted_content":"enc-cmp-good"},` +
		`{"type":"reasoning","id":"rs_1","encrypted_content":"enc-rs-1","summary":[{"type":"summary_text","text":"s1"}]},` +
		`{"type":"reasoning","id":"rs_2","encrypted_content":"enc-rs-2","summary":[{"type":"summary_text","text":"s2"}]},` +
		`{"type":"message","role":"user","content":"main turn"}]}`
	connMain := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-main")
	defer func() { _ = connMain.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connMain, mainPayload)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connMain), "type").String())

	writeOpenAIWSExecutionScopeRequest(t, connMain, `{"type":"response.create","model":"gpt-6.3-astra","store":false,"input":[{"type":"compaction","id":"cmp_good","encrypted_content":"enc-cmp-good"},{"type":"message","role":"user","content":"follow up"}]}`)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connMain), "type").String())
	require.NoError(t, connMain.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)

	mainInput := captureOpenAIWSLineageInput(t, mainUpstream, 0)
	require.Len(t, mainInput, 4)
	require.Equal(t, "cmp_good", mainInput[0].Get("id").String())
	require.Equal(t, "enc-cmp-good", mainInput[0].Get("encrypted_content").String())
	require.Equal(t, "rs_1", mainInput[1].Get("id").String())
	require.Equal(t, "enc-rs-1", mainInput[1].Get("encrypted_content").String())
	require.Equal(t, "rs_2", mainInput[2].Get("id").String())
	require.Equal(t, "enc-rs-2", mainInput[2].Get("encrypted_content").String())

	followUpInput := captureOpenAIWSLineageInput(t, mainUpstream, 1)
	require.Len(t, followUpInput, 2)
	require.Equal(t, "cmp_good", followUpInput[0].Get("id").String())

	// 切回原账号或换 API Key 时不剥离。
	mu.Lock()
	activeAccount = apiKeyAccountA
	activeAPIKeyID = 21
	mu.Unlock()
	connOrigAcct := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-review")
	defer func() { _ = connOrigAcct.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connOrigAcct, mainPayload)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connOrigAcct), "type").String())
	require.NoError(t, connOrigAcct.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)
	require.Len(t, gjson.GetBytes(captureOpenAIWSWrite(t, otherAccountUpstream, 0), "input").Array(), 5)

	mu.Lock()
	activeAccount = oauthAccountB
	activeAPIKeyID = 99
	mu.Unlock()
	connOtherKey := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-other-key")
	defer func() { _ = connOtherKey.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connOtherKey, mainPayload)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connOtherKey), "type").String())
	require.NoError(t, connOtherKey.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)
	otherInput := captureOpenAIWSLineageInput(t, otherKeyUpstream, 0)
	require.Len(t, otherInput, 5)
	require.Equal(t, "cmp_bad", otherInput[0].Get("id").String())
}

// 同一 thread-id 下 guardian lane 仅通过 response.failed 报点名错误时，主线程应共享该精准剥离；
// 含多个密文项且未点名具体条目的错误则保持在当前线程内，不跨线程外溢。
func TestOpenAIGatewayService_ProxyResponsesWebSocketFromClient_InvalidEncryptedLineageLaneAndUntargetedBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	guardianUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.failed","response":{"id":"resp_guardian_fail","model":"gpt-6.3-astra","error":{"code":"invalid_encrypted_content","message":"The encrypted content for item cmp_lane could not be verified."}}}`),
		},
	}
	mainAfterGuardian := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_main_ok","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}
	untargetedUpstream := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"error","error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"The encrypted content could not be verified"}}`),
			[]byte(`{"type":"response.failed","response":{"id":"resp_untargeted_fail","model":"gpt-6.3-astra","error":{"code":"invalid_encrypted_content","message":"The encrypted content could not be verified"}}}`),
		},
	}
	siblingAfterUntargeted := &openAIWSCaptureConn{
		events: [][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_sibling_untargeted","model":"gpt-6.3-astra","usage":{"input_tokens":1,"output_tokens":1}}}`),
		},
	}

	groupID := int64(9)
	account := &Account{
		ID:          604,
		Name:        "openai-oauth-lane",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"access_token": "tok-lane"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}

	_, wsServer, serverErrCh := startOpenAIWSLineageTestServer(
		t,
		[]openAIWSClientConn{guardianUpstream, mainAfterGuardian, untargetedUpstream, siblingAfterUntargeted},
		groupID,
		func() (*Account, int64, string) {
			return account, 21, "tok-lane"
		},
	)

	dialWithHeaders := func(hdr http.Header) *coderws.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), &coderws.DialOptions{HTTPHeader: hdr})
		require.NoError(t, err)
		return conn
	}

	guardianHdr := make(http.Header)
	guardianHdr.Set("session-id", "root-session")
	guardianHdr.Set("thread-id", "shared-thread")
	guardianHdr.Set("x-openai-subagent", "guardian")
	connGuardian := dialWithHeaders(guardianHdr)
	defer func() { _ = connGuardian.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connGuardian, `{"type":"response.create","model":"gpt-6.3-astra","store":false,"input":[{"type":"compaction","id":"cmp_lane","encrypted_content":"enc-lane"},{"type":"message","role":"user","content":"check"}]}`)
	require.Equal(t, "response.failed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connGuardian), "type").String())
	require.NoError(t, connGuardian.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)

	mainHdr := make(http.Header)
	mainHdr.Set("session-id", "root-session")
	mainHdr.Set("thread-id", "shared-thread")
	connMain := dialWithHeaders(mainHdr)
	defer func() { _ = connMain.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connMain, `{"type":"response.create","model":"gpt-6.3-astra","store":false,"input":[{"type":"compaction","id":"cmp_lane","encrypted_content":"enc-lane"},{"type":"message","role":"user","content":"proceed"}]}`)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connMain), "type").String())
	require.NoError(t, connMain.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)
	mainInput := captureOpenAIWSLineageInput(t, mainAfterGuardian, 0)
	require.Len(t, mainInput, 1)
	require.Equal(t, "proceed", mainInput[0].Get("content").String())

	multiUntargeted := `{"type":"response.create","model":"gpt-6.3-astra","store":false,"input":[` +
		`{"type":"compaction","id":"cmp_u1","encrypted_content":"enc-u1"},` +
		`{"type":"compaction","id":"cmp_u2","encrypted_content":"enc-u2"},` +
		`{"type":"message","role":"user","content":"work"}]}`
	connU1 := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-u1")
	defer func() { _ = connU1.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connU1, multiUntargeted)
	readOpenAIWSExecutionScopeEvent(t, connU1)
	readOpenAIWSExecutionScopeEvent(t, connU1)
	require.NoError(t, connU1.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)

	connU2 := dialOpenAIWSExecutionScopeClient(t, wsServer.URL, "thread-u2")
	defer func() { _ = connU2.CloseNow() }()
	writeOpenAIWSExecutionScopeRequest(t, connU2, multiUntargeted)
	require.Equal(t, "response.completed", gjson.GetBytes(readOpenAIWSExecutionScopeEvent(t, connU2), "type").String())
	require.NoError(t, connU2.Close(coderws.StatusNormalClosure, "done"))
	require.NoError(t, <-serverErrCh)
	siblingInput := captureOpenAIWSLineageInput(t, siblingAfterUntargeted, 0)
	require.Len(t, siblingInput, 3)
	require.Equal(t, "cmp_u1", siblingInput[0].Get("id").String())
	require.Equal(t, "cmp_u2", siblingInput[1].Get("id").String())
}
