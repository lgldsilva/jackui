package main

import (
	"context"
	"testing"
	"time"
)

func TestUploadTrackerCountsInFlightUploads(t *testing.T) {
	tr := newUploadTracker()
	if got := tr.ActiveCount(); got != 0 {
		t.Fatalf("fresh tracker ActiveCount = %d, want 0", got)
	}
	tr.inc()
	tr.inc()
	if got := tr.ActiveCount(); got != 2 {
		t.Fatalf("ActiveCount after 2 inc = %d, want 2", got)
	}
	tr.dec()
	if got := tr.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after dec = %d, want 1", got)
	}
	tr.dec()
	tr.dec() // never below zero
	if got := tr.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after extra dec = %d, want 0", got)
	}
}

func TestUploadTrackerWaitIdleUnblocksOnLastDec(t *testing.T) {
	tr := newUploadTracker()
	tr.inc()
	done := make(chan bool, 1)
	go func() { done <- tr.WaitIdle(context.Background()) }()
	select {
	case <-done:
		t.Fatal("WaitIdle returned while an upload was still in flight")
	case <-time.After(30 * time.Millisecond):
	}
	tr.dec()
	select {
	case drained := <-done:
		if !drained {
			t.Fatal("WaitIdle reported not drained after the last upload finished")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WaitIdle did not return after the last upload finished")
	}
}

func TestUploadTrackerWaitIdleHonoursContext(t *testing.T) {
	tr := newUploadTracker()
	tr.inc()
	defer tr.dec()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if tr.WaitIdle(ctx) {
		t.Fatal("WaitIdle drained=true with an upload still in flight after ctx expiry")
	}
}

func TestUploadTrackerNilSafe(t *testing.T) {
	var tr *uploadTracker
	tr.inc()
	tr.dec()
	if got := tr.ActiveCount(); got != 0 {
		t.Fatalf("nil tracker ActiveCount = %d, want 0", got)
	}
	if !tr.WaitIdle(context.Background()) {
		t.Fatal("nil tracker WaitIdle = false, want true")
	}
	if trackUploads(nil) == nil {
		t.Fatal("trackUploads(nil) returned nil handler")
	}
}
