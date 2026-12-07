package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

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
	want := []string{"ensure magnet:?xt=urn:btih:" + activateHash, "acquire " + activateHash + " publication", "open", "release " + activateHash + " publication"}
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
	if last := tor.events[len(tor.events)-1]; last != "release "+activateHash+" publication" {
		t.Fatalf("events=%v, want the viewer released", tor.events)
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
