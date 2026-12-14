package service

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const http2StreamErrorEvent = `{"code":"upstream_http2_stream_error","message":"Upstream HTTP/2 stream failed","param":null,"sequence_number":0,"type":"error"}`

func TestOpenAIHTTP2StreamErrorBeforeOutput(t *testing.T) {
	for _, mode := range []string{"native", "passthrough", "buffered", "buffered_passthrough", "json", "json_passthrough"} {
		t.Run(mode, func(t *testing.T) {
			c, rec := newNonStreamingFailoverContext(t)
			svc := newNonStreamingFailoverService()
			account := newNonStreamingFailoverAccount()
			body := `data: {"type":"response.created","response":{"id":"resp_discard"}}` + "\n\nevent: error\ndata: " + http2StreamErrorEvent + "\n\n"
			resp := newNonStreamingSSEResponse()
			if strings.HasPrefix(mode, "json") {
				resp.Header.Set("Content-Type", "application/json")
				body = http2StreamErrorEvent
			}
			resp.Body = io.NopCloser(strings.NewReader(body))
			var err error
			switch mode {
			case "native":
				_, err = svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "model", "model")
			case "passthrough":
				_, err = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "model", "model")
			case "buffered", "json":
				_, err = svc.handleNonStreamingResponse(c.Request.Context(), resp, c, account, "model", "model")
			case "buffered_passthrough", "json_passthrough":
				_, err = svc.handleNonStreamingResponsePassthrough(c.Request.Context(), resp, c, account, "model", "model")
			}
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, http.StatusBadGateway, failure.StatusCode)
			require.True(t, failure.RetryableOnSameAccount)
			require.False(t, c.Writer.Written())
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestOpenAIStreamBadGatewayRetryRequiresStructuredSignal(t *testing.T) {
	account := newNonStreamingFailoverAccount()
	for _, tc := range []struct {
		name, payload string
		want          bool
	}{
		{"flat", http2StreamErrorEvent, true},
		{"nested", `{"type":"error","error":{"code":"upstream_http2_stream_error"}}`, true},
		{"failed", `{"type":"response.failed","response":{"error":{"code":"upstream_http2_stream_error"}}}`, true},
		{"explicit_status", `{"type":"error","status":502,"message":"Bad Gateway"}`, true},
		{"nested_status_code", `{"type":"error","error":{"status_code":502}}`, true},
		{"unknown", `{"type":"error","message":"upstream rejected request"}`, false},
		{"echo", `{"type":"error","message":"upstream_http2_stream_error","metadata":{"status":502}}`, false},
		{"explicit_other_status", `{"type":"error","error":{"status":500}}`, false},
		{"invalid_request", `{"type":"error","status":502,"error":{"type":"invalid_request_error"}}`, false},
		{"context_window", `{"type":"error","status":502,"code":"context_length_exceeded"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := []byte(tc.payload)
			message := extractOpenAISSEErrorMessage(payload)
			require.Equal(t, tc.want, openAIStreamErrorEventShouldFailover(payload, message))
			require.Equal(t, tc.want, openAIStreamFailedEventRetryableOnSameAccount(account, payload, message))
		})
	}
	account.Credentials["pool_mode_retry_status_codes"] = []any{429}
	require.False(t, openAIStreamFailedEventRetryableOnSameAccount(account, []byte(http2StreamErrorEvent), ""))
}

func TestOpenAIHTTP2BadGatewayRetryPolicy(t *testing.T) {
	svc := newNonStreamingFailoverService()
	account := newNonStreamingFailoverAccount()
	account.Credentials["pool_mode_retry_status_codes"] = []any{429}
	body := []byte(http2StreamErrorEvent)
	failure := svc.newOpenAIStreamFailoverError(nil, account, false, "", body, "")
	require.False(t, failure.RetryableOnSameAccount, "explicit status list takes precedence")
	require.True(t, failure.ShouldRetryNextAccount())

	account.Credentials["pool_mode"] = false
	failure = svc.newOpenAIAccountFailoverError(account, http.StatusBadGateway, nil, body, "", false, false)
	require.True(t, failure.RetryableOnSameAccount)
	require.Equal(t, 1, failure.SameAccountRetryMax)
	require.True(t, failure.RequestScopedTransient)
	require.False(t, shouldCooldownOpenAITransientUpstreamError(http.StatusBadGateway, body))
	require.True(t, shouldCooldownOpenAITransientUpstreamError(http.StatusBadGateway, nil))

	disabled := svc.newOpenAIAccountFailoverError(account, http.StatusBadGateway, nil, body, "", true, false)
	require.False(t, disabled.RetryableOnSameAccount)
}

func TestOpenAIPassthroughHTTP2ResetBeforeOutput(t *testing.T) {
	c, rec := newNonStreamingFailoverContext(t)
	svc := newNonStreamingFailoverService()
	resp := newNonStreamingSSEResponse()
	resp.Body = &openAIStreamReadThenErrorCloser{
		reader: strings.NewReader(""),
		err:    errors.New("stream error: stream ID 9; INTERNAL_ERROR; received from peer"),
	}
	_, err := svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, newNonStreamingFailoverAccount(), time.Now(), "model", "model")
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, http.StatusBadGateway, failure.StatusCode)
	require.True(t, failure.RetryableOnSameAccount)
	require.Contains(t, string(failure.ResponseBody), OpenAIUpstreamHTTP2StreamErrorCode)
	require.NotContains(t, string(failure.ResponseBody), "stream ID")
	require.Empty(t, rec.Body.String())
}
