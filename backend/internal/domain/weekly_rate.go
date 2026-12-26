package domain

// WeeklyRateConfig is persisted per group. Weights and buffer are percentages,
// not price discounts. A zero struct represents a group created before migration 255.
type WeeklyRateConfig struct {
	MinMultiplier    float64 `json:"min_multiplier"`
	MaxMultiplier    float64 `json:"max_multiplier"`
	Sensitivity      float64 `json:"sensitivity"`
	BufferPercent    float64 `json:"buffer_percent"`
	WeekendPercent   float64 `json:"weekend_percent"`
	NightPercent     float64 `json:"night_percent"`
	EarlyFinishHours float64 `json:"early_finish_hours"`
	FadeHours        float64 `json:"fade_hours"`
}

func DefaultWeeklyRateConfig() WeeklyRateConfig {
	return WeeklyRateConfig{
		MinMultiplier: 0.001, MaxMultiplier: 2, Sensitivity: 1, BufferPercent: 5,
		WeekendPercent: 50, NightPercent: 25, EarlyFinishHours: 2, FadeHours: 24,
	}
}

func (c WeeklyRateConfig) Effective() WeeklyRateConfig {
	if c == (WeeklyRateConfig{}) {
		return DefaultWeeklyRateConfig()
	}
	return c
}
