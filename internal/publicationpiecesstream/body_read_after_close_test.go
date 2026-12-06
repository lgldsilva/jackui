package publicationpiecesstream

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// TestBodyReadAfterCloseDoesNotTurnACutPassIntoASourceFailure: a pass cut
// short by Close has no source failure — SourceError answers nil "for a pass
// that was merely cut short" — and a Read that arrives after the Close
// (refused with ErrClosed, no bytes) must not rewrite that verdict into
// ErrClosed/ErrPassClosed, which say the BODY was closed, not that the pass
// failed. No digest either: the cut pass delivered less than the file.
func TestBodyReadAfterCloseDoesNotTurnACutPassIntoASourceFailure(t *testing.T) {
	fx := buildFixture(t, 12)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	b, err := a.OpenBody(context.Background(), s, NewMemoryBudget(0))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, specs[target].Length/2)
	if _, err := io.ReadFull(b, buf); err != nil {
		t.Fatalf("half the file: %v", err)
	}
	if b.SourceError() != nil {
		t.Fatalf("SourceError=%v mid-pass, want nil while the pass is merely short", b.SourceError())
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	n, err := b.Read(make([]byte, 16))
	if n != 0 || !errors.Is(err, publicationstream.ErrClosed) {
		t.Fatalf("read after close: n=%d err=%v, want (0, ErrClosed)", n, err)
	}
	if err := b.SourceError(); err != nil {
		t.Fatalf("SourceError=%v after Close and a refused read, want nil: the pass was cut, not failed", err)
	}
	if _, ok := b.Observed(specs[target].Length); ok {
		t.Fatal("a cut pass answered a digest after Close")
	}
}
