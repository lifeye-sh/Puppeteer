package projectrelease

import (
	"time"

	"puppeteer/backend/internal/modules/automation"
	"puppeteer/backend/internal/platform/fault"
)

type TaskScheduleConfig struct {
	Owner    string `json:"owner"`
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	Misfire  string `json:"misfire,omitempty"`
	Overlap  string `json:"overlap,omitempty"`
}

// Preview validates the single scheduling owner and previews the platform's
// next five occurrences. Only the configuration belongs in a plan snapshot.
func (c TaskScheduleConfig) Preview(after time.Time) ([]time.Time, error) {
	switch c.Owner {
	case "system":
		if c != (TaskScheduleConfig{Owner: "system"}) {
			return nil, fault.Invalid
		}
		return nil, nil
	case "platform":
		if (c.Misfire != "skip" && c.Misfire != "fire_once") || c.Overlap != "skip" {
			return nil, fault.Invalid
		}
		return automation.NextOccurrences(c.Cron, c.Timezone, after.UTC(), 5)
	default:
		return nil, fault.Invalid
	}
}
