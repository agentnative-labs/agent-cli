package claudecode

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// windowMinutes maps Claude Code's window names to their length; other windows (per model,
// overage) are not plan-wide and are ignored.
var windowMinutes = map[string]int{
	"five_hour": 300,
	"seven_day": 10080,
}

const (
	percentScale = 100
	// maxFraction is the largest utilization read as a fraction.
	maxFraction = 1
)

// rateLimitStatus is the part of a rate_limit_event's payload the warning needs. ResetsAt
// is raw so an unexpected type costs only the time, not the warning.
type rateLimitStatus struct {
	Status   string          `json:"status"`
	ResetsAt json.RawMessage `json:"resetsAt"`
}

// usageWindow keeps its values raw, so an unexpected one costs only itself.
type usageWindow struct {
	Utilization json.RawMessage `json:"utilization"`
	ResetsAt    json.RawMessage `json:"resetsAt"`
}

// rateLimitUsage is the plan usage part of the same payload. UnifiedWindows is
// undocumented, so it stays raw and the single window named by RateLimitType is the fallback.
type rateLimitUsage struct {
	usageWindow
	RateLimitType  json.RawMessage `json:"rateLimitType"`
	UnifiedWindows json.RawMessage `json:"unifiedWindows"`
}

// rateLimit decodes the warning and the plan usage separately, so a change in the
// undocumented usage fields cannot hide the warning.
func (p *parser) rateLimit(info json.RawMessage) {
	var s *rateLimitStatus
	if json.Unmarshal(info, &s) == nil && s != nil && s.Status != rateLimitAllowed {
		var resetsAt int64
		if json.Unmarshal(s.ResetsAt, &resetsAt) != nil {
			resetsAt = 0
		}
		p.sink(Event{Kind: EventRateLimit, Text: fmt.Sprintf("Claude Code rate limit status %s, resets at %s", s.Status, resetTime(resetsAt))})
	}
	if w := planWindows(info, p.now()); len(w) > 0 {
		p.sink(Event{Kind: EventPlanUsage, Windows: w})
	}
}

// planWindows returns the known windows that carry a readable utilization, shortest first;
// a payload that does not decode has none.
func planWindows(info json.RawMessage, now time.Time) []llm.PlanWindow {
	var u rateLimitUsage
	if json.Unmarshal(info, &u) != nil {
		return nil
	}
	var out []llm.PlanWindow
	add := func(name string, w usageWindow) {
		if pw, ok := planWindow(name, w, now); ok {
			out = append(out, pw)
		}
	}
	var unified map[string]json.RawMessage
	if json.Unmarshal(u.UnifiedWindows, &unified) == nil {
		for name := range windowMinutes {
			var w usageWindow
			if json.Unmarshal(unified[name], &w) == nil {
				add(name, w)
			}
		}
	}
	if len(out) == 0 {
		var name string
		if json.Unmarshal(u.RateLimitType, &name) == nil {
			add(name, u.usageWindow)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Minutes < out[b].Minutes })
	return out
}

func planWindow(name string, w usageWindow, now time.Time) (llm.PlanWindow, bool) {
	minutes, ok := windowMinutes[name]
	pct, readable := number(w.Utilization)
	if !ok || !readable {
		return llm.PlanWindow{}, false
	}
	// Measured on 2.1.353 as a fraction; a value above 1 can only be a percentage already.
	if pct <= maxFraction {
		pct *= percentScale
	}
	var reset int64
	// Converting a float outside the int64 range is undefined.
	if at, ok := number(w.ResetsAt); ok && at > 0 && at < math.MaxInt64 {
		reset = int64(at)
	}
	return llm.NewPlanWindow(minutes, pct, reset, now)
}

// number reads a JSON number; an absent value, null or another type is not one.
func number(raw json.RawMessage) (float64, bool) {
	var f *float64
	if json.Unmarshal(raw, &f) != nil || f == nil {
		return 0, false
	}
	return *f, true
}
