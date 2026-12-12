//go:build unit

package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type quotaScheduleStub struct {
	id       int64
	at       time.Time
	revision string
}

func (s *quotaScheduleStub) ScheduleReset(_ context.Context, id int64, at time.Time, previous string) (*service.OpenAIQuotaResetSchedule, error) {
	s.id, s.at, s.revision = id, at, previous
	return &service.OpenAIQuotaResetSchedule{AccountID: id, ScheduledAt: at.UTC(), Status: "pending"}, nil
}
func (s *quotaScheduleStub) CancelResetSchedule(_ context.Context, id int64, revision string) error {
	s.id, s.revision = id, revision
	return nil
}

func TestOpenAIQuotaResetScheduleRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &quotaScheduleStub{}
	h := &OpenAIOAuthHandler{resetScheduler: stub}
	r := gin.New()
	r.PUT("/:id/reset-schedule", h.ScheduleQuotaReset)
	r.DELETE("/:id/reset-schedule/:revision", h.CancelQuotaReset)
	request := func(method, path, body string, restricted bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if restricted {
			req = req.WithContext(adminaccess.WithPrincipal(req.Context(), &adminaccess.Principal{}))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const path = "/42/reset-schedule"
	const revision = "c07f1aaa-93fa-48cc-a1a2-e9e5b95b7384"
	const body = `{"scheduled_at":"2026-12-13T06:00:00+08:00","previous_id":"` + revision + `"}`
	for _, bad := range []string{`{}`, `{"scheduled_at":"2026-12-13T06:00:00"}`, `{"scheduled_at":"invalid"}`, `{"scheduled_at":"2099-12-13T06:00:00Z","previous_id":"bad"}`} {
		require.Equal(t, http.StatusBadRequest, request("PUT", path, bad, false).Code)
	}
	require.Equal(t, http.StatusBadRequest, request("DELETE", path+"/bad", "", false).Code)
	require.Equal(t, http.StatusForbidden, request("PUT", path, body, true).Code)
	require.Equal(t, http.StatusForbidden, request("DELETE", path+"/"+revision, "", true).Code)
	require.Zero(t, stub.id)
	w := request("PUT", path, body, false)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "2026-12-12T22:00:00Z")
	require.Equal(t, int64(42), stub.id)
	require.Equal(t, revision, stub.revision)
	stub.revision = ""
	require.Equal(t, http.StatusOK, request("DELETE", path+"/"+revision, "", false).Code)
	require.Equal(t, revision, stub.revision)
}
