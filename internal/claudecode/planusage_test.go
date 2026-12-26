package claudecode

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	fiveHourReset = 1797935400
	weekReset     = 1798383600
)

// Measured on Claude Code 2.1.353 (uuid and session id dropped).
const measuredRateLimit = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797935400,"rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"out_of_credits","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.08,"resetsAt":1797935400,"status":"allowed"},"seven_day":{"utilization":0.18,"resetsAt":1798383600,"status":"allowed"},"seven_day_opus":{"utilization":0.5,"resetsAt":1798383600}}}}`

func parseLines(t *testing.T, lines ...string) *collector {
	t.Helper()
	var c collector
	p := newParser(context.Background(), c.sink, func() {})
	p.now = func() time.Time { return time.Unix(fiveHourReset, 0).Add(-time.Hour) }
	for _, l := range lines {
		if err := p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	return &c
}

func (c *collector) windows() [][]llm.PlanWindow {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out [][]llm.PlanWindow
	for _, ev := range c.events {
		if ev.Kind == EventPlanUsage {
			out = append(out, ev.Windows)
		}
	}
	return out
}

func TestPlanUsageUnifiedWindows(t *testing.T) {
	c := parseLines(t, measuredRateLimit)
	// 0.08 * 100 is not exactly 8 in floating point, so compare rounded.
	got := c.windows()
	if len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("windows = %+v", got)
	}
	five, week := got[0][0], got[0][1]
	if five.Minutes != 300 || roundTenth(five.UsedPercent) != 8 || !five.ResetsAt.Equal(time.Unix(fiveHourReset, 0)) {
		t.Fatalf("five hour = %+v", five)
	}
	if week.Minutes != 10080 || roundTenth(week.UsedPercent) != 18 || !week.ResetsAt.Equal(time.Unix(weekReset, 0)) {
		t.Fatalf("seven day = %+v", week)
	}
	if n := c.count(EventRateLimit); n != 0 {
		t.Fatalf("status allowed gave %d rate limit warnings", n)
	}
}

func roundTenth(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

func TestPlanUsageSingleWindowFallback(t *testing.T) {
	c := parseLines(t,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797935400,"rateLimitType":"five_hour","utilization":0.5}}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797935400,"rateLimitType":"seven_day_opus","utilization":0.5}}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797935400,"rateLimitType":"five_hour"}}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"seven_day","utilization":42}}`,
	)
	want := [][]llm.PlanWindow{
		{{Minutes: 300, UsedPercent: 50, ResetsAt: time.Unix(fiveHourReset, 0)}},
		{{Minutes: 10080, UsedPercent: 42}},
	}
	if got := c.windows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("windows = %+v, want %+v", got, want)
	}
}

func TestPlanUsageFallbackFromUnusableUnifiedWindows(t *testing.T) {
	cases := []struct{ name, unified string }{
		{"array", `[{"utilization":0.9}]`},
		{"string", `"five_hour"`},
		{"number", `7`},
		{"empty object", `{}`},
		{"ignored names only", `{"overage":{"utilization":0.2,"resetsAt":1}}`},
		{"unreadable known window", `{"five_hour":{"utilization":"x"}}`},
		{"null", `null`},
	}
	want := [][]llm.PlanWindow{{{Minutes: 300, UsedPercent: 50, ResetsAt: time.Unix(fiveHourReset, 0)}}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := parseLines(t, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour","utilization":0.5,"resetsAt":1797935400,"unifiedWindows":`+tc.unified+`}}`)
			if got := c.windows(); !reflect.DeepEqual(got, want) {
				t.Fatalf("windows = %+v, want %+v", got, want)
			}
		})
	}
}

func TestPlanUsageUnifiedWindowsBeatFallback(t *testing.T) {
	cases := []struct {
		name, unified, utilization string
		want                       llm.PlanWindow
	}{
		{"other window only", `{"seven_day":{"utilization":0.25,"resetsAt":1798383600}}`, "0.5",
			llm.PlanWindow{Minutes: 10080, UsedPercent: 25, ResetsAt: time.Unix(weekReset, 0)}},
		{"same window", `{"five_hour":{"utilization":0.1,"resetsAt":1797935400}}`, "0.9",
			llm.PlanWindow{Minutes: 300, UsedPercent: 10, ResetsAt: time.Unix(fiveHourReset, 0)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := parseLines(t, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour","utilization":`+tc.utilization+
				`,"resetsAt":1797935400,"unifiedWindows":`+tc.unified+`}}`)
			if got := c.windows(); !reflect.DeepEqual(got, [][]llm.PlanWindow{{tc.want}}) {
				t.Fatalf("windows = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRateLimitInfoNotAnObject(t *testing.T) {
	c := parseLines(t,
		`{"type":"rate_limit_event","rate_limit_info":[]}`,
		`{"type":"rate_limit_event","rate_limit_info":"x"}`,
		`{"type":"rate_limit_event","rate_limit_info":7}`,
	)
	if len(c.events) != 0 {
		t.Fatalf("events %+v", c.events)
	}
}

func TestPlanUsageBounds(t *testing.T) {
	reset := time.Unix(fiveHourReset, 0)
	cases := []struct {
		name, utilization, resetsAt string
		want                        llm.PlanWindow
	}{
		{"negative utilization", "-0.5", "1797935400", llm.PlanWindow{Minutes: 300, ResetsAt: reset}},
		{"huge utilization", "1e300", "1797935400", llm.PlanWindow{Minutes: 300, UsedPercent: 100, ResetsAt: reset}},
		{"millisecond reset", "0.5", "1797935400000", llm.PlanWindow{Minutes: 300, UsedPercent: 50}},
		{"negative reset", "0.5", "-1", llm.PlanWindow{Minutes: 300, UsedPercent: 50}},
		{"largest reset", "0.5", "9223372036854775807", llm.PlanWindow{Minutes: 300, UsedPercent: 50}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			window := `"utilization":` + tc.utilization + `,"resetsAt":` + tc.resetsAt
			c := parseLines(t,
				`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{`+window+`}}}}`,
				`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour",`+window+`}}`,
			)
			want := [][]llm.PlanWindow{{tc.want}, {tc.want}}
			if got := c.windows(); !reflect.DeepEqual(got, want) {
				t.Fatalf("windows = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRateLimitWarningSurvivesUnexpectedTypes(t *testing.T) {
	known := "Claude Code rate limit status allowed_warning, resets at " + resetTime(fiveHourReset)
	unknown := "Claude Code rate limit status allowed_warning, resets at " + resetTime(0)
	half := llm.PlanWindow{Minutes: 300, UsedPercent: 50}
	halfReset := half
	halfReset.ResetsAt = time.Unix(fiveHourReset, 0)
	cases := []struct {
		name, fields, want string
		windows            [][]llm.PlanWindow
	}{
		{"string utilization", `"resetsAt":1797935400,"rateLimitType":"five_hour","utilization":"0.5"`, known, nil},
		{"fractional resetsAt", `"resetsAt":1797935400.5,"rateLimitType":"five_hour","utilization":0.5`, unknown, [][]llm.PlanWindow{{halfReset}}},
		{"huge resetsAt", `"resetsAt":1e300,"rateLimitType":"five_hour","utilization":0.5`, unknown, [][]llm.PlanWindow{{half}}},
		{"array unifiedWindows", `"resetsAt":1797935400,"unifiedWindows":[{"utilization":0.5}]`, known, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// parseLines fails the test on an error.
			c := parseLines(t, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning",`+tc.fields+`}}`)
			if got := c.texts(EventRateLimit); !reflect.DeepEqual(got, []string{tc.want}) {
				t.Fatalf("warnings %q, want %q", got, tc.want)
			}
			if got := c.windows(); !reflect.DeepEqual(got, tc.windows) {
				t.Fatalf("windows = %+v, want %+v", got, tc.windows)
			}
		})
	}
}

func TestPlanUsageOddValueCostsOnlyItself(t *testing.T) {
	week := llm.PlanWindow{Minutes: 10080, UsedPercent: 25, ResetsAt: time.Unix(weekReset, 0)}
	five := llm.PlanWindow{Minutes: 300, UsedPercent: 50, ResetsAt: time.Unix(fiveHourReset, 0)}
	noReset := llm.PlanWindow{Minutes: 300, UsedPercent: 50}
	cases := []struct {
		name, fiveHour, overage string
		want                    []llm.PlanWindow
	}{
		{"string utilization", `{"utilization":"0.5","resetsAt":1797935400}`, `{}`, []llm.PlanWindow{week}},
		{"window not an object", `7`, `{}`, []llm.PlanWindow{week}},
		{"fractional resetsAt", `{"utilization":0.5,"resetsAt":1797935400.5}`, `{}`, []llm.PlanWindow{five, week}},
		{"string resetsAt", `{"utilization":0.5,"resetsAt":"soon"}`, `{}`, []llm.PlanWindow{noReset, week}},
		{"broken ignored window", `{"utilization":0.5,"resetsAt":1797935400}`, `{"utilization":"x","resetsAt":1.5}`, []llm.PlanWindow{five, week}},
		{"ignored window not an object", `{"utilization":0.5,"resetsAt":1797935400}`, `[]`, []llm.PlanWindow{five, week}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := parseLines(t, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1.5,"unifiedWindows":{"five_hour":`+tc.fiveHour+
				`,"seven_day":{"utilization":0.25,"resetsAt":1798383600},"overage":`+tc.overage+`}}}`)
			if got := c.windows(); !reflect.DeepEqual(got, [][]llm.PlanWindow{tc.want}) {
				t.Fatalf("windows = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRateLimitWithoutInfo(t *testing.T) {
	c := parseLines(t, `{"type":"rate_limit_event"}`, `{"type":"rate_limit_event","rate_limit_info":null}`)
	if len(c.events) != 0 {
		t.Fatalf("events %+v", c.events)
	}
}

func TestPlanUsageWithWarningThroughFake(t *testing.T) {
	info := map[string]any{"status": "allowed_warning", "resetsAt": fiveHourReset, "rateLimitType": "seven_day",
		"unifiedWindows": map[string]any{"seven_day": map[string]any{"utilization": 0.75, "resetsAt": weekReset}}}
	p := setup(t, claudecodetest.Script{RateLimitInfo: info, Turns: []claudecodetest.Turn{{Text: "ok"}}}, echoTool)
	var c collector
	if _, _, err := Run(context.Background(), p, c.sink); err != nil {
		t.Fatal(err)
	}
	if limits := c.texts(EventRateLimit); len(limits) != 1 {
		t.Fatalf("rate limit warnings %q", limits)
	}
	want := [][]llm.PlanWindow{{{Minutes: 10080, UsedPercent: 75, ResetsAt: time.Unix(weekReset, 0)}}}
	if got := c.windows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("windows = %+v", got)
	}
}
