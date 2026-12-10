package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type stubBody struct {
	io.Reader
	closed bool
}

func (b *stubBody) Close() error { b.closed = true; return nil }
func (b *stubBody) Origin() publicationintent.OriginIdentity {
	return publicationintent.OriginIdentity{}
}
func (b *stubBody) Observed(int64) (sha256 string, done bool) { return "", false }

type stubStager struct {
	name  string
	calls *[]string
}

func (s stubStager) OpenProvenBody(_ context.Context, _, path, _, _ string) (publicationintent.ProvenBody, error) {
	*s.calls = append(*s.calls, s.name+":"+path)
	return &stubBody{Reader: strings.NewReader("0123456789")}, nil
}

func TestSourceRouterPicksTheStagerBySource(t *testing.T) {
	var calls []string
	r := sourceRouter{local: stubStager{"local", &calls}, swarm: stubStager{"swarm", &calls}}
	for _, p := range []string{"torrent/abc/0", "swarm/abc/1"} {
		if _, err := r.OpenProvenBody(context.Background(), "n", p, "a", "v"); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(calls, ",") != "local:torrent/abc/0,swarm:swarm/abc/1" {
		t.Fatalf("calls=%v", calls)
	}
	r.swarm = nil
	if _, err := r.OpenProvenBody(context.Background(), "n", "swarm/abc/1", "a", "v"); !errors.Is(err, errSwarmDisabled) {
		t.Fatalf("swarm source without a swarm stager: err=%v", err)
	}
}

func TestPublicationProgressCountsUntilClose(t *testing.T) {
	var calls []string
	p := newPublicationProgress()
	r := sourceRouter{local: stubStager{"local", &calls}, progress: p}
	body, err := r.OpenProvenBody(publicationintent.WithIntentID(context.Background(), "pub-a"), "n", "torrent/abc/0", "a", "v")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(io.Discard, body, 4); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.BytesRead("pub-b"); ok {
		t.Fatal("another intent of the same file reports this one's progress")
	}
	if n, ok := p.BytesRead("pub-a"); !ok || n != 4 {
		t.Fatalf("progress=%d,%t want 4", n, ok)
	}
	_ = body.Close()
	if _, ok := p.BytesRead("pub-a"); ok {
		t.Fatal("a closed body still reports progress")
	}
}

type erroringBody struct{ stubBody }

func (erroringBody) SourceError() error { return errors.New("peer gone") }

func TestCountedAndHeldBodiesForwardTheSourceError(t *testing.T) {
	p := newPublicationProgress()
	counted := p.track("pub-x", &erroringBody{})
	held := &heldBody{ProvenBody: &erroringBody{}, release: func() {}}
	for _, b := range []any{counted, held} {
		s, ok := b.(interface{ SourceError() error })
		if !ok || s.SourceError() == nil {
			t.Fatalf("%T hides the source error", b)
		}
	}
}

type resumingStub struct {
	stubBody
	jump int64
}

func (b *resumingStub) ResumeTo(context.Context, int64) (int64, error) { return b.jump, nil }

// TestCountedAndHeldBodiesForwardResume: the wrappers keep a resumable body
// resumable, and the progress counts the skipped prefix as read.
func TestCountedAndHeldBodiesForwardResume(t *testing.T) {
	p := newPublicationProgress()
	counted := p.track("pub-r", &heldBody{ProvenBody: &resumingStub{jump: 64}, release: func() {}})
	r, ok := counted.(publicationintent.ResumableBody)
	if !ok {
		t.Fatal("countedBody hides ResumeTo")
	}
	if n, err := r.ResumeTo(context.Background(), 100); n != 64 || err != nil {
		t.Fatalf("ResumeTo = %d, %v", n, err)
	}
	if n, _ := p.BytesRead("pub-r"); n != 64 {
		t.Fatalf("progress=%d, want the skipped prefix", n)
	}
	plain := &heldBody{ProvenBody: &stubBody{}, release: func() {}}
	if n, err := plain.ResumeTo(context.Background(), 100); n != 0 || err != nil {
		t.Fatalf("plain body ResumeTo = %d, %v", n, err)
	}
}
