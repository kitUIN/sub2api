package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
)

const (
	CodexWeeklyWindowKey       = "codex_7d_window_id"
	CodexWeeklyResetPendingKey = "codex_7d_window_pending"
)

func weeklyID(accountID int64, seed string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:7d:%s", accountID, seed)))
	return fmt.Sprintf("7d_%x", sum[:16])
}

func weeklyIDForEnd(accountID int64, end, now time.Time) string {
	if accountID <= 0 || !end.After(now) {
		return ""
	}
	return weeklyID(accountID, strconv.FormatInt(end.Unix(), 10))
}

func storedCodexWeek(a *Account) string {
	id, _ := a.Extra[CodexWeeklyWindowKey].(string)
	if len(id) != 35 || !strings.HasPrefix(id, "7d_") {
		return ""
	}
	if _, err := hex.DecodeString(id[3:]); err != nil {
		return ""
	}
	return id
}

func codexWeekForEnd(accountID int64, end time.Time) string {
	return weeklyID(accountID, strconv.FormatInt(end.UTC().Round(time.Minute).Unix(), 10))
}

// Legacy snapshots have no stored ID. Use the same deterministic fallback on
// both read paths, then pin it on the first observation. Never anchor a relative
// countdown at the time of a read.
func codexWeeklyID(a *Account, now time.Time) string {
	if a == nil || a.ID <= 0 {
		return ""
	}
	if pending, _ := a.Extra[CodexWeeklyResetPendingKey].(bool); pending {
		return storedCodexWeek(a)
	}
	end, ok := openAICodexWindowResetAt(a.Extra, "7d")
	if !ok || !end.After(now) {
		return ""
	}
	if id := storedCodexWeek(a); id != "" {
		return id
	}
	return codexWeekForEnd(a.ID, end)
}

// Restore an existing cycle across countdown jitter. A reset can also clear
// usage without moving the end. Ignore small corrections except a return to 0.
func observeCodexWeek(a *Account, updates map[string]any, now time.Time) (id string, changed bool) {
	previous := codexWeeklyID(a, now)
	end, hasEnd := openAICodexWindowResetAt(updates, "7d")
	used, hasUsed := resolveAccountExtraNumber(updates, "codex_7d_used_percent")
	if !hasEnd && !hasUsed {
		return previous, false
	}
	oldEnd, _ := openAICodexWindowResetAt(a.Extra, "7d")
	if !hasEnd {
		end = oldEnd
	}
	pending, _ := a.Extra[CodexWeeklyResetPendingKey].(bool)
	if pending && (!hasUsed || !hasEnd || !end.After(now)) {
		return previous, false
	}
	if !end.After(now) {
		return "", false
	}
	previousUsed, known := resolveAccountExtraNumber(a.Extra, "codex_7d_used_percent")
	dropped := known && hasUsed && used >= 0 && used < previousUsed && (used == 0 || previousUsed-used >= 5)
	switch {
	case pending && previous != "":
		// The redeem response already started this window. Do not rotate twice.
		id = previous
		updates[CodexWeeklyResetPendingKey] = false
	case previous == "" || end.Sub(oldEnd).Abs() > time.Minute:
		id = codexWeekForEnd(a.ID, end)
	case dropped:
		id = weeklyID(a.ID, "reset:"+previous)
	default:
		id = previous
	}
	updates[CodexWeeklyWindowKey] = id
	return id, pending || id != previous
}

// The account snapshot belongs to the attempt that obtained the upstream
// response. An async write for an older generation must not undo a redemption.
type expectedWeekKey struct{}

var ErrCodexWeekChanged = errors.New("codex weekly quota snapshot superseded")

func WithExpectedCodexWeek(ctx context.Context, a *Account) context.Context {
	id, _ := a.Extra[CodexWeeklyWindowKey].(string)
	return context.WithValue(ctx, expectedWeekKey{}, id)
}

func ExpectedCodexWeek(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(expectedWeekKey{}).(string)
	return id, ok
}

func setAccountUsageHeaders(c *gin.Context, a *Account, windowID string) {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return
	}
	h := c.Writer.Header()
	h.Del(responseheaders.AccountID)
	h.Del(responseheaders.SevenDayWindowID)
	if a == nil || a.ID <= 0 {
		return
	}
	h.Set(responseheaders.AccountID, strconv.FormatInt(a.ID, 10))
	if windowID != "" {
		h.Set(responseheaders.SevenDayWindowID, windowID)
	}
}

func setModelUsageHeaders(c *gin.Context, a *Account, headers http.Header) {
	setAccountUsageHeaders(c, a, modelWeeklyID(a, headers))
}

func modelWeeklyID(a *Account, headers http.Header) string {
	var end time.Time
	switch a.Platform {
	case PlatformAnthropic:
		resetAt, err := strconv.ParseInt(headers.Get("anthropic-ratelimit-unified-7d-reset"), 10, 64)
		if err != nil {
			resetAt = int64(parseExtraFloat64(a.Extra["passive_usage_7d_reset"]))
		}
		end = time.Unix(resetAt, 0)
	case PlatformGrok:
		if billing, _ := grokBillingSnapshotFromExtra(a.Extra); billing != nil && billing.UsagePercent != nil {
			end, _ = parseTime(billing.PeriodEnd)
		}
	}
	return weeklyIDForEnd(a.ID, end, time.Now())
}

func (u *UsageInfo) setWeeklyID(accountID int64) {
	if u != nil && u.SevenDay != nil && u.SevenDay.ResetsAt != nil {
		u.SevenDay.WindowID = weeklyIDForEnd(accountID, *u.SevenDay.ResetsAt, time.Now())
	}
}
