//go:build unit

package service

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/stretchr/testify/require"
)

func TestOpenAIWeeklyForwardCommittedHeaders(t *testing.T) {
	for _, passthrough := range []bool{true, false} {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("passthrough=%t/stream=%t", passthrough, stream), func(t *testing.T) {
				s := newAstraOAuthSetup(t, passthrough)
				s.svc.responseHeaderFilter = responseheaders.CompileHeaderFilter(config.ResponseHeaderConfig{Enabled: true, AdditionalAllowed: []string{responseheaders.AccountID, responseheaders.SevenDayWindowID}})
				h := http.Header{}
				h.Set("Content-Type", "text/event-stream")
				h.Set("x-codex-primary-window-minutes", "10080")
				h.Set("x-codex-primary-used-percent", "42")
				h.Set("x-codex-primary-reset-after-seconds", "80000")
				h.Set(responseheaders.AccountID, "foreign-account")
				h.Set(responseheaders.SevenDayWindowID, "foreign-window")
				body := codexCompletedSSE(`{"id":"resp_1","object":"response","model":"gpt-6-astra","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
				s.upstream.resp = &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}
				_, err := s.svc.Forward(t.Context(), s.c, s.account, astraRequestBody("gpt-6-astra", stream, "pro", "max"))
				require.NoError(t, err)
				got := s.rec.Result().Header
				require.Equal(t, []string{"888"}, got.Values(responseheaders.AccountID))
				require.Len(t, got.Values(responseheaders.SevenDayWindowID), 1)
				require.Regexp(t, `^7d_[0-9a-f]{32}$`, got.Get(responseheaders.SevenDayWindowID))
				require.Empty(t, s.upstream.lastReq.Header.Get(responseheaders.AccountID))
			})
		}
	}
}
