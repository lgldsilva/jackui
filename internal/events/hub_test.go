package events

import (
	"testing"
	"time"
)

func TestHubUserIsolationAndBroadcast(t *testing.T) {
	h := NewHub()
	defer h.Close()

	ch1, unsub1 := h.Subscribe(1)
	defer unsub1()
	ch2, unsub2 := h.Subscribe(2)
	defer unsub2()

	h.PublishUser(1, "transfers", map[string]string{"id": "j1"})

	select {
	case ev := <-ch1:
		if ev.Name != "transfers" {
			t.Fatalf("ev.Name = %q, want transfers", ev.Name)
		}
	case <-time.After(time.Second):
		t.Fatal("user 1 did not receive event")
	}

	select {
	case ev := <-ch2:
		t.Fatalf("user 2 unexpectedly received user 1 event: %+v", ev)
	default:
	}

	h.PublishAll("downloads", map[string]bool{"changed": true})
	for _, ch := range []<-chan Event{ch1, ch2} {
		select {
		case ev := <-ch:
			if ev.Name != "downloads" {
				t.Fatalf("broadcast ev.Name = %q, want downloads", ev.Name)
			}
		case <-time.After(time.Second):
			t.Fatal("subscriber missed broadcast event")
		}
	}
}

func TestHubSlowConsumerDoesNotBlockAndCloseExits(t *testing.T) {
	h := NewHub()
	ch, unsub := h.Subscribe(1)
	defer unsub()

	for range subscriberBuffer + 10 {
		h.PublishAll("transfers", map[string]int{"n": 1})
	}
	if got := len(ch); got != subscriberBuffer {
		t.Fatalf("buffer len = %d, want %d", got, subscriberBuffer)
	}

	h.Close()
	// Drain buffered events, then channel must be closed.
	for range subscriberBuffer {
		<-ch
	}
	if _, ok := <-ch; ok {
		t.Fatal("expected channel closed after Hub.Close")
	}
}

func TestHubIgnoresInvalidEventsAndClosedSubscriptions(t *testing.T) {
	var absent *Hub
	absent.PublishAll("event", nil)
	h := NewHub()
	ch, unsub := h.Subscribe(1)
	h.PublishAll("", nil)
	h.PublishAll("bad", make(chan int))
	select {
	case ev := <-ch:
		t.Fatalf("unexpected event: %v", ev)
	default:
	}
	unsub()
	unsub()
	h.Close()
	h.Close()
	closed, done := h.Subscribe(1)
	done()
	if _, ok := <-closed; ok {
		t.Fatal("subscription after close must be closed")
	}
	h.PublishAll("late", nil)
}
