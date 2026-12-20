package publicationbridge

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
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

func TestOpeningAnotherTorrentEvictsIdleSource(t *testing.T) {
	fx1 := buildFixture(t, 25)
	fx2 := buildFixture(t, 26)
	ref2 := publicationintent.SourceRef{NodeID: node, Path: "/staging/other.bin", AssetID: "a2", AssetVersion: "v2"}

	origins := &mapOrigins{table: map[publicationintent.SourceRef]publicationintent.OriginIdentity{
		ref:  fx1.origin(1),
		ref2: fx2.origin(1),
	}}
	meta1 := DirMetainfo{Dir: fx1.metaDir}
	meta2 := DirMetainfo{Dir: fx2.metaDir}
	s, err := New(Config{
		NodeID:       node,
		Origins:      origins,
		Metainfo:     multiMetainfo{stores: []MetainfoStore{meta1, meta2}},
		Peers:        []string{fx1.seedAddr, fx2.seedAddr},
		CacheRoot:    fx1.cacheRoot,
		Capacity:     cacheCap,
		StallTimeout: stallIn,
		Memory:       publicationpiecesstream.NewMemoryBudget(16 << 20),
		IdleTTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Open & close torrent 1 -> parked idle.
	b1, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	if err := b1.Close(); err != nil {
		t.Fatalf("close 1: %v", err)
	}
	if s.slots() != 1 {
		t.Fatalf("slots=%d, want 1 idle", s.slots())
	}

	// Open torrent 2 -> evicts idle torrent 1 immediately.
	b2, err := open(withTimeout(t), s, ref2)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	if s.slots() != 1 {
		_ = b2.Close()
		t.Fatalf("slots=%d, want 1 (torrent 1 should have been evicted)", s.slots())
	}
	if err := b2.Close(); err != nil {
		t.Fatalf("close 2: %v", err)
	}
}

func TestStaleIdleEvictAndCloseWhileInUse(t *testing.T) {
	fx := buildFixture(t, 27)
	s := fx.stager(t, func(c *Config) { c.IdleTTL = 30 * time.Second })

	b1, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	if err := b1.Close(); err != nil {
		t.Fatalf("close 1: %v", err)
	}

	// Capture idle entry & stale generation, re-acquire, then invoke stale evictIdle.
	s.mu.Lock()
	var idleEntry *entry
	var staleGen uint64
	for _, e := range s.open {
		idleEntry = e
		staleGen = e.gen
	}
	s.mu.Unlock()

	b2, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	// Stale timer firing for old gen must be a no-op.
	s.evictIdle(idleEntry, staleGen)
	if s.slots() != 1 {
		t.Fatalf("stale evict dropped active slot")
	}

	// Closing stager while b2 is in-use, then closing b2 destroys via releaseEntry.
	if err := s.Close(); err != nil {
		t.Fatalf("stager close: %v", err)
	}
	if err := b2.Close(); err != nil {
		t.Fatalf("close 2: %v", err)
	}
	if s.slots() != 0 || len(entries(t, fx.cacheRoot)) != 0 {
		t.Fatalf("closed stager body leaked slot/cache")
	}
}

type multiMetainfo struct {
	stores []MetainfoStore
}

func (m multiMetainfo) Metainfo(ctx context.Context, h metainfo.Hash) ([]byte, error) {
	var lastErr error
	for _, st := range m.stores {
		b, err := st.Metainfo(ctx, h)
		if err == nil {
			return b, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
