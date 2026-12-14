//go:build unit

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

func TestOpenAIHTTP2StreamRectifierSwitches(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		enabled      bool
	}{
		{"default", "", true},
		{"legacy", `{"enabled":true,"thinking_signature_enabled":false}`, true},
		{"master_off", `{"enabled":false,"http2_stream_error_enabled":true}`, false},
		{"http2_off", `{"enabled":true,"http2_stream_error_enabled":false}`, false},
		{"both_on", `{"enabled":true,"http2_stream_error_enabled":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newStubSettingRepo()
			require.NoError(t, repo.Set(t.Context(), SettingKeyRectifierSettings, tc.config))
			svc := newNonStreamingFailoverService()
			svc.settingService = NewSettingService(repo, svc.cfg)
			account := newNonStreamingFailoverAccount()
			c, rec := newNonStreamingFailoverContext(t)
			resp := newNonStreamingSSEResponse()
			resp.Body = io.NopCloser(strings.NewReader("event: error\ndata: " + http2StreamErrorEvent + "\n\n"))
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "model", "model")
			var failure *UpstreamFailoverError
			require.Error(t, err)
			require.Equal(t, tc.enabled, errors.As(err, &failure))
			if tc.enabled {
				require.True(t, failure.RetryableOnSameAccount)
				require.True(t, failure.RequestScopedTransient)
				require.False(t, c.Writer.Written())
			} else {
				require.Contains(t, rec.Body.String(), OpenAIUpstreamHTTP2StreamErrorCode)
			}

			failed := []byte(`{"type":"response.failed","response":{"error":{"code":"upstream_http2_stream_error"}}}`)
			require.Equal(t, tc.enabled, svc.shouldFailoverOpenAIStreamEvent(c, "response.failed", failed, ""))
			require.Equal(t, tc.enabled, svc.retryableOpenAIConnectionReset(c, errors.New("stream error: stream ID 7; INTERNAL_ERROR")))
			require.True(t, svc.retryableOpenAIConnectionReset(c, io.ErrUnexpectedEOF))
			failure = svc.newOpenAIAccountFailoverError(account, http.StatusBadGateway, nil, []byte(http2StreamErrorEvent), "", false, true)
			require.Equal(t, tc.enabled, failure.RetryableOnSameAccount)
			failure = svc.newOpenAIAccountFailoverError(account, http.StatusBadGateway, nil, []byte(`{"error":{"message":"Bad Gateway"}}`), "", false, true)
			require.True(t, failure.RetryableOnSameAccount)
			require.True(t, svc.shouldFailoverOpenAIStreamEvent(c, "error", []byte(`{"type":"error","status":502}`), ""))
		})
	}
}
