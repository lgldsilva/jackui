package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

const activateHash = "0123456789abcdef0123456789abcdef01234567"

type fakeOrigins struct{ err error }

func (f fakeOrigins) OriginForSource(context.Context, publicationintent.SourceRef) (publicationintent.OriginIdentity, error) {
	return publicationintent.OriginIdentity{InfoHash: activateHash, FileIndex: 1, Length: 3}, f.err
}

type fakeTorrents struct {
	events    []string
	ensureErr error
}

func (f *fakeTorrents) EnsureActive(_ context.Context, magnet string) (metainfo.Hash, error) {
	f.events = append(f.events, "ensure "+magnet)
	var h metainfo.Hash
	_ = h.FromHexString(activateHash)
	return h, f.ensureErr
}
func (f *fakeTorrents) AcquireViewerFor(h metainfo.Hash, owner string) {
	f.events = append(f.events, "acquire "+h.HexString()+" "+owner)
}
func (f *fakeTorrents) ReleaseViewerFor(h metainfo.Hash, owner string) (bool, bool) {
	f.events = append(f.events, "release "+h.HexString()+" "+owner)
	return false, false
}

func (f *fakeTorrents) OfferFile(_ metainfo.Hash, index int) func() {
	f.events = append(f.events, fmt.Sprint("offer ", index))
	return func() { f.events = append(f.events, fmt.Sprint("hide ", index)) }
}

type fakeBody struct {
	io.Reader
	closed *int
}

func (b fakeBody) Close() error                           { *b.closed++; return nil }
func (fakeBody) Origin() publicationintent.OriginIdentity { return publicationintent.OriginIdentity{} }
func (fakeBody) Observed(int64) (string, bool)            { return "", false }

type fakeInner struct {
	err    error
	calls  int
	closed int
	log    *fakeTorrents
}

func (f *fakeInner) OpenProvenBody(context.Context, string, string, string, string) (publicationintent.ProvenBody, error) {
	f.calls++
	f.log.events = append(f.log.events, "open")
	if f.err != nil {
		return nil, f.err
	}
	return fakeBody{Reader: strings.NewReader("abc"), closed: &f.closed}, nil
}

func TestActivatingStagerHoldsTheTorrentForTheBody(t *testing.T) {
	tor := &fakeTorrents{}
	inner := &fakeInner{log: tor}
	s := activatingStager{inner: inner, origins: fakeOrigins{}, torrents: tor}
	body, err := s.OpenProvenBody(context.Background(), "node", "p", "a", "v")
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	_ = body.Close()
	want := []string{"ensure magnet:?xt=urn:btih:" + activateHash, "acquire " + activateHash + " publication", "offer 1", "open", "hide 1", "release " + activateHash + " publication"}
	if fmt.Sprint(tor.events) != fmt.Sprint(want) || inner.closed != 1 {
		t.Fatalf("events=%v closed=%d, want %v and one inner close", tor.events, inner.closed, want)
	}
}

func TestActivatingStagerReleasesWhenTheOpenFails(t *testing.T) {
	tor := &fakeTorrents{}
	boom := errors.New("boom")
	s := activatingStager{inner: &fakeInner{err: boom, log: tor}, origins: fakeOrigins{}, torrents: tor}
	if _, err := s.OpenProvenBody(context.Background(), "node", "p", "a", "v"); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if last := fmt.Sprint(tor.events[len(tor.events)-2:]); last != "[hide 1 release "+activateHash+" publication]" {
		t.Fatalf("events=%v, want the file hidden and the viewer released", tor.events)
	}
}

func TestActivatingStagerStopsWhenTheTorrentCannotStart(t *testing.T) {
	tor := &fakeTorrents{ensureErr: errors.New("no peers")}
	inner := &fakeInner{log: tor}
	s := activatingStager{inner: inner, origins: fakeOrigins{}, torrents: tor}
	if _, err := s.OpenProvenBody(context.Background(), "node", "p", "a", "v"); err == nil || inner.calls != 0 {
		t.Fatalf("err=%v inner calls=%d, want an error before opening", err, inner.calls)
	}
	for _, e := range tor.events {
		if strings.HasPrefix(e, "acquire") {
			t.Fatalf("acquired a viewer on a torrent that did not start: %v", tor.events)
		}
	}
}

// Without a journaled origin the inner stager decides (it refuses terminally).
func TestActivatingStagerLeavesAnUnknownSourceToTheStager(t *testing.T) {
	tor := &fakeTorrents{}
	inner := &fakeInner{err: publicationintent.ErrSourceMismatch, log: tor}
	s := activatingStager{inner: inner, origins: fakeOrigins{err: publicationintent.ErrNotFound}, torrents: tor}
	if _, err := s.OpenProvenBody(context.Background(), "node", "p", "a", "v"); !errors.Is(err, publicationintent.ErrSourceMismatch) {
		t.Fatalf("err=%v", err)
	}
	if fmt.Sprint(tor.events) != "[open]" {
		t.Fatalf("events=%v, want only the inner open", tor.events)
	}
}

// Body reads go through the loopback peer, not the streamer's readers, so
// nothing else renews the lease: the body renews it while it is open and
// stops when it closes, leaving the lease count balanced.
func TestActivatingStagerRenewsTheLeaseWhileTheBodyIsOpen(t *testing.T) {
	tor := &lockedTorrents{}
	s := activatingStager{inner: &fakeInner{log: &fakeTorrents{}}, origins: fakeOrigins{}, torrents: tor, renewEvery: 5 * time.Millisecond}
	body, err := s.OpenProvenBody(context.Background(), "node", "p", "a", "v")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for tor.count("acquire") < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("lease not renewed: %v", tor.snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = body.Close()
	after := tor.count("acquire")
	time.Sleep(30 * time.Millisecond)
	if tor.count("acquire") != after {
		t.Fatal("still renewing after close")
	}
	if a, r := tor.count("acquire"), tor.count("release"); a != r {
		t.Fatalf("acquire=%d release=%d, want balanced", a, r)
	}
}

type lockedTorrents struct {
	mu sync.Mutex
	fakeTorrents
}

func (*lockedTorrents) OfferFile(metainfo.Hash, int) func() { return func() {} }

func (l *lockedTorrents) EnsureActive(ctx context.Context, m string) (metainfo.Hash, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fakeTorrents.EnsureActive(ctx, m)
}
func (l *lockedTorrents) AcquireViewerFor(h metainfo.Hash, o string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fakeTorrents.AcquireViewerFor(h, o)
}
func (l *lockedTorrents) ReleaseViewerFor(h metainfo.Hash, o string) (bool, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fakeTorrents.ReleaseViewerFor(h, o)
}
func (l *lockedTorrents) count(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.events {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}
func (l *lockedTorrents) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

func (f *fakeTorrents) ResolveMetainfo(context.Context, string) (metainfo.Hash, error) {
	return metainfo.Hash{}, errors.New("not resolved in this test")
}
