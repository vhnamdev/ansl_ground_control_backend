package pubsub

import "testing"

func TestSlowConsumerIsDisconnected(t *testing.T) {
	h := New[int]()
	fast := h.Subscribe(10)
	slow := h.Subscribe(1)
	h.Publish(1)
	h.Publish(2) // slow's buffer is full
	if _, ok := <-slow.C; !ok {
		t.Fatal("first value lost")
	}
	if _, ok := <-slow.C; ok {
		t.Fatal("slow consumer should have been closed")
	}
	if h.Len() != 1 {
		t.Fatalf("hub has %d subscribers", h.Len())
	}
	if v := <-fast.C; v != 1 {
		t.Fatal("fast consumer lost data")
	}
	fast.Close()
	fast.Close() // idempotent
	if h.Len() != 0 {
		t.Fatal("close did not unsubscribe")
	}
}
