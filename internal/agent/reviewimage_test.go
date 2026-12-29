package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestGateIgnoresImageOnlyTurn(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Enqueue(writeReply("w1", "art.png"), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if len(nudges(h)) != 0 || len(warningsOf(h)) != 0 {
		t.Fatalf("gate fired: %+v %q", nudges(h), warningsOf(h))
	}
}

func TestGateListsOnlyCode(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w1", "art.png"), writeReply("w2", "b.go"), llmtest.TextReply("done"),
		reviewerCall("p1"), llmtest.TextReply("reviewed"))
	runGate(t, h, "reviewed")

	n := nudges(h)
	if len(n) != 1 || !strings.Contains(n[0].Text, gateMark+" 1 files: b.go.") {
		t.Fatalf("nudges %+v", n)
	}
	if got := listedFiles(t, h); !slices.Equal(got, []string{"added b.go"}) {
		t.Fatalf("listed %q", got)
	}
}
