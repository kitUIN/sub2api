//go:build unit

package repository

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestGatewayCacheOpenAIWSExecutionOwnershipAcrossReplicas(t *testing.T) {
	server := miniredis.RunT(t)
	replica := func() *service.OpenAIGatewayService {
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		cfg := &config.Config{}
		cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
		cfg.Gateway.OpenAIWS.IngressModeDefault = service.OpenAIWSIngressModeCtxPool
		return service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, NewGatewayCache(client), cfg,
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	}
	a, b := replica(), replica()
	account := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}
	begin := func(s *service.OpenAIGatewayService, group, key int64, session, thread, kind string) (context.Context, func()) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		c.Set("api_key", &service.APIKey{ID: key, GroupID: &group})
		c.Request.Header.Set("session-id", session)
		c.Request.Header.Set("thread-id", thread)
		c.Request.Header.Set("x-codex-turn-metadata", `{"request_kind":"`+kind+`"}`)
		ctx, cleanup, armed := s.BeginOpenAIWSIngressSessionPreemption(context.Background(), c, account, []byte(`{"type":"response.create","prompt_cache_key":"shared"}`))
		require.Equal(t, thread != "", armed)
		return ctx, cleanup
	}
	for _, session := range []string{"", "shared"} {
		for _, s := range []*service.OpenAIGatewayService{a, b} {
			_, cleanup := begin(s, 7, 11, session, "", "turn")
			defer cleanup()
		}
	}
	require.Empty(t, server.Keys(), "weak signals must not create any Redis lease")
	first, releaseFirst := begin(a, 7, 11, "shared", "thread", "turn")
	var others []context.Context
	for _, tc := range []struct {
		group, key int64
		thread     string
	}{
		{7, 11, "child"}, {7, 12, "thread"}, {8, 11, "thread"},
	} {
		other, release := begin(b, tc.group, tc.key, "shared", tc.thread, "turn")
		defer release()
		others = append(others, other)
	}
	leases := server.Keys()
	require.Len(t, leases, 4)
	for _, replica := range []*service.OpenAIGatewayService{a, b} {
		memory, release := begin(replica, 7, 11, "shared", "thread", "memory")
		defer release()
		others = append(others, memory)
		require.ElementsMatch(t, leases, server.Keys(), "memory requests must stay connection-local")
	}
	require.NoError(t, first.Err())
	replacement, releaseReplacement := begin(b, 7, 11, "shared", "thread", "turn")
	defer releaseReplacement()
	select {
	case <-first.Done():
		require.True(t, service.IsOpenAIWSSessionPreemptedError(context.Cause(first)))
	case <-time.After(5 * time.Second):
		t.Fatal("other replica did not observe ownership change")
	}
	releaseFirst()
	require.ElementsMatch(t, leases, server.Keys(), "late release must not delete replacement lease")
	require.NoError(t, replacement.Err())
	for _, other := range others {
		require.NoError(t, other.Err())
	}
}
