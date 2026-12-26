package service

import (
	"context"
	"log/slog"
	"math"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	WeeklyRateStandard = "standard"
	WeeklyRateWeekend  = "weekend"
	weeklyRateWindow   = 7 * 24 * time.Hour
	weeklyRateEarly    = 2 * time.Hour
	weeklyRateFade     = 24 * time.Hour
)

var weeklyRateBeijing = time.FixedZone("UTC+8", 8*3600)

func validateWeeklyRateMode(platform, mode string) error {
	if mode == "" || (platform == PlatformOpenAI && (mode == WeeklyRateStandard || mode == WeeklyRateWeekend)) {
		return nil
	}
	return infraerrors.BadRequest("INVALID_WEEKLY_RATE_MODE", "weekly_rate_mode requires an OpenAI group and must be standard, weekend or empty")
}

// WeeklyRateQuote is a per-request snapshot. Quota details are admin-only.
type WeeklyRateQuote struct {
	Status                  string     `json:"status"`
	Multiplier              float64    `json:"multiplier"`
	RemainingPercent        float64    `json:"remaining_percent,omitempty"`
	PlannedRemainingPercent float64    `json:"planned_remaining_percent,omitempty"`
	ResetAt                 *time.Time `json:"reset_at,omitempty"`
}

func (g *Group) weeklyRateEnabled() bool {
	return g != nil && g.Platform == PlatformOpenAI &&
		(g.WeeklyRateMode == WeeklyRateStandard || g.WeeklyRateMode == WeeklyRateWeekend)
}

// DefaultRateMultiplier returns the group's rate before user overrides and peak pricing.
// A missing or invalid snapshot always leaves the configured static rate intact.
func (g *Group) DefaultRateMultiplier() float64 {
	if g.weeklyRateEnabled() && g.WeeklyRate != nil && g.WeeklyRate.Status == "active" {
		return g.WeeklyRate.Multiplier
	}
	return g.RateMultiplier
}

// Integrate the quota schedule between arbitrary instants. A weekday has 16
// regular hours and 8 quarter-weight hours. Weekend days have a uniform rate,
// including 00:00–08:00. Weights only affect the plan, never the price directly.
func weeklyPlannedRemaining(from, reset time.Time, weekendMode bool) float64 {
	if reset.Sub(from) >= weeklyRateWindow {
		return 1
	}
	weekend := 1.0
	if weekendMode {
		weekend = 0.5
	}
	total := 0.0
	for t := from.In(weeklyRateBeijing); t.Before(reset); {
		midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, weeklyRateBeijing)
		next := midnight.Add(24 * time.Hour)
		rate := 1.0 / 18
		if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			rate = weekend / 24
		} else if t.Hour() < 8 {
			next = midnight.Add(8 * time.Hour)
			rate *= 0.25
		}
		if next.After(reset) {
			next = reset
		}
		total += next.Sub(t).Hours() * rate
		t = next
	}
	return math.Min(1, total/(5+2*weekend))
}

func (g *Group) quoteWeeklyRate(extra map[string]any, now time.Time) *WeeklyRateQuote {
	q := &WeeklyRateQuote{Status: "account", Multiplier: g.RateMultiplier}
	if extra == nil {
		return q
	}
	q.Status = "snapshot"
	pending, _ := extra[CodexWeeklyResetPendingKey].(bool)
	used, known := resolveAccountExtraNumber(extra, "codex_7d_used_percent")
	reset, valid := openAICodexWindowResetAt(extra, "7d")
	left := reset.Sub(now)
	if pending || !known || math.IsNaN(used) || math.IsInf(used, 0) || used < 0 ||
		!valid || left <= 0 || left > weeklyRateWindow {
		return q
	}
	if extra["codex_7d_window_minutes"] != nil {
		if minutes, ok := resolveAccountExtraNumber(extra, "codex_7d_window_minutes"); !ok || minutes != weeklyRateWindow.Minutes() {
			return q
		}
	}
	q.ResetAt = &reset
	if used >= 100 {
		q.Status = "exhausted"
		return q
	}

	weekend := g.WeeklyRateMode == WeeklyRateWeekend
	planned := weeklyPlannedRemaining(now, reset, weekend)
	tail := weeklyPlannedRemaining(reset.Add(-weeklyRateEarly), reset, weekend)
	// Finishing up to two hours early is normal. Keep both schedules anchored
	// at 100% at cycle start and charge 1x everywhere between them.
	early := math.Max(0, (planned-tail)/(1-tail))
	actual := (100 - used) / 100
	reference := math.Min(planned, math.Max(early, actual))
	buffer := math.Min(0.05, planned)
	rate := math.Min(2, math.Max(0.001, (reference+buffer)/(actual+buffer)))
	if rate > 1 {
		// Fade only the premium. A slow group can still use its remaining quota.
		share := math.Min(1, math.Max(0, float64(left-weeklyRateEarly)/float64(weeklyRateFade-weeklyRateEarly)))
		rate = 1 + (rate-1)*share
	}
	q.Status = "active"
	q.Multiplier = math.Round(rate*10000) / 10000
	q.RemainingPercent = 100 - used
	q.PlannedRemainingPercent = planned * 100
	return q
}

// Read only local quota metadata for groups with exactly one eligible binding.
// Do not probe upstream, redeem credits or rewrite groups.rate_multiplier.
type weeklyRateReader interface {
	WeeklyRateSnapshots(context.Context, []int64) (map[int64]map[string]any, error)
}

func attachWeeklyRates(ctx context.Context, repo GroupRepository, groups ...*Group) {
	var ids []int64
	for _, g := range groups {
		if g.weeklyRateEnabled() {
			ids = append(ids, g.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	reader, ok := repo.(weeklyRateReader)
	var snapshots map[int64]map[string]any
	var err error
	if ok {
		snapshots, err = reader.WeeklyRateSnapshots(ctx, ids)
		if err != nil {
			slog.WarnContext(ctx, "weekly rate snapshot unavailable, using configured rate", "error", err)
		}
	}
	now := time.Now()
	for _, g := range groups {
		if !g.weeklyRateEnabled() {
			continue
		}
		if !ok || err != nil {
			g.WeeklyRate = &WeeklyRateQuote{Status: "unavailable", Multiplier: g.RateMultiplier}
			continue
		}
		g.WeeklyRate = g.quoteWeeklyRate(snapshots[g.ID], now)
	}
}

func attachGroupListWeeklyRates(ctx context.Context, repo GroupRepository, groups []Group) {
	var enabled []*Group
	for i := range groups {
		if groups[i].weeklyRateEnabled() {
			enabled = append(enabled, &groups[i])
		}
	}
	attachWeeklyRates(ctx, repo, enabled...)
}

func (s *APIKeyService) attachKeyWeeklyRates(ctx context.Context, keys []APIKey) {
	var enabled []*Group
	for i := range keys {
		if g := keys[i].Group; g.weeklyRateEnabled() {
			copyGroup := *g
			keys[i].Group = &copyGroup
			enabled = append(enabled, &copyGroup)
		}
	}
	attachWeeklyRates(ctx, s.groupRepo, enabled...)
}

func (s *SubscriptionService) attachSubscriptionWeeklyRates(ctx context.Context, subs []UserSubscription) {
	var enabled []*Group
	for i := range subs {
		if g := subs[i].Group; g.weeklyRateEnabled() {
			copyGroup := *g
			subs[i].Group = &copyGroup
			enabled = append(enabled, &copyGroup)
		}
	}
	attachWeeklyRates(ctx, s.groupRepo, enabled...)
}
