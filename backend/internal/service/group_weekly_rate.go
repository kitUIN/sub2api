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
)

var weeklyRateBeijing = time.FixedZone("UTC+8", 8*3600)

func validateWeeklyRateMode(platform, mode string) error {
	if mode == "" || (platform == PlatformOpenAI && (mode == WeeklyRateStandard || mode == WeeklyRateWeekend)) {
		return nil
	}
	return infraerrors.BadRequest("INVALID_WEEKLY_RATE_MODE", "weekly_rate_mode requires an OpenAI group and must be standard, weekend or empty")
}

// A missing object preserves the whole saved policy. An explicit object replaces it,
// including legitimate zero weights, zero buffer or a disabled end-of-week taper.
func normalizeWeeklyRateConfig(platform string, saved WeeklyRateConfig, next *WeeklyRateConfig) (WeeklyRateConfig, error) {
	if platform != PlatformOpenAI {
		if next != nil {
			return WeeklyRateConfig{}, infraerrors.BadRequest("INVALID_WEEKLY_RATE_CONFIG", "weekly_rate_config requires an OpenAI group")
		}
		return WeeklyRateConfig{}, nil
	}
	if next == nil {
		return saved, nil
	}
	c := *next
	if !validWeeklyRateConfig(c) {
		return WeeklyRateConfig{}, infraerrors.BadRequest("INVALID_WEEKLY_RATE_CONFIG", "invalid weekly rate limits, percentages, sensitivity or reset timing")
	}
	return c, nil
}

func validWeeklyRateConfig(c WeeklyRateConfig) bool {
	percent := func(n float64) bool { return n >= 0 && n <= 100 }
	precise := func(n float64) bool { return math.Round(n*10000)/10000 == n }
	return c.MinMultiplier >= 0.001 && c.MinMultiplier <= 1 && precise(c.MinMultiplier) &&
		c.MaxMultiplier >= 1 && c.MaxMultiplier <= 2 && precise(c.MaxMultiplier) &&
		c.Sensitivity >= 0.1 && c.Sensitivity <= 5 &&
		percent(c.BufferPercent) && percent(c.WeekendPercent) && percent(c.NightPercent) &&
		c.EarlyFinishHours >= 0 && c.EarlyFinishHours <= 48 &&
		c.FadeHours >= c.EarlyFinishHours && c.FadeHours <= 168
}

// WeeklyRateQuote is the internal quote used for billing and admin diagnostics.
type WeeklyRateQuote struct {
	Status                  string     `json:"status"`
	Multiplier              float64    `json:"multiplier"`
	RemainingPercent        float64    `json:"remaining_percent,omitempty"`
	PlannedRemainingPercent float64    `json:"planned_remaining_percent,omitempty"`
	ResetAt                 *time.Time `json:"reset_at,omitempty"`
	QuotedAt                *time.Time `json:"quoted_at,omitempty"`
}

func (g *Group) weeklyRateEnabled() bool {
	return g != nil && g.Platform == PlatformOpenAI &&
		(g.WeeklyRateMode == WeeklyRateStandard || g.WeeklyRateMode == WeeklyRateWeekend)
}

// WeeklyRateSnapshot contains only the values needed to seed a group preview.
// Explicit zero remaining means exhaustion, not a missing reading.
type WeeklyRateSnapshot struct {
	RemainingPercent float64   `json:"remaining_percent"`
	ResetAt          time.Time `json:"reset_at"`
	QuotedAt         time.Time `json:"quoted_at"`
}

func (q *WeeklyRateQuote) snapshot() *WeeklyRateSnapshot {
	if q == nil || (q.Status != "active" && q.Status != "exhausted") || q.ResetAt == nil || q.QuotedAt == nil {
		return nil
	}
	return &WeeklyRateSnapshot{RemainingPercent: q.RemainingPercent, ResetAt: *q.ResetAt, QuotedAt: *q.QuotedAt}
}

// WeeklyRatePolicy exposes the group rules and, for signed-in users, the latest
// valid quota reading. Never include the underlying account or its metadata.
type WeeklyRatePolicy struct {
	Weekend            bool                `json:"weekend"`
	Config             WeeklyRateConfig    `json:"config"`
	FallbackMultiplier float64             `json:"fallback_multiplier"`
	Snapshot           *WeeklyRateSnapshot `json:"snapshot,omitempty"`
}

func (g *Group) PublicWeeklyRatePolicy() *WeeklyRatePolicy {
	if !g.weeklyRateEnabled() {
		return nil
	}
	c := g.WeeklyRateConfig.Effective()
	if !validWeeklyRateConfig(c) {
		return nil
	}
	return &WeeklyRatePolicy{
		Weekend:            g.WeeklyRateMode == WeeklyRateWeekend,
		Config:             c,
		FallbackMultiplier: g.RateMultiplier,
		Snapshot:           g.WeeklyRate.snapshot(),
	}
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
// regular hours and 8 low-usage hours. Weekend days have a uniform rate,
// including 00:00–08:00. Weights only affect the plan, never the price directly.
func weeklyPlannedRemaining(from, reset time.Time, weekendMode bool, c WeeklyRateConfig) float64 {
	if reset.Sub(from) >= weeklyRateWindow {
		return 1
	}
	weekend := 1.0
	if weekendMode {
		weekend = c.WeekendPercent / 100
	}
	night := c.NightPercent / 100
	total := 0.0
	for t := from.In(weeklyRateBeijing); t.Before(reset); {
		midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, weeklyRateBeijing)
		next := midnight.Add(24 * time.Hour)
		rate := 1.0 / (16 + 8*night)
		if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			rate = weekend / 24
		} else if t.Hour() < 8 {
			next = midnight.Add(8 * time.Hour)
			rate *= night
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
	q.QuotedAt = &now
	if used >= 100 {
		q.Status = "exhausted"
		return q
	}

	c := g.WeeklyRateConfig.Effective()
	if !validWeeklyRateConfig(c) {
		q.Status = "unavailable"
		return q
	}
	weekend := g.WeeklyRateMode == WeeklyRateWeekend
	planned := weeklyPlannedRemaining(now, reset, weekend, c)
	grace := time.Duration(c.EarlyFinishHours * float64(time.Hour))
	tail := weeklyPlannedRemaining(reset.Add(-grace), reset, weekend, c)
	// Both schedules start at 100%. The interval between them is billed at 1x.
	early := math.Max(0, (planned-tail)/(1-tail))
	actual := (100 - used) / 100
	reference := math.Min(planned, math.Max(early, actual))
	buffer := math.Min(c.BufferPercent/100, planned)
	rate := math.Pow((reference+buffer)/(actual+buffer), c.Sensitivity)
	rate = math.Min(c.MaxMultiplier, math.Max(c.MinMultiplier, rate))
	// Fade only the premium. Equal endpoints mean a step, including 0/0 (off).
	if rate > 1 && left.Hours() < c.FadeHours {
		if left <= grace {
			rate = 1
		} else {
			share := (left.Hours() - c.EarlyFinishHours) / (c.FadeHours - c.EarlyFinishHours)
			rate = 1 + (rate-1)*share
		}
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
	loadWeeklyRates(ctx, repo, false, groups...)
}

// Admin editors can preview a fixed-rate group before enabling dynamic pricing.
// Keep the preview separate from the quote and batch the lookup for paged lists.
func loadWeeklyRates(ctx context.Context, repo GroupRepository, adminPreview bool, groups ...*Group) {
	var ids []int64
	eligible := func(g *Group) bool {
		return g.weeklyRateEnabled() || (adminPreview && g != nil && g.Platform == PlatformOpenAI)
	}
	for _, g := range groups {
		if eligible(g) {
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
		if !eligible(g) {
			continue
		}
		g.WeeklyRatePreview = nil
		if !g.weeklyRateEnabled() {
			g.WeeklyRate = nil
			if ok && err == nil {
				g.WeeklyRatePreview = g.quoteWeeklyRate(snapshots[g.ID], now).snapshot()
			}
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
