package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const openAIResetExpiryTrigger = "expiry"

func (c OpenAIAutoResetCreditConfig) expiryDue(at, now time.Time) bool {
	return c.Enabled && c.ExpiryEnabled && at.After(now) && at.Sub(now) <= time.Duration(c.ExpiryMinutes)*time.Minute
}

func openAIResetAccountEnabled(a *Account, now time.Time) bool {
	return isOpenAIAutoResetCreditAccount(a) && a.IsActive() && a.Schedulable && !a.IsSyntheticUITest() &&
		(!a.AutoPauseOnExpired || a.ExpiresAt == nil || now.Before(*a.ExpiresAt))
}

// Cached times can wake up a worker, never authorize a redemption. Usage
// headers may keep codex_usage_updated_at fresh even when no cards were read.
func openAIResetExpiryCheckDue(extra map[string]any, c OpenAIAutoResetCreditConfig, state *OpenAIAutoResetCreditState, now time.Time) bool {
	if !c.Enabled || !c.ExpiryEnabled {
		return false
	}
	if state != nil {
		switch state.Status {
		case OpenAIAutoResetStatusChecking, OpenAIAutoResetStatusResetting, OpenAIAutoResetStatusSuccess:
			if at, err := time.Parse(time.RFC3339, state.CheckedAt); err == nil && now.Sub(at) < time.Minute && !at.After(now) {
				return false
			}
		case OpenAIAutoResetStatusFailed:
			if state.pendingExpiry(now) {
				return true
			}
		}
	}
	var snapshot OpenAIRateLimitResetCredits
	if raw := extra[openaiQuotaResetCreditsKey]; raw != nil {
		data, err := json.Marshal(raw)
		if err == nil && json.Unmarshal(data, &snapshot) == nil {
			known := false
			for _, credit := range snapshot.Credits {
				at, err := time.Parse(time.RFC3339, credit.ExpiresAt)
				if err != nil || !at.After(now) {
					continue
				}
				if c.expiryDue(at, now) {
					return true
				}
				known = true
			}
			if known && len(snapshot.Credits) >= snapshot.AvailableCount {
				return false
			}
		}
	}
	// No usable local dates. Discover cards at most once per regular cache
	// interval, independently of passive usage headers.
	if state != nil && state.Status == OpenAIAutoResetStatusFailed && state.TriggerWindow == openAIResetExpiryTrigger {
		// Discovery itself failed. Respect the retry time instead of treating
		// the unsuccessful query as a confirmed ten-minute no-credit result.
		return true
	}
	return openAIAutoResetStateStale(state, now)
}

// Some upstream snapshots briefly include expired entries. Require a complete
// list and a unique ID for each live card before making a time-based decision.
func openAIResetLiveCredits(candidates []openAIAutoResetCreditCandidate, available int, now time.Time) ([]openAIAutoResetCreditCandidate, error) {
	incomplete := infraerrors.Conflict("OPENAI_AUTO_RESET_CREDIT_DETAILS_INCOMPLETE", "reset credit details are incomplete")
	if len(candidates) < available {
		return nil, incomplete
	}
	live := make([]openAIAutoResetCreditCandidate, 0, len(candidates))
	ids := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		at, err := time.Parse(time.RFC3339, candidate.ExpiresAt)
		if err != nil {
			return nil, infraerrors.Conflict("OPENAI_AUTO_RESET_CREDIT_EXPIRY_INVALID", "reset credit expiration is invalid")
		}
		if !at.After(now) {
			continue
		}
		candidate.ID = strings.TrimSpace(candidate.ID)
		if candidate.ID == "" {
			return nil, infraerrors.Conflict("OPENAI_AUTO_RESET_CREDIT_ID_MISSING", "reset credit id is missing")
		}
		if ids[candidate.ID] {
			return nil, incomplete
		}
		ids[candidate.ID] = true
		live = append(live, candidate)
	}
	if len(live) != available && len(candidates) != available {
		return nil, incomplete
	}
	return live, nil
}

// An ambiguous redemption stays bound to its original credit even across a
// rolling quota window. Only a confirmed result or expiration releases it.
func (s *OpenAIAutoResetCreditState) pendingExpiry(now time.Time) bool {
	if s == nil || s.PendingExpiry == "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, s.PendingExpiry)
	return err != nil || at.After(now)
}

// Apply the same earliest-credit rule for a threshold and an expiry that
// coincide. An empty candidate means none of the enabled triggers is due.
func selectOpenAIResetForAssessment(usage *OpenAIQuotaUsage, config OpenAIAutoResetCreditConfig, assessment *openAIAutoResetAssessment, previous *OpenAIAutoResetCreditState, cycle string, now time.Time) (openAIAutoResetCreditCandidate, error) {
	available := usage.RateLimitResetCredits.AvailableCount
	candidates := usage.autoResetCandidates
	if !config.ExpiryEnabled && !previous.pendingExpiry(now) {
		return selectOpenAIAutoResetCandidate(candidates, available, previous, cycle)
	}
	live, err := openAIResetLiveCredits(candidates, available, now)
	if err != nil || len(live) == 0 {
		return openAIAutoResetCreditCandidate{}, err
	}
	first, err := selectOpenAIAutoResetCandidate(live, len(live), nil, cycle)
	if err != nil {
		return openAIAutoResetCreditCandidate{}, err
	}
	at, _ := time.Parse(time.RFC3339, first.ExpiresAt)
	due := config.expiryDue(at, now)
	if !assessment.resetReached && !due {
		return openAIAutoResetCreditCandidate{}, nil
	}
	if due {
		assessment.triggerWindow = openAIResetExpiryTrigger
		assessment.expiryMinutes = config.ExpiryMinutes
	}
	if previous != nil && previous.AttemptCreditHash != "" {
		sameCredit := previous.AttemptCreditHash == shortOpenAIAutoResetHash(first.ID)
		// An upstream read can lag a confirmed redemption. Do not post it
		// again even if the 5h/7d reset timestamps have already changed.
		if previous.AttemptConfirmed && sameCredit {
			return openAIAutoResetCreditCandidate{}, nil
		}
		if previous.pendingExpiry(now) {
			original, err := time.Parse(time.RFC3339, previous.PendingExpiry)
			if err != nil || !sameCredit || !at.Equal(original) {
				return openAIAutoResetCreditCandidate{}, infraerrors.Conflict("OPENAI_AUTO_RESET_ORIGINAL_CREDIT_UNAVAILABLE", "cannot verify the original expiring credit")
			}
		} else if previous.PendingExpiry == "" && previous.AttemptCycleHash == cycle && !sameCredit && !(due && previous.AttemptConfirmed) {
			return openAIAutoResetCreditCandidate{}, infraerrors.Conflict("OPENAI_AUTO_RESET_ORIGINAL_CREDIT_UNAVAILABLE", "cannot verify the original reset credit")
		}
	}
	return first, nil
}

// The minute scanner is local. When a live expiry check fails, leave time
// for upstream recovery and honor a longer Retry-After, including HTTP dates.
func openAIResetExpiryRetryAt(state *OpenAIAutoResetCreditState, err error, now time.Time) time.Time {
	delay := time.Minute
	if expiresAt, parseErr := time.Parse(time.RFC3339, state.PendingExpiry); parseErr != nil || expiresAt.Sub(now) > 5*time.Minute {
		delay = 2 * time.Minute
	}
	if infraerrors.Code(err) == http.StatusTooManyRequests {
		delay = 2 * time.Minute
		if requested := time.Duration(RetryAfterSecondsFromError(err)) * time.Second; requested > delay {
			delay = requested
		}
	}
	return now.Add(delay)
}

func openAIExpiryLimitError(headers http.Header) error {
	err := infraerrors.New(http.StatusTooManyRequests, "OPENAI_AUTO_RESET_RATE_LIMITED", "reset credit check was rate limited")
	now := time.Now()
	if until := parseRetryAfterResetTime(headers, now); until != nil && until.After(now) {
		seconds := int(until.Sub(now)/time.Second) + 1
		return err.WithMetadata(map[string]string{"retry_after": strconv.Itoa(seconds)})
	}
	return err
}

type openAIExpiryProbeKey struct{}

// Carried only between the internal worker and the final upstream POST.
type openAIResetExpiryKey struct{}

func withOpenAIResetExpiry(ctx context.Context, expiresAt string) context.Context {
	at, _ := time.Parse(time.RFC3339, expiresAt)
	return context.WithValue(ctx, openAIResetExpiryKey{}, at)
}
