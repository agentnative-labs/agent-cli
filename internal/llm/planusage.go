package llm

import (
	"math"
	"net/http"
	"strconv"
	"time"
)

// PlanWindow is one usage window of a subscription plan, as the provider reports it.
type PlanWindow struct {
	// Minutes is the window length; it identifies the window, since providers name them differently.
	Minutes     int       `json:"minutes"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
}

const (
	maxUsedPercent = 100
	// maxResetAhead bounds a believable reset time; milliseconds read as seconds land far beyond it.
	maxResetAhead = 400 * 24 * time.Hour
)

// NewPlanWindow builds a window from a provider's raw numbers. It reports false for a
// percent that is not finite; any other is clamped to 0..100. A reset (Unix seconds)
// outside 0 to maxResetAhead after now leaves ResetsAt zero, which means unknown.
func NewPlanWindow(minutes int, usedPercent float64, resetUnix int64, now time.Time) (PlanWindow, bool) {
	if math.IsNaN(usedPercent) || math.IsInf(usedPercent, 0) {
		return PlanWindow{}, false
	}
	w := PlanWindow{Minutes: minutes, UsedPercent: min(max(usedPercent, 0), maxUsedPercent)}
	if resetUnix > 0 && resetUnix <= now.Add(maxResetAhead).Unix() {
		w.ResetsAt = time.Unix(resetUnix, 0)
	}
	return w, true
}

// The Codex CLI reads plan usage from these response headers. The Responses endpoint used
// here did not send them when measured on 2026-12-23; the parser stays in case it does.
// Primary and secondary are not fixed window lengths.
const (
	HeaderPrimaryUsedPercent     = "x-codex-primary-used-percent"
	HeaderPrimaryWindowMinutes   = "x-codex-primary-window-minutes"
	HeaderPrimaryResetAt         = "x-codex-primary-reset-at"
	HeaderSecondaryUsedPercent   = "x-codex-secondary-used-percent"
	HeaderSecondaryWindowMinutes = "x-codex-secondary-window-minutes"
	HeaderSecondaryResetAt       = "x-codex-secondary-reset-at"
)

var planHeaders = [][3]string{
	{HeaderPrimaryUsedPercent, HeaderPrimaryWindowMinutes, HeaderPrimaryResetAt},
	{HeaderSecondaryUsedPercent, HeaderSecondaryWindowMinutes, HeaderSecondaryResetAt},
}

// headerPlanUsage returns the windows whose used percent and length both parse; a missing
// or unparsable reset leaves ResetsAt zero.
func headerPlanUsage(h http.Header, now time.Time) []PlanWindow {
	var out []PlanWindow
	for _, names := range planHeaders {
		pct, err := strconv.ParseFloat(h.Get(names[0]), 64)
		if err != nil {
			continue
		}
		minutes, err := strconv.Atoi(h.Get(names[1]))
		if err != nil || minutes <= 0 {
			continue
		}
		// A failed parse gives 0 or an extreme value, and NewPlanWindow takes both as unknown.
		reset, _ := strconv.ParseInt(h.Get(names[2]), 10, 64)
		if w, ok := NewPlanWindow(minutes, pct, reset, now); ok {
			out = append(out, w)
		}
	}
	return out
}
