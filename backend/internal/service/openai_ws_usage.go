package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/sjson"
)

// The downstream upgrade precedes account selection. Keep attribution on the
// upstream-to-client path, scoped to one account attempt, never on gin.Context
// or the pooled connection. The scheduler's account snapshot is read-only.
type openAIWSUsage struct {
	svc      *OpenAIGatewayService
	account  Account
	codex    bool
	windowID string
}

func (s *OpenAIGatewayService) newOpenAIWSUsage(ctx context.Context, a *Account, refresh bool, headers http.Header) *openAIWSUsage {
	u := &openAIWSUsage{
		svc:     s,
		account: Account{ID: a.ID, Platform: a.Platform, Type: a.Type, ParentAccountID: a.ParentAccountID, Extra: maps.Clone(a.Extra)},
		codex:   usesCodexUsageSnapshot(a),
	}
	if refresh {
		u.refresh(ctx, false)
	}
	if u.codex {
		u.observe(ctx, ParseCodexRateLimitHeaders(headers))
	} else {
		u.windowID = modelWeeklyID(&u.account, headers)
	}
	return u
}

// Once per subsequent turn, pick up a reset made by an admin or another
// connection. A cache failure must not fail a model request. On a CAS conflict
// bypass the cache: a newer generation is already committed in the database.
func (u *openAIWSUsage) refresh(ctx context.Context, conflict bool) {
	if !u.codex && u.account.Platform != PlatformGrok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var latest *Account
	var err error
	if !conflict && u.svc.schedulerSnapshot != nil {
		latest, err = u.svc.schedulerSnapshot.GetAccount(ctx, u.account.ID)
	} else if u.svc.accountRepo != nil {
		latest, err = u.svc.accountRepo.GetByID(ctx, u.account.ID)
	}
	if err == nil && latest != nil && latest.ID == u.account.ID {
		// Ordinary percentage writes are throttled. Don't lose a newer local
		// reading that a subsequent usage drop should be compared against.
		if conflict || !u.codex || !u.hasNewerObservation(latest) {
			u.account.Extra = maps.Clone(latest.Extra)
		}
	}
	if u.codex {
		u.windowID = codexWeeklyID(&u.account, time.Now())
	} else {
		u.windowID = modelWeeklyID(&u.account, nil)
	}
}

func (u *openAIWSUsage) hasNewerObservation(latest *Account) bool {
	pending, _ := u.account.Extra[CodexWeeklyResetPendingKey].(bool)
	latestPending, _ := latest.Extra[CodexWeeklyResetPendingKey].(bool)
	if pending != latestPending || storedCodexWeek(&u.account) != storedCodexWeek(latest) {
		return false
	}
	local, _ := u.account.Extra["codex_usage_updated_at"].(string)
	remote, _ := latest.Extra["codex_usage_updated_at"].(string)
	localTime, _ := parseTime(local)
	remoteTime, _ := parseTime(remote)
	return localTime.After(remoteTime)
}

func (u *openAIWSUsage) observe(ctx context.Context, snapshot *OpenAICodexUsageSnapshot) {
	id, updates, err := u.svc.recordCodexSnapshot(ctx, &u.account, snapshot, true)
	if errors.Is(err, ErrCodexWeekChanged) {
		u.refresh(ctx, true)
		return
	}
	u.windowID = id
	mergeAccountExtra(&u.account, updates)
}

func (u *openAIWSUsage) observeEvent(ctx context.Context, eventType string, payload []byte) {
	if eventType != "codex.rate_limits" || !u.codex || u.account.IsShadow() {
		return
	}
	if snapshot := parseCodexRateLimitEvent(payload, time.Now()); snapshot != nil {
		u.observe(ctx, snapshot)
	}
}

// Only stamp the client copy. Upstream usage accounting, tool replay and
// failover must see the unmodified envelope. Replace any upstream attribution.
func (u *openAIWSUsage) clientEvent(eventType string, payload []byte) []byte {
	if u.account.ID <= 0 || (eventType != "response.created" && eventType != "response.completed" && eventType != "response.done") {
		return payload
	}
	metadata := struct {
		AccountID int64  `json:"account_id"`
		WindowID  string `json:"seven_day_window_id,omitempty"`
	}{u.account.ID, u.windowID}
	out, err := sjson.SetBytes(payload, "sub2api", metadata)
	if err != nil {
		return payload
	}
	return out
}

type codexEventWindow struct {
	UsedPercent       *float64 `json:"used_percent"`
	WindowMinutes     int      `json:"window_minutes"`
	ResetAt           int      `json:"reset_at"`
	ResetAfterSeconds *int     `json:"reset_after_seconds"`
}

func (w *codexEventWindow) values(now time.Time) (*float64, *int, *int) {
	if w == nil || w.WindowMinutes <= 0 || (w.UsedPercent != nil && (*w.UsedPercent < 0 || *w.UsedPercent > 100)) {
		return nil, nil, nil
	}
	delay := w.ResetAfterSeconds
	if w.ResetAt != 0 {
		delay = codexResetDelay(w.ResetAt, now)
		if delay == nil {
			return nil, nil, nil
		}
	}
	if (delay == nil && w.UsedPercent == nil) || (delay != nil && (*delay <= 0 || *delay > 8*86400)) {
		return nil, nil, nil
	}
	return w.UsedPercent, delay, &w.WindowMinutes
}

func parseCodexRateLimitEvent(payload []byte, now time.Time) *OpenAICodexUsageSnapshot {
	var event struct {
		MeteredLimitName string `json:"metered_limit_name"`
		LimitName        string `json:"limit_name"`
		RateLimits       struct {
			Primary   *codexEventWindow `json:"primary"`
			Secondary *codexEventWindow `json:"secondary"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return nil
	}
	// Feature-specific limits (e.g. codex_bengalfox) aren't the global pool.
	limit := strings.TrimSpace(event.MeteredLimitName)
	if limit == "" {
		limit = strings.TrimSpace(event.LimitName)
	}
	if limit != "" && !strings.EqualFold(limit, "codex") {
		return nil
	}
	snapshot := &OpenAICodexUsageSnapshot{UpdatedAt: now.Format(time.RFC3339)}
	snapshot.PrimaryUsedPercent, snapshot.PrimaryResetAfterSeconds, snapshot.PrimaryWindowMinutes = event.RateLimits.Primary.values(now)
	snapshot.SecondaryUsedPercent, snapshot.SecondaryResetAfterSeconds, snapshot.SecondaryWindowMinutes = event.RateLimits.Secondary.values(now)
	if snapshot.PrimaryWindowMinutes == nil && snapshot.SecondaryWindowMinutes == nil {
		return nil
	}
	return snapshot
}
