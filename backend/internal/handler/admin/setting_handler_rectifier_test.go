package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type rectifierSettingsRepo struct{ settingHandlerRepoStub }

func (r *rectifierSettingsRepo) Set(ctx context.Context, key, value string) error {
	return r.SetMultiple(ctx, map[string]string{key: value})
}

func TestSettingHandler_HTTP2StreamRectifierRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &rectifierSettingsRepo{}
	svc := service.NewSettingService(repo, &config.Config{})
	h := NewSettingHandler(svc, nil, nil, nil, nil, nil, nil)
	const path = "/api/v1/admin/settings/rectifier"
	router := gin.New()
	router.GET(path, h.GetRectifierSettings)
	router.PUT(path, h.UpdateRectifierSettings)
	request := func(method, body string) gjson.Result {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		data := gjson.GetBytes(rec.Body.Bytes(), "data")
		require.True(t, data.Get("http2_stream_error_enabled").Exists())
		return data
	}
	require.True(t, request(http.MethodGet, "").Get("http2_stream_error_enabled").Bool())
	const legacy = `{"enabled":true,"thinking_signature_enabled":false,"thinking_budget_enabled":true}`
	require.NoError(t, repo.Set(t.Context(), service.SettingKeyRectifierSettings, legacy))
	data := request(http.MethodGet, "")
	require.True(t, data.Get("http2_stream_error_enabled").Bool())
	require.False(t, data.Get("thinking_signature_enabled").Bool())
	require.True(t, data.Get("thinking_budget_enabled").Bool())

	data = request(http.MethodPut, `{"enabled":true,"http2_stream_error_enabled":false}`)
	require.False(t, data.Get("http2_stream_error_enabled").Bool())
	require.False(t, request(http.MethodPut, legacy).Get("http2_stream_error_enabled").Bool())
	require.False(t, request(http.MethodGet, "").Get("http2_stream_error_enabled").Bool())
	require.False(t, svc.IsHTTP2StreamErrorRectifierEnabled(t.Context()))

	data = request(http.MethodPut, `{"enabled":false,"http2_stream_error_enabled":true}`)
	require.True(t, data.Get("http2_stream_error_enabled").Bool())
	require.False(t, svc.IsHTTP2StreamErrorRectifierEnabled(t.Context()))
	request(http.MethodPut, legacy)
	require.True(t, svc.IsHTTP2StreamErrorRectifierEnabled(t.Context()))
}
