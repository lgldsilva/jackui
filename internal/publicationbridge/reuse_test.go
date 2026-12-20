package publicationbridge

import (
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationsource"
)

func TestSourceReusedAcrossConsecutiveBodies(t *testing.T) {
	fx := buildFixture(t, 20)
	s := fx.stager(t, func(c *Config) { c.IdleTTL = 5 * time.Second })
	var opens atomic.Int64
	s.beforeOpen = func() { opens.Add(1) }

	for i := 0; i < 2; i++ {
		body, err := open(withTimeout(t), s, ref)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if _, err := io.ReadAll(body); err != nil {
			_ = body.Close()
			t.Fatalf("read %d: %v", i, err)
		}
		if err := body.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
	if got := opens.Load(); got != 1 {
		t.Fatalf("beforeOpen called %d times, want 1 (source should be reused)", got)
	}
	if s.slots() != 1 {
		t.Fatalf("slots=%d, want 1 idle slot kept alive", s.slots())
	}
}

func TestSourceIdleEvictionClosesAndRemovesCache(t *testing.T) {
	fx := buildFixture(t, 21)
	s := fx.stager(t, func(c *Config) { c.IdleTTL = 80 * time.Millisecond })
	var opens atomic.Int64
	s.beforeOpen = func() { opens.Add(1) }

	body, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if err := body.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.slots() == 0 && len(entries(t, fx.cacheRoot)) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 || s.slots() != 0 {
		t.Fatalf("idle entry not evicted: left=%v slots=%d", left, s.slots())
	}

	body2, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	_ = body2.Close()
	if got := opens.Load(); got != 2 {
		t.Fatalf("beforeOpen called %d times, want 2 after idle eviction", got)
	}
}

func TestSourceBusyWhileInUseEvenWithIdleTTL(t *testing.T) {
	fx := buildFixture(t, 22)
	s := fx.stager(t, func(c *Config) { c.IdleTTL = 5 * time.Second })

	first, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	defer first.Close()
	if _, err := open(withTimeout(t), s, ref); !errors.Is(err, publicationsource.ErrBusy) {
		t.Fatalf("concurrent open err=%v, want ErrBusy", err)
	}
}

func TestStagerCloseDestroysIdleSource(t *testing.T) {
	fx := buildFixture(t, 23)
	s := fx.stager(t, func(c *Config) { c.IdleTTL = 30 * time.Second })

	body, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := body.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if s.slots() != 1 {
		t.Fatalf("slots=%d, want 1 idle slot", s.slots())
	}
	if err := s.Close(); err != nil {
		t.Fatalf("stager close: %v", err)
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 || s.slots() != 0 {
		t.Fatalf("idle source leaked on Close: left=%v slots=%d", left, s.slots())
	}
}

func TestZeroIdleTTLClosesImmediately(t *testing.T) {
	fx := buildFixture(t, 24)
	s := fx.stager(t, nil)
	var opens atomic.Int64
	s.beforeOpen = func() { opens.Add(1) }

	for i := 0; i < 2; i++ {
		body, err := open(withTimeout(t), s, ref)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if err := body.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
		if s.slots() != 0 || len(entries(t, fx.cacheRoot)) != 0 {
			t.Fatalf("iter %d leaked slot/cache", i)
		}
	}
	if got := opens.Load(); got != 2 {
		t.Fatalf("beforeOpen called %d times, want 2 with zero IdleTTL", got)
	}
}
