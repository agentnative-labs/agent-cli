package llm_test

import (
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	fiveHourReset = 1797935400
	weekReset     = 1798383600
)

var bothWindows = map[string]string{
	llm.HeaderPrimaryUsedPercent:     "42.4",
	llm.HeaderPrimaryWindowMinutes:   "300",
	llm.HeaderPrimaryResetAt:         "1797935400",
	llm.HeaderSecondaryUsedPercent:   "18",
	llm.HeaderSecondaryWindowMinutes: "10080",
	llm.HeaderSecondaryResetAt:       "1798383600",
}

func (r result) planWindows() [][]llm.PlanWindow {
	var out [][]llm.PlanWindow
	for _, d := range r.deltas {
		if d.Kind == llm.DeltaPlanUsage {
			out = append(out, d.Windows)
		}
	}
	return out
}

func TestResponsesPlanUsageHeaders(t *testing.T) {
	res := respStream(t, nil, llmtest.WithHeaders(bothWindows, llmtest.RespTextReply("ok")))
	if res.err != nil {
		t.Fatal(res.err)
	}
	want := [][]llm.PlanWindow{{
		{Minutes: 300, UsedPercent: 42.4, ResetsAt: time.Unix(fiveHourReset, 0)},
		{Minutes: 10080, UsedPercent: 18, ResetsAt: time.Unix(weekReset, 0)},
	}}
	if got := res.planWindows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("windows = %+v, want %+v", got, want)
	}
	if res.deltas[0].Kind != llm.DeltaPlanUsage {
		t.Fatalf("plan usage should come before the body, first delta %v", res.deltas[0].Kind)
	}
}

func TestResponsesPlanUsagePartialOrGarbage(t *testing.T) {
	cases := map[string]map[string]string{
		"none": nil,
		"garbage": {
			llm.HeaderPrimaryUsedPercent: "lots", llm.HeaderPrimaryWindowMinutes: "300",
			llm.HeaderSecondaryUsedPercent: "NaN", llm.HeaderSecondaryWindowMinutes: "10080",
		},
		"no length": {llm.HeaderPrimaryUsedPercent: "10", llm.HeaderSecondaryUsedPercent: "20", llm.HeaderSecondaryWindowMinutes: "0"},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			res := respStream(t, nil, llmtest.WithHeaders(h, llmtest.RespTextReply("ok")))
			if res.err != nil || len(res.planWindows()) != 0 {
				t.Fatalf("err = %v, windows %+v", res.err, res.planWindows())
			}
		})
	}
	t.Run("bad reset", func(t *testing.T) {
		h := map[string]string{llm.HeaderPrimaryUsedPercent: "5", llm.HeaderPrimaryWindowMinutes: "300", llm.HeaderPrimaryResetAt: "soon"}
		res := respStream(t, nil, llmtest.WithHeaders(h, llmtest.RespTextReply("ok")))
		want := [][]llm.PlanWindow{{{Minutes: 300, UsedPercent: 5}}}
		if got := res.planWindows(); res.err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("err = %v, windows %+v", res.err, got)
		}
	})
}

func TestPlanUsageHeaderBounds(t *testing.T) {
	now := time.Unix(fiveHourReset, 0).Add(-time.Hour)
	reset := time.Unix(fiveHourReset, 0)
	bound := now.Add(400 * 24 * time.Hour)
	cases := []struct {
		name, percent, reset string
		want                 []llm.PlanWindow
	}{
		{"negative percent", "-3", "1797935400", []llm.PlanWindow{{Minutes: 300, ResetsAt: reset}}},
		{"huge percent", "1e300", "1797935400", []llm.PlanWindow{{Minutes: 300, UsedPercent: 100, ResetsAt: reset}}},
		{"infinite percent", "-Inf", "1797935400", nil},
		{"overflowing percent", "1e400", "1797935400", nil},
		{"millisecond reset", "5", "1797935400000", []llm.PlanWindow{{Minutes: 300, UsedPercent: 5}}},
		{"negative reset", "5", "-1", []llm.PlanWindow{{Minutes: 300, UsedPercent: 5}}},
		{"huge reset", "5", "1e300", []llm.PlanWindow{{Minutes: 300, UsedPercent: 5}}},
		{"reset beyond int64", "5", "99999999999999999999", []llm.PlanWindow{{Minutes: 300, UsedPercent: 5}}},
		{"reset at the bound", "5", strconv.FormatInt(bound.Unix(), 10), []llm.PlanWindow{{Minutes: 300, UsedPercent: 5, ResetsAt: bound}}},
		{"reset past the bound", "5", strconv.FormatInt(bound.Unix()+1, 10), []llm.PlanWindow{{Minutes: 300, UsedPercent: 5}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set(llm.HeaderPrimaryUsedPercent, tc.percent)
			h.Set(llm.HeaderPrimaryWindowMinutes, "300")
			h.Set(llm.HeaderPrimaryResetAt, tc.reset)
			if got := llm.HeaderPlanUsage(h, now); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("windows = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestResponsesPlanUsageOnLimitError(t *testing.T) {
	limit := `{"error":{"code":"usage_limit_reached","message":"The usage limit has been reached"}}`
	res := respStream(t, nil, llmtest.Status(http.StatusTooManyRequests, bothWindows, limit))
	want := "provider returned HTTP 429: usage_limit_reached: The usage limit has been reached"
	if res.err == nil || res.err.Error() != want {
		t.Fatalf("err = %v", res.err)
	}
	if got := res.planWindows(); len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("windows = %+v", got)
	}
}

func TestChatCompletionsNeverReportsPlanUsage(t *testing.T) {
	res := stream(t, llmtest.WithHeaders(bothWindows, llmtest.TextReply("ok")))
	if res.err != nil || len(res.planWindows()) != 0 {
		t.Fatalf("err = %v, windows %+v", res.err, res.planWindows())
	}
}
