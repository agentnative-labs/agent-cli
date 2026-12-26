package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
)

// A one-shot run writes its prompt as the only line, closes stdin and asks for no replay.
func TestOneShotStdin(t *testing.T) {
	p := setup(t, claudecodetest.Script{Turns: []claudecodetest.Turn{{Text: "hello"}}}, echoTool)
	if text, _, err := Run(context.Background(), p, func(Event) {}); err != nil || text != "hello" {
		t.Fatalf("%q %v", text, err)
	}
	rec := record(t, p)
	if slices.Contains(rec.Args, flagReplayUser) || !rec.StdinClosed || len(rec.Lines) != 0 || !slices.Equal(rec.Input, []string{lineUser}) {
		t.Fatalf("args %q input %q lines %q closed %v", rec.Args, rec.Input, rec.Lines, rec.StdinClosed)
	}
}

// testQueue offers its messages once and records what the driver reports.
type testQueue struct {
	offer     []Queued
	delivered []uint64
	unsent    []uint64
}

func (q *testQueue) Unsent() []Queued {
	out := q.offer
	q.offer = nil
	return out
}
func (q *testQueue) Delivered(key uint64)       { q.delivered = append(q.delivered, key) }
func (q *testQueue) Unsend(keys []uint64)       { q.unsent = append(q.unsent, keys...) }
func (q *testQueue) Finish() bool               { return len(q.offer) == 0 }
func (q *testQueue) Wake() <-chan struct{}      { return nil }
func (q *testQueue) Interrupt() <-chan struct{} { return nil }
func (q *testQueue) TakeInterrupt()             {}

type discardCloser struct{}

func (discardCloser) Write(p []byte) (int, error) { return len(p), nil }
func (discardCloser) Close() error                { return nil }

// A line completed without a replay was consumed; one cancelled before its replay is written again.
func TestDriverLineEnds(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}, {Key: 2, Text: "b"}}}
	in := newStdinWriter(discardCloser{})
	defer in.wait()
	defer in.close()
	d := newDriver(newParser(context.Background(), func(Event) {}, func() {}), in, Params{Queue: q}, func(Event) {}, func() {})
	uuids := map[uint64]string{}
	for id, w := range d.lines {
		uuids[w.key] = id
	}
	for _, l := range []string{
		`{"type":"command_lifecycle","command_uuid":"` + uuids[1] + `","state":"completed"}`,
		`{"type":"command_lifecycle","command_uuid":"` + uuids[2] + `","state":"cancelled"}`,
	} {
		if err := d.p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(q.delivered, []uint64{1}) || !slices.Equal(q.unsent, []uint64{2}) || len(d.lines) != 0 {
		t.Fatalf("delivered %v unsent %v lines %v", q.delivered, q.unsent, d.lines)
	}
}

// A line cancelled during a turn is written again by the finish check after the result, and
// the give-up is armed for it, since Claude Code may print nothing more.
func TestDriverRewriteArmsGiveUp(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}}}
	w := &stdinRecorder{}
	in := newStdinWriter(w)
	d := newDriver(newParser(context.Background(), func(Event) {}, func() {}), in, Params{Queue: q}, func(Event) {}, func() {})
	var first string
	for id := range d.lines {
		first = id
	}
	handleAll(t, d, `{"type":"command_lifecycle","command_uuid":"`+first+`","state":"cancelled"}`)
	// The inbox offers an unsent item again.
	q.offer = []Queued{{Key: 1, Text: "a"}}
	handleAll(t, d, `{"type":"result","subtype":"success","result":"one"}`)
	d.check()
	pending := d.timer.Stop()
	in.close()
	in.wait()
	users := strings.Count(w.String(), `"type":"`+lineUser+`"`)
	if _, old := d.lines[first]; old || len(d.lines) != 1 || d.finished || users != 3 || !pending {
		t.Fatalf("lines %v finished %v user lines %d (want 3) give-up armed %v", d.lines, d.finished, users, pending)
	}
}

func handleAll(t *testing.T, d *driver, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if err := d.p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
}

func controlResponse(id string) string {
	return `{"type":"control_response","response":{"subtype":"success","request_id":"` + id + `","response":{"still_queued":[]}}}`
}

// An interrupt Claude Code answers only after the turn ended normally stopped nothing: it is
// forgotten, and the turn its message starts runs like any other.
func TestDriverInterruptAnsweredWhileIdle(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}}}
	in := newStdinWriter(discardCloser{})
	defer in.wait()
	defer in.close()
	var c collector
	cancels := 0
	d := newDriver(newParser(context.Background(), c.sink, func() {}), in, Params{Queue: q}, c.sink, func() { cancels++ })
	var uuid string
	for id := range d.lines {
		uuid = id
	}
	d.interrupt()
	handleAll(t, d, `{"type":"result","subtype":"success","result":"one"}`, controlResponse("other"))
	if !d.p.interrupting || cancels != 0 {
		t.Fatalf("interrupting %v cancels %d before the matching response", d.p.interrupting, cancels)
	}
	handleAll(t, d, controlResponse(d.interruptID))
	if d.p.interrupting || cancels != 1 {
		t.Fatalf("interrupting %v cancels %d after the response while idle", d.p.interrupting, cancels)
	}
	c.events = nil
	handleAll(t, d,
		`{"type":"command_lifecycle","command_uuid":"`+uuid+`","state":"started"}`,
		`{"type":"system","subtype":"init","mcp_servers":[{"name":"agentcli","status":"connected"}]}`,
		`{"type":"user","isReplay":true,"uuid":"`+uuid+`","message":{"role":"user","content":[{"type":"text","text":"a"}]}}`,
		`{"type":"command_lifecycle","command_uuid":"`+uuid+`","state":"completed"}`,
		`{"type":"result","subtype":"success","result":"two"}`,
	)
	d.check()
	var got []EventKind
	for _, ev := range c.events {
		got = append(got, ev.Kind)
	}
	if want := []EventKind{EventWaiting, EventReply}; !slices.Equal(got, want) || !d.finished || d.failed || d.final == nil || d.final.Result != "two" || !slices.Equal(q.delivered, []uint64{1}) {
		t.Fatalf("events %v, want %v; finished %v failed %v delivered %v", got, want, d.finished, d.failed, q.delivered)
	}
}

// A refused interrupt cancels no calls and is forgotten, so the turn's error result fails the run.
func TestDriverInterruptRefused(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}}}
	in := newStdinWriter(discardCloser{})
	defer in.wait()
	defer in.close()
	cancels := 0
	d := newDriver(newParser(context.Background(), func(Event) {}, func() {}), in, Params{Queue: q}, func(Event) {}, func() { cancels++ })
	d.interrupt()
	handleAll(t, d, `{"type":"control_response","response":{"subtype":"error","request_id":"`+d.interruptID+`","error":"refused"}}`)
	if d.p.interrupting || d.interruptID != "" || d.acked || cancels != 0 {
		t.Fatalf("interrupting %v id %q acked %v cancels %d after a refusal", d.p.interrupting, d.interruptID, d.acked, cancels)
	}
	handleAll(t, d, `{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if !d.failed || !d.finished {
		t.Fatalf("failed %v finished %v, want a real error", d.failed, d.finished)
	}
}

// stdinRecorder keeps what the driver wrote; read it only after stdinWriter.wait.
type stdinRecorder struct{ bytes.Buffer }

func (*stdinRecorder) Close() error { return nil }

// A second interrupt request in the same turn writes the newly waiting line, not another request.
func TestDriverSecondInterruptInOneTurn(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}}}
	w := &stdinRecorder{}
	in := newStdinWriter(w)
	d := newDriver(newParser(context.Background(), func(Event) {}, func() {}), in, Params{Queue: q}, func(Event) {}, func() {})
	d.interrupt()
	q.offer = []Queued{{Key: 2, Text: "b"}}
	d.interrupt()
	in.close()
	in.wait()
	var types []string
	for _, line := range strings.Split(strings.TrimSpace(w.String()), "\n") {
		var l struct{ Type string }
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		types = append(types, l.Type)
	}
	if want := []string{lineUser, lineUser, lineControlRequest, lineUser}; !slices.Equal(types, want) || len(d.lines) != 2 {
		t.Fatalf("stdin %q, want %q; lines %d", types, want, len(d.lines))
	}
}

// uuidV4 matches a version 4 UUID with the RFC 4122 variant (bits 10).
var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// Every user line of an interactive run carries its own v4 uuid; the one-shot line carries none.
func TestUserLineUUIDs(t *testing.T) {
	q := &testQueue{offer: []Queued{{Key: 1, Text: "a"}, {Key: 2, Text: "b"}}}
	w := &stdinRecorder{}
	in := newStdinWriter(w)
	newDriver(newParser(context.Background(), func(Event) {}, func() {}), in, Params{Queue: q}, func(Event) {}, func() {})
	in.close()
	in.wait()
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(w.String()), "\n") {
		var l struct{ Type, UUID string }
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		if l.Type != lineUser || !uuidV4.MatchString(l.UUID) || seen[l.UUID] {
			t.Fatalf("line %s after uuids %v", line, seen)
		}
		seen[l.UUID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("%d user lines, want the prompt and two queued", len(seen))
	}
	var oneShot struct{ UUID *string }
	if err := json.Unmarshal(userMessage("", "p", nil), &oneShot); err != nil || oneShot.UUID != nil {
		t.Fatalf("one-shot line has uuid %v (%v)", oneShot.UUID, err)
	}
}

// Lines of interactive runs and unknown types change nothing for the parser.
func TestParserIgnoresInteractiveLines(t *testing.T) {
	var c collector
	p := newParser(context.Background(), c.sink, func() {})
	for _, l := range []string{
		`{"type":"command_lifecycle","command_uuid":"u1","state":"queued"}`,
		`{"type":"system","subtype":"init","mcp_servers":[{"name":"agentcli","status":"connected"}]}`,
		`{"type":"user","isReplay":true,"uuid":"u1","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"usage":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"t1"}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"r","response":{"still_queued":[]}}}`,
		`{"type":"some_future_type","detail":{"x":1}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`,
		`{"type":"command_lifecycle","command_uuid":"u1","state":"completed"}`,
	} {
		if err := p.handle([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	var got []EventKind
	for _, ev := range c.events {
		got = append(got, ev.Kind)
	}
	if want := []EventKind{EventWaiting, EventUsage, EventWaiting}; !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
}
