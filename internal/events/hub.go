// Package events implements an in-memory, non-blocking pub/sub hub for
// server-sent events (GET /api/events). Slow subscribers drop excess events
// rather than blocking producers.
package events

import (
	"encoding/json"
	"sync"
)

const subscriberBuffer = 32

// Event is a single typed SSE message ready for wire formatting.
type Event struct {
	Name string
	Data []byte
}

type subscriber struct {
	userID int
	ch     chan Event
}

// Hub fans out real-time domain notifications to connected SSE clients.
type Hub struct {
	mu     sync.RWMutex
	closed bool
	subs   map[*subscriber]struct{}
}

// NewHub returns a ready-to-use event hub.
func NewHub() *Hub {
	return &Hub{
		subs: make(map[*subscriber]struct{}),
	}
}

// Subscribe registers a listener for events addressed to userID (and broadcast
// events). Call the returned unsubscribe function when the HTTP stream ends.
func (h *Hub) Subscribe(userID int) (<-chan Event, func()) {
	sub := &subscriber{
		userID: userID,
		ch:     make(chan Event, subscriberBuffer),
	}
	h.mu.Lock()
	if h.closed {
		close(sub.ch)
		h.mu.Unlock()
		return sub.ch, func() {}
	}
	h.subs[sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			if _, ok := h.subs[sub]; ok {
				delete(h.subs, sub)
				close(sub.ch)
			}
			h.mu.Unlock()
		})
	}
	return sub.ch, unsub
}

// PublishUser delivers name+payload to subscribers matching userID (or all
// subscribers when userID <= 0). Safe to call on a nil Hub.
func (h *Hub) PublishUser(userID int, name string, payload any) {
	if h == nil || name == "" {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ev := Event{Name: name, Data: data}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	for sub := range h.subs {
		if userID > 0 && sub.userID > 0 && sub.userID != userID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

// PublishAll broadcasts name+payload to every connected subscriber.
func (h *Hub) PublishAll(name string, payload any) {
	h.PublishUser(0, name, payload)
}

// Close closes all active subscriber channels so in-flight SSE handlers exit
// cleanly during graceful shutdown.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for sub := range h.subs {
		delete(h.subs, sub)
		close(sub.ch)
	}
}
