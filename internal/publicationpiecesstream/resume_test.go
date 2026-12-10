package publicationpiecesstream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

// TestBodyResumesFromTheCheckpointOfAnEarlierBody: a first body delivers part
// of the file and records a checkpoint; a second body over the same Source
// resumes there, delivers only the rest, and observes the whole file's
// digest — the fixture's oracle.
func TestBodyResumesFromTheCheckpointOfAnEarlierBody(t *testing.T) {
	fx := buildFixture(t, 8)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	want := targetBytes(fx)
	cut := int64(len(want)) / 3

	first, err := a.OpenBody(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := first.Checkpoint(); ok {
		t.Fatal("checkpoint before any byte")
	}
	if _, err := io.ReadFull(first, make([]byte, cut)); err != nil {
		t.Fatal(err)
	}
	cp, ok := first.Checkpoint()
	if !ok || cp.Offset != cut {
		t.Fatalf("checkpoint=%+v ok=%v, want offset %d", cp, ok, cut)
	}
	if err := first.ResumeAt(cp); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ResumeAt on a body that delivered bytes = %v", err)
	}
	_ = first.Close()
	if _, ok := first.Checkpoint(); ok {
		t.Fatal("checkpoint after Close")
	}
	if err := first.r.ResumeAt(cp); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Reader.ResumeAt after Close = %v", err)
	}

	second, err := a.OpenBody(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.ResumeAt(publicationpieces.Checkpoint{Offset: cut, State: []byte("bogus")}); !errors.Is(err, publicationpieces.ErrInvalid) {
		t.Fatalf("bogus checkpoint = %v", err)
	}
	if err := second.ResumeAt(cp); err != nil {
		t.Fatalf("ResumeAt: %v", err)
	}
	rest, err := io.ReadAll(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rest, want[cut:]) {
		t.Fatalf("resumed body delivered %d bytes that differ from the file's rest", len(rest))
	}
	digest, ok := second.Observed(int64(len(want)))
	if !ok || digest != fx.SHA256[target] {
		t.Fatalf("digest=%q ok=%v, want the oracle %q", digest, ok, fx.SHA256[target])
	}
	if err := second.ResumeAt(cp); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ResumeAt on a complete body = %v", err)
	}
}
