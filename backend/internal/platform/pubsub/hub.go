// Package pubsub is an in-process fan-out hub used to feed server-streaming
// RPCs. Publishing never blocks: a subscriber that cannot keep up is
// disconnected (its channel is closed) so the client reconnects and receives
// a fresh snapshot, instead of silently missing state transitions.
package pubsub

import "sync"

// Hub broadcasts values of type T to subscribers.
type Hub[T any] struct {
	mu   sync.Mutex
	subs map[*Subscription[T]]struct{}
}

// Subscription is one consumer. Read from C until it is closed.
type Subscription[T any] struct {
	C    <-chan T
	ch   chan T
	hub  *Hub[T]
	once sync.Once
}

// New returns an empty hub.
func New[T any]() *Hub[T] { return &Hub[T]{subs: map[*Subscription[T]]struct{}{}} }

// Subscribe registers a consumer with the given buffer size.
func (h *Hub[T]) Subscribe(buffer int) *Subscription[T] {
	ch := make(chan T, buffer)
	s := &Subscription[T]{C: ch, ch: ch, hub: h}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Publish delivers v to every subscriber without blocking.
func (h *Hub[T]) Publish(v T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.ch <- v:
		default:
			// Slow consumer: drop it rather than block producers.
			delete(h.subs, s)
			s.once.Do(func() { close(s.ch) })
		}
	}
}

// Len returns the number of subscribers.
func (h *Hub[T]) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Close unsubscribes. Safe to call more than once.
func (s *Subscription[T]) Close() {
	s.hub.mu.Lock()
	delete(s.hub.subs, s)
	s.hub.mu.Unlock()
	s.once.Do(func() { close(s.ch) })
}
