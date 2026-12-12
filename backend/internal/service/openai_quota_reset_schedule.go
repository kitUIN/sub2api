package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

var ErrOpenAIResetScheduleChanged = infraerrors.Conflict("OPENAI_RESET_SCHEDULE_CHANGED", "reset schedule changed or already started; refresh the account")

// Only the current revision is exposed. The ID is not an upstream credit ID.
type OpenAIQuotaResetSchedule struct {
	AccountID   int64      `json:"-"`
	ID          string     `json:"id"`
	ScheduledAt time.Time  `json:"scheduled_at"`
	Status      string     `json:"status"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ErrorCode   string     `json:"error_code,omitempty"`
}

type OpenAIQuotaResetScheduleRepository interface {
	Save(context.Context, *OpenAIQuotaResetSchedule, string) error
	Cancel(context.Context, int64, string) error
	List(context.Context, []int64) (map[int64]*OpenAIQuotaResetSchedule, error)
	ClaimDue(context.Context) (*OpenAIQuotaResetSchedule, error)
	Finish(context.Context, *OpenAIQuotaResetSchedule) error
}

func (s *OpenAIQuotaAutoResetService) ListResetSchedules(ctx context.Context, ids []int64) (map[int64]*OpenAIQuotaResetSchedule, error) {
	if len(ids) == 0 || s.schedules == nil {
		return nil, nil
	}
	return s.schedules.List(ctx, ids)
}

func (s *OpenAIQuotaAutoResetService) validateScheduledResetAccount(ctx context.Context, id int64, at time.Time) error {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account.IsShadow() {
		return ErrSparkShadowResetNotSupported
	}
	if !isOpenAIAutoResetCreditAccount(account) || !account.IsActive() || account.IsSyntheticUITest() ||
		(account.AutoPauseOnExpired && account.ExpiresAt != nil && !at.Before(*account.ExpiresAt)) {
		return infraerrors.BadRequest("OPENAI_RESET_SCHEDULE_INELIGIBLE", "an active OpenAI OAuth parent account is required at the scheduled time")
	}
	return nil
}

func (s *OpenAIQuotaAutoResetService) ScheduleReset(ctx context.Context, id int64, at time.Time, previousID string) (*OpenAIQuotaResetSchedule, error) {
	if s.schedules == nil {
		return nil, infraerrors.InternalServer("OPENAI_RESET_SCHEDULE_UNAVAILABLE", "reset scheduler is not configured")
	}
	if !at.After(time.Now()) || at.Nanosecond() != 0 {
		return nil, infraerrors.BadRequest("OPENAI_RESET_SCHEDULE_TIME_INVALID", "scheduled_at must be a future time with second precision")
	}
	if err := s.validateScheduledResetAccount(ctx, id, at); err != nil {
		return nil, err
	}
	job := &OpenAIQuotaResetSchedule{ID: uuid.NewString(), AccountID: id, ScheduledAt: at.UTC(), Status: "pending"}
	if err := s.schedules.Save(ctx, job, previousID); err != nil {
		return nil, err
	}
	return job, nil
}

func (s *OpenAIQuotaAutoResetService) CancelResetSchedule(ctx context.Context, id int64, revision string) error {
	if s.schedules == nil {
		return infraerrors.InternalServer("OPENAI_RESET_SCHEDULE_UNAVAILABLE", "reset scheduler is not configured")
	}
	// Cancellation must remain possible after an account is disabled.
	return s.schedules.Cancel(ctx, id, revision)
}

// One indexed poll per second per process. Only claim jobs for free workers;
// the ordinary minute scan and its queue never delay a scheduled redemption.
func (s *OpenAIQuotaAutoResetService) runResetSchedules() {
	defer s.wg.Done()
	busy := make(chan struct{}, openAIAutoResetWorkerCount)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		for len(busy) < cap(busy) && s.ctx.Err() == nil {
			job, err := s.schedules.ClaimDue(s.ctx)
			if err != nil {
				if s.ctx.Err() == nil {
					slog.Warn("openai_reset_schedule_claim_failed", "error", err)
				}
				break
			}
			if job == nil {
				break
			}
			if job.Status != "running" {
				s.auditResetSchedule(job)
				continue
			}
			busy <- struct{}{}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer func() { <-busy }()
				s.runScheduledReset(job)
			}()
		}
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *OpenAIQuotaAutoResetService) runScheduledReset(job *OpenAIQuotaResetSchedule) {
	ctx, cancel := context.WithTimeout(withOpenAIAutoResetContext(s.ctx), 50*time.Second)
	defer cancel()
	job.Status, job.ErrorCode = s.executeScheduledReset(ctx, job.AccountID)
	finishCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err := s.schedules.Finish(finishCtx, job); err != nil {
		slog.Error("openai_reset_schedule_finish_failed", "account_id", job.AccountID, "status", job.Status, "error", err)
	}
	s.auditResetSchedule(job)
}

func (s *OpenAIQuotaAutoResetService) executeScheduledReset(ctx context.Context, id int64) (status, code string) {
	if err := s.validateScheduledResetAccount(ctx, id, time.Now()); err != nil {
		return "failed", infraerrors.Reason(err)
	}
	usage, err := s.quota.QueryUsage(ctx, id)
	if err != nil || usage == nil || usage.RateLimitResetCredits == nil {
		return "failed", "RESET_CREDIT_QUERY_FAILED"
	}
	credits := usage.RateLimitResetCredits
	if credits.AvailableCount <= 0 {
		_ = s.quota.CacheResetCreditsSnapshot(ctx, id, credits)
		return "no_credit", ""
	}
	// The operator may have disabled the account during the upstream read.
	if err := s.validateScheduledResetAccount(ctx, id, time.Now()); err != nil {
		return "failed", infraerrors.Reason(err)
	}
	// The detail endpoint may still list a just-expired card. Ignore it, but
	// never guess which credit to use when any details are missing or invalid.
	candidates := make([]openAIAutoResetCreditCandidate, 0, len(usage.autoResetCandidates))
	now := time.Now()
	for _, c := range usage.autoResetCandidates {
		if expiresAt, parseErr := time.Parse(time.RFC3339, c.ExpiresAt); parseErr == nil && !expiresAt.After(now) {
			continue
		}
		candidates = append(candidates, c)
	}
	if len(usage.autoResetCandidates) < credits.AvailableCount {
		return "failed", "OPENAI_AUTO_RESET_CREDIT_DETAILS_INCOMPLETE"
	}
	if len(candidates) == 0 {
		return "no_credit", ""
	}
	cycle := shortOpenAIAutoResetHash(openAIAutoResetCycleSeed(usage))
	candidate, err := selectOpenAIAutoResetCandidate(candidates, len(candidates), nil, cycle)
	if err != nil {
		return "failed", infraerrors.Reason(err)
	}
	result, err := s.consumeResetCredit(ctx, id, candidate.ID, cycle)
	if err != nil {
		// The upstream may have accepted the request before a timeout.
		return "unknown", infraerrors.Reason(err)
	}
	redeemed := decodeOpenAIAutoResetConsumeResult(result.Data)
	switch strings.ToLower(strings.TrimSpace(redeemed.Code)) {
	case "no_credit":
		return "no_credit", ""
	case "ok", "success":
	default:
		if redeemed.WindowsReset <= 0 {
			return "unknown", "RESET_CREDIT_UNCONFIRMED"
		}
	}
	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	post := RunOpenAIQuotaResetPostProcess(postCtx, id, s.quota, s.recoverer, s.accountRepo.GetByID)
	// A recovery warning must never invite another consumption.
	return "success", post.WarningCode
}

func (s *OpenAIQuotaAutoResetService) auditResetSchedule(job *OpenAIQuotaResetSchedule) {
	if s.audit == nil {
		return
	}
	status := http.StatusOK
	if job.Status != "success" {
		status = http.StatusConflict
	}
	s.audit.Record(&AuditLog{
		ActorEmail: "system", ActorRole: "system", AuthMethod: "system",
		Action: "system.openai.reset_credit.scheduled", Method: "SYSTEM",
		Path: fmt.Sprintf("/system/openai/accounts/%d/scheduled-reset", job.AccountID), StatusCode: status,
		Extra: map[string]any{"account_id": job.AccountID, "scheduled_at": job.ScheduledAt, "result_code": job.Status, "error_code": job.ErrorCode},
	})
}
