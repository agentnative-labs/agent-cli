package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	modelConfigExtra = "models:\n  quick: fake/model-q\n  default: fake/model-d\ncontext:\n  fake/model-q: 2000\n"
	modeledFile      = "---\ndescription: own model\nmodel: quick\ntools: read\n---\nmodeled prompt"
)

// modelHarness is an agent harness whose config has the aliases quick and default and an agent
// named modeled that sets its own model.
func modelHarness(t *testing.T, script ...llmtest.Handler) (*harness, *agent.Loader) {
	t.Helper()
	h, l := agentHarness(t, script...)
	cfg, err := os.ReadFile(l.ConfigPath)
	if err == nil {
		err = os.WriteFile(l.ConfigPath, append(cfg, modelConfigExtra...), 0o600)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(l.Cwd, ".agents", "agents", "modeled.md"), []byte(modeledFile), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return h, l
}

func (h *harness) turnModel(text string) string {
	h.t.Helper()
	before := len(h.srv.Requests())
	h.submit(text)
	h.until("the turn", h.idle)
	reqs := h.srv.Requests()
	if len(reqs) != before+1 {
		h.t.Fatalf("%d requests, want %d", len(reqs), before+1)
	}
	return reqs[before].Model
}

func TestModelShowsItsSource(t *testing.T) {
	h, _ := modelHarness(t)
	h.submit(commandModel)
	h.wantPrinted("model: primary (fake/model-a); from default_model in the config")
	h.submit(commandAgent + " modeled")
	h.submit(commandModel)
	h.wantPrinted("model: quick (fake/model-q); from the agent file")
	h.m.params.Model = "fake/model-z"
	h.submit(commandModel)
	h.wantPrinted("model: fake/model-z; from the chat override (--model or /model)")
}

func TestModelSetsOverrideForNextTurn(t *testing.T) {
	h, _ := modelHarness(t, llmtest.TextReply("1"), llmtest.TextReply("2"), llmtest.TextReply("3"))
	h.m.reducer.meter.Model, h.m.reducer.meter.Window = "primary", 0
	h.submit(commandModel + " quick")
	h.wantPrinted("model: quick (fake/model-q) from the next turn")
	if got := h.m.reducer.meter; got.Model != "quick" || got.Window != 2000 {
		t.Fatalf("meter %+v", got)
	}
	if info := viewLines(h)[3]; !strings.Contains(info, "quick") {
		t.Fatalf("info line %q", info)
	}
	if got := h.turnModel("one"); got != "model-q" {
		t.Fatalf("alias turn used %q", got)
	}
	h.submit(commandModel + " fake/model-z")
	h.wantPrinted("model: fake/model-z from the next turn")
	if got := h.turnModel("two"); got != "model-z" {
		t.Fatalf("provider/id turn used %q", got)
	}
	if len(h.m.params.Conversation.Messages) < 4 {
		t.Fatalf("conversation lost: %d messages", len(h.m.params.Conversation.Messages))
	}
}

func TestModelRefusesUnresolvable(t *testing.T) {
	h, _ := modelHarness(t)
	h.m.params.Model = "quick"
	h.m.reducer.meter.Model = "quick"
	h.submit(commandModel + " nope")
	h.wantPrintedPart(warningPrefix + "model not changed: unknown model \"nope\"")
	h.submit(commandModel + " ghost/x")
	h.wantPrintedPart(warningPrefix + "model not changed: model \"ghost/x\": unknown provider \"ghost\"")
	if h.m.params.Model != "quick" || h.m.reducer.meter.Model != "quick" {
		t.Fatalf("changed: %q, meter %q", h.m.params.Model, h.m.reducer.meter.Model)
	}
}

func TestModelResetAndAliasNamedDefault(t *testing.T) {
	h, l := modelHarness(t, llmtest.TextReply("1"))
	// The alias named default wins over the reset word.
	h.submit(commandModel + " default")
	if h.m.params.Model != modelReset {
		t.Fatalf("alias not used: %q", h.m.params.Model)
	}
	cfg, err := os.ReadFile(l.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ConfigPath, []byte(strings.Replace(string(cfg), "  default: fake/model-d\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	h.submit(commandModel + " fake/model-z")
	h.submit(commandModel + " " + modelReset)
	h.wantPrinted("model override removed; the primary agent uses primary (fake/model-a)")
	if h.m.params.Model != "" || h.m.reducer.meter.Model != "primary" {
		t.Fatalf("override %q meter %q", h.m.params.Model, h.m.reducer.meter.Model)
	}
	if got := h.turnModel("go"); got != "model-a" {
		t.Fatalf("turn used %q", got)
	}
}

func TestModelOverrideSurvivesAgentSwitch(t *testing.T) {
	h, _ := modelHarness(t, llmtest.TextReply("1"))
	h.submit(commandModel + " fake/model-z")
	h.submit(commandAgent + " modeled")
	if h.m.params.Model != "fake/model-z" || h.m.reducer.meter.Model != "fake/model-z" {
		t.Fatalf("override %q meter %q", h.m.params.Model, h.m.reducer.meter.Model)
	}
	if got := h.turnModel("go"); got != "model-z" {
		t.Fatalf("turn used %q", got)
	}
}

func TestModelRefusedWhileBusy(t *testing.T) {
	h, _ := modelHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	h.submit(commandModel + " quick")
	h.wantPrinted("/model waits until the turn has finished")
	if h.m.params.Model != "" {
		t.Fatalf("changed during a turn: %q", h.m.params.Model)
	}

	f := newFakeSignin("plan")
	h = signinHarness(t, f)
	h.submit(commandLogin)
	h.loginStarted(f)
	h.submit(commandModel + " fake/x")
	h.wantPrinted(signinWaiting)
	h.send(keyEscMsg)
	h.waitPrinted(signinCancelled)

	f = newFakeSignin("plan")
	f.logoutGate = make(chan struct{})
	h = signinHarness(t, f)
	h.submit(commandLogout + " plan")
	h.until("logout running", func() bool { return h.m.signin.loggingOut })
	h.m.input.Reset()
	h.submit(commandModel + " fake/x")
	h.wantPrinted(signoutRunning)
	close(f.logoutGate)
	h.until("logout done", func() bool { return !h.m.signin.loggingOut })
	if h.m.params.Model != "" {
		t.Fatalf("changed while busy: %q", h.m.params.Model)
	}
}

func TestModelWarningIsSanitisedAndNotARefusal(t *testing.T) {
	var asked []string
	opts := Options{Header: []string{"header"}, ModelWarning: func(ref string) string {
		asked = append(asked, ref)
		return "not listed \x1b[31mred\x1b[0m"
	}}
	h := newHarnessWith(t, opts, nil)
	h.submit(commandModel + " fake/model-z")
	h.wantPrinted(warningPrefix + "not listed [31mred[0m")
	if strings.Contains(strings.Join(h.printed, "\n"), "\x1b[31m") || h.m.params.Model != "fake/model-z" || !slices.Equal(asked, []string{"fake/model-z"}) {
		t.Fatalf("printed %q, model %q, asked %q", h.printed, h.m.params.Model, asked)
	}
	// A refused reference asks nothing; the reset word never warns.
	h.submit(commandModel + " nope")
	h.submit(commandModel + " " + modelReset)
	if len(asked) != 1 {
		t.Fatalf("asked %q", asked)
	}
	h = newHarness(t)
	h.submit(commandModel + " fake/model-z")
	if h.m.params.Model != "fake/model-z" || strings.Contains(h.printedPlain(), warningPrefix) {
		t.Fatalf("nil warning hook: %q", h.printed)
	}
}

func manyCandidates(n int) []ModelCandidate {
	out := make([]ModelCandidate, n)
	for i := range out {
		out[i] = ModelCandidate{Value: fmt.Sprintf("fake/model-%03d", i), Desc: "note \x1b[31m" + fmt.Sprint(i)}
	}
	return out
}

func TestModelCompletion(t *testing.T) {
	calls := 0
	cands := append([]ModelCandidate{{Value: "quick", Desc: "fake/model-q"}, {Value: "fake/", Desc: "provider"}}, manyCandidates(500)...)
	h := newHarnessWith(t, Options{Header: []string{"header"}, ModelCandidates: func() []ModelCandidate { calls++; return cands }}, nil)
	h.typeText(commandModel + " ")
	labels := menuLabels(h)
	if len(labels) != 503 || labels[0] != modelReset || labels[1] != "quick" || labels[2] != "fake/" {
		t.Fatalf("%d labels, first %q", len(labels), labels[:3])
	}
	if got := len(h.m.menuLines()); got != menuMaxRows {
		t.Fatalf("%d rows rendered", got)
	}
	if strings.Contains(strings.Join(h.m.menuLines(), ""), "\x1b[31m") {
		t.Fatal("escape sequence in the menu")
	}
	h.typeText("fake/model-49")
	if got := menuLabels(h); len(got) != 10 || got[0] != "fake/model-490" {
		t.Fatalf("filtered %q", got)
	}
	if calls != 1 {
		t.Fatalf("candidates read %d times for one opening", calls)
	}
	h.m.input.Reset()
	h.typeText(commandModel + " d")
	if got := menuLabels(h); !slices.Equal(got, []string{modelReset}) {
		t.Fatalf("reset word %q", got)
	}
	// An alias named like the reset word replaces it.
	cands = []ModelCandidate{{Value: modelReset, Desc: "fake/model-d"}}
	h.m.input.Reset()
	h.typeText(commandModel + " ")
	if got := menuLabels(h); !slices.Equal(got, []string{modelReset}) || h.m.menu.items[0].desc != "fake/model-d" {
		t.Fatalf("alias %q %+v", got, h.m.menu.items)
	}
}

func modelEnterHarness(t *testing.T, cands ...string) *harness {
	t.Helper()
	opts := Options{Header: []string{"header"}, ModelWarning: func(ref string) string { return "unlisted " + ref }, ModelCandidates: func() []ModelCandidate {
		out := make([]ModelCandidate, len(cands))
		for i, c := range cands {
			out[i] = ModelCandidate{Value: c}
		}
		return out
	}}
	return newHarnessWith(t, opts, nil)
}

func TestModelEnterRunsTypedReference(t *testing.T) {
	h := modelEnterHarness(t, "fake/model-mini", "fake/model-nano")
	h.typeText(commandModel + " fake/model-m")
	h.send(keyEnterMsg)
	if h.m.params.Model != "fake/model-m" {
		t.Fatalf("model %q, want the typed reference", h.m.params.Model)
	}
	h.wantPrintedPart(warningPrefix + "unlisted fake/model-m")

	// A moved selection is filled in and run.
	h.typeText(commandModel + " fake/model-")
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if h.m.params.Model != "fake/model-nano" {
		t.Fatalf("model %q after down and enter", h.m.params.Model)
	}

	// Tab still completes.
	h.typeText(commandModel + " fake/model-")
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandModel+" fake/model-mini" {
		t.Fatalf("tab gave %q", got)
	}
}

func TestModelEnterPartialAliasIsRefused(t *testing.T) {
	h := modelEnterHarness(t, "sonnet")
	h.typeText(commandModel + " son")
	h.send(keyEnterMsg)
	h.wantPrintedPart("model not changed")
	if h.m.params.Model != "" {
		t.Fatalf("model %q, want none", h.m.params.Model)
	}
}

func TestModelCompletionWithoutHook(t *testing.T) {
	h := newHarness(t)
	h.typeText(commandModel + " ")
	if got := menuLabels(h); !slices.Equal(got, []string{modelReset}) {
		t.Fatalf("labels %q", got)
	}
	h.m.input.Reset()
	h.typeText("/mod")
	if got := menuLabels(h); !slices.Equal(got, []string{commandModel + helpModelArg}) {
		t.Fatalf("command %q", got)
	}
	if help := strings.Join(plainAll(helpLines()), "\n"); !strings.Contains(help, commandModel+helpModelArg) || !strings.Contains(help, helpModel) {
		t.Fatal("help lacks /model")
	}
}

// storedKeys runs one turn and returns the top-level keys of the session file.
func storedKeys(t *testing.T, override string) []string {
	t.Helper()
	h, _ := modelHarness(t, llmtest.TextReply("ok"))
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", agent.DefaultName, time.Unix(0, 0)), Now: func() time.Time { return time.Unix(1, 0) }}
	h.m.recorder = rec
	if override != "" {
		h.submit(commandModel + " " + override)
	}
	h.submit("go")
	h.until("the turn", h.idle)
	data, err := os.ReadFile(filepath.Join(rec.Store.Dir, rec.Session.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestModelOverrideAddsNothingToSession(t *testing.T) {
	if with, without := storedKeys(t, "fake/model-z"), storedKeys(t, ""); !slices.Equal(with, without) {
		t.Fatalf("session fields differ: %q and %q", with, without)
	}
}
