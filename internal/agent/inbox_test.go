package agent

import (
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func item(text string) InboxItem { return InboxItem{Text: text, Source: InboxFromUser} }

func signalled(b *Inbox) bool {
	select {
	case <-b.interrupted():
		return true
	default:
		return false
	}
}

func TestInboxPushPendingTake(t *testing.T) {
	var b Inbox
	if !b.Push(item("first\nsecond line")) || !b.Push(InboxItem{Text: "sent [Image #1]: /p", Display: "shown"}) {
		t.Fatal("push rejected on an open inbox")
	}
	if got := b.Pending(); !slices.Equal(got, []string{"first", "shown"}) {
		t.Fatalf("pending %q", got)
	}
	items := b.Take()
	if len(items) != 2 || items[0].Text != "first\nsecond line" || items[1].Text != "sent [Image #1]: /p" {
		t.Fatalf("taken %+v", items)
	}
	if b.Take() != nil || len(b.Pending()) != 0 {
		t.Fatal("items left after take")
	}
}

func TestInboxNil(t *testing.T) {
	var b *Inbox
	if !b.CloseIfEmpty() || b.Take() != nil || b.Pending() != nil {
		t.Fatal("a nil inbox is not empty")
	}
}

func TestInboxCloseIfEmptyAndReopen(t *testing.T) {
	var b Inbox
	b.Push(item("waiting"))
	if b.CloseIfEmpty() {
		t.Fatal("closed with an item waiting")
	}
	b.Take()
	if !b.CloseIfEmpty() || b.Push(item("late")) {
		t.Fatal("a closed inbox accepted a push")
	}
	b.Reopen()
	if !b.Push(item("next turn")) || len(b.Take()) != 1 {
		t.Fatal("a reopened inbox rejected a push")
	}
}

// Every push either lands before the close and is taken, or is rejected: none is lost.
func TestInboxCloseIfEmptyNeverLosesAPush(t *testing.T) {
	const rounds, pushers, perPusher = 50, 16, 20
	for range rounds {
		var b Inbox
		var accepted, rejected atomic.Int64
		var wg sync.WaitGroup
		for g := range pushers {
			wg.Go(func() {
				for i := range perPusher {
					if b.Push(item(strconv.Itoa(g*perPusher + i))) {
						accepted.Add(1)
					} else {
						rejected.Add(1)
					}
				}
			})
		}
		taken := 0
		for !b.CloseIfEmpty() {
			taken += len(b.Take())
		}
		wg.Wait()
		if late := b.Take(); len(late) != 0 {
			t.Fatalf("%d items landed after the close", len(late))
		}
		if int64(taken) != accepted.Load() || accepted.Load()+rejected.Load() != pushers*perPusher {
			t.Fatalf("taken %d, accepted %d, rejected %d", taken, accepted.Load(), rejected.Load())
		}
	}
}

func TestInboxInterruptNeedsAWaitingItem(t *testing.T) {
	var b Inbox
	if b.RequestInterrupt() || signalled(&b) {
		t.Fatal("interrupt with nothing waiting")
	}
	b.Push(item("now"))
	first := b.RequestInterrupt()
	// A repeated request while one is pending must not close the signal twice.
	if again := b.RequestInterrupt(); !first || !again || !signalled(&b) {
		t.Fatal("interrupt with an item waiting was not signalled")
	}
	b.Take()
	if signalled(&b) {
		t.Fatal("the request outlived the items it was made for")
	}
	if b.RequestInterrupt() {
		t.Fatal("interrupt accepted after the take")
	}
}

// Items the bridge has written stay waiting until delivered: shown, blocking the close and
// open to an interrupt.
func TestInboxSentItemsStillWait(t *testing.T) {
	var b Inbox
	b.Push(item("a"))
	b.Push(item("b"))
	select {
	case <-b.woken():
	default:
		t.Fatal("no wake-up after a push")
	}
	sent := b.send()
	if len(sent) != 2 || len(b.send()) != 0 {
		t.Fatalf("sent %+v", sent)
	}
	if !slices.Equal(b.Pending(), []string{"a", "b"}) || b.CloseIfEmpty() || !b.RequestInterrupt() {
		t.Fatal("sent items stopped counting as waiting")
	}
	if b.takeInterrupt(); signalled(&b) {
		t.Fatal("the interrupt request was not consumed")
	}
	if it, ok := b.delivered(sent[0].key); !ok || it.Text != "a" || !slices.Equal(b.Pending(), []string{"b"}) {
		t.Fatalf("delivered %+v %v, pending %q", it, ok, b.Pending())
	}
	if _, ok := b.delivered(sent[0].key); ok {
		t.Fatal("an item was delivered twice")
	}
	b.unsend([]uint64{sent[1].key})
	if again := b.send(); len(again) != 1 || again[0].Text != "b" {
		t.Fatalf("unsent item not offered again: %+v", again)
	}
	if b.Reopen(); len(b.send()) != 1 {
		t.Fatal("a reopened inbox kept an item marked sent")
	}
	if got := b.Take(); len(got) != 1 || got[0].Text != "b" || !b.CloseIfEmpty() {
		t.Fatalf("take %+v", got)
	}
}

// A signal seen by the loop always has an item behind it, however pushes, requests and takes interleave.
func TestInboxInterruptRace(t *testing.T) {
	const pushers, perPusher = 8, 200
	var b Inbox
	var wg sync.WaitGroup
	for range pushers {
		wg.Go(func() {
			for range perPusher {
				b.Push(item("x"))
				b.RequestInterrupt()
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		select {
		case <-done:
			b.Take()
			if signalled(&b) {
				t.Fatal("signal left after the last take")
			}
			return
		default:
		}
		ch := b.interrupted()
		fired := false
		select {
		case <-ch:
			fired = true
		default:
		}
		if items := b.Take(); fired && len(items) == 0 {
			t.Fatal("a signalled interrupt had no item behind it")
		}
	}
}
