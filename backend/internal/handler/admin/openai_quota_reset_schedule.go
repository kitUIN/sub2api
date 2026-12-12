package admin

import (
	"context"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type openAIResetScheduler interface {
	ScheduleReset(context.Context, int64, time.Time, string) (*service.OpenAIQuotaResetSchedule, error)
	CancelResetSchedule(context.Context, int64, string) error
}

func (h *OpenAIOAuthHandler) SetResetScheduler(s *service.OpenAIQuotaAutoResetService) {
	if s != nil {
		h.resetScheduler = s
	}
}

func (h *AccountHandler) SetResetScheduler(s *service.OpenAIQuotaAutoResetService) {
	h.resetScheduler = s
}

func (h *OpenAIOAuthHandler) scheduleAccountID(c *gin.Context) (int64, bool) {
	// A delayed operation may outlive a scoped API key or its permissions.
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Forbidden(c, "scheduled reset requires full admin access")
		return 0, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return 0, false
	}
	if h.resetScheduler == nil {
		response.BadRequest(c, "openai reset scheduler is not enabled")
		return 0, false
	}
	return id, true
}

func (h *OpenAIOAuthHandler) ScheduleQuotaReset(c *gin.Context) {
	id, ok := h.scheduleAccountID(c)
	if !ok {
		return
	}
	var req struct {
		ScheduledAt time.Time `json:"scheduled_at" binding:"required"`
		PreviousID  string    `json:"previous_id" binding:"omitempty,uuid"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Expected scheduled_at in RFC3339 with time zone and optional previous_id")
		return
	}
	job, err := h.resetScheduler.ScheduleReset(c.Request.Context(), id, req.ScheduledAt, req.PreviousID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, job)
}

func (h *OpenAIOAuthHandler) CancelQuotaReset(c *gin.Context) {
	id, ok := h.scheduleAccountID(c)
	if !ok {
		return
	}
	revision, err := uuid.Parse(c.Param("revision"))
	if err != nil {
		response.BadRequest(c, "Invalid schedule ID")
		return
	}
	if err := h.resetScheduler.CancelResetSchedule(c.Request.Context(), id, revision.String()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"cancelled": true})
}
