package streamer

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

// openHolds is how many readers keep a file of the torrent shown.
func (f *selFixture) openHolds() int {
	f.s.mu.Lock()
	g := f.s.seedGates[f.hash]
	f.s.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.open {
		n += c
	}
	return n
}

// hiddenWhole is a seed of file a whose file d, whole in the piece cache and
// checked before, nobody selected: its pieces read as incomplete to the engine.
func hiddenWhole(t *testing.T) *selFixture {
	t.Helper()
	f := newSelFixture(t, 0)
	for i := range selNames {
		selWrite(t, f.cached(i), f.content[i])
	}
	tor := f.activate(t)
	verified(t, f.s, f.hash)
	r := f.s.openReader(tor.Files()[3])
	if _, err := io.ReadAll(r); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	f.wantHidden(t, "the seed", tor, 0, 1, 2)
	return f
}

// Hidden from the peers is not missing: whoever saves the file still gets it.
func TestCompleteFileOpensAFileHiddenFromTheSeed(t *testing.T) {
	f := hiddenWhole(t)
	requireWhole(t, f.s, f.hash, 3, f.content[3], "")
}

// A paused save reads nothing for minutes, and must go on afterwards.
func TestCompleteFileSurvivesALongPause(t *testing.T) {
	f := hiddenWhole(t)
	got, err := f.s.CompleteFile(f.hash, 3)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 100)
	if _, err := io.ReadFull(got, head); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		f.s.gcTick(time.Now().Add(time.Hour))
	}
	rest, err := io.ReadAll(got)
	if err != nil || !bytes.Equal(append(head, rest...), f.content[3]) {
		t.Fatalf("after the pause: %d bytes, %v", len(rest), err)
	}
	other, err := f.s.CompleteFile(f.hash, 3)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // closing twice must not release the other save
		if err := got.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.openHolds(); n != 1 {
		t.Fatalf("%d holds, want the other save's", n)
	}
	_ = other.Close()
	tor, _ := f.s.Client().Torrent(f.hash)
	f.wantHidden(t, "the seed after the save", tor, 0, 1, 2)
}

// A refused save must not leave the file offered for good.
func TestCompleteFileRefusedHoldsNothing(t *testing.T) {
	f := newSelFixture(t, 0)
	f.activate(t)
	verified(t, f.s, f.hash)
	if _, err := f.s.CompleteFile(f.hash, 3); !errors.Is(err, ErrFileIncomplete) {
		t.Fatalf("missing file: %v", err)
	}
	if n := f.openHolds(); n != 0 {
		t.Fatalf("%d holds left", n)
	}
}

// The player and the file lists take a file for missing by these numbers. A
// finished one kept out of the seed is on disk; one nobody finished is not.
func TestInfoReportsAFinishedFileHiddenFromTheSeedAsWhole(t *testing.T) {
	f := newSelFixture(t, 0, 1, 3)
	f.stopped[3] = true
	tor := f.activate(t)
	verified(t, f.s, f.hash)
	f.wantHidden(t, "the seed", tor, 0, 1, 2, 3, 4)
	info, err := f.s.Get(f.hash)
	if err != nil {
		t.Fatal(err)
	}
	for i, whole := range []bool{true, true, false, true} {
		got := info.Files[i]
		if (got.Downloaded == selFile) != whole || (got.Progress == 1) != whole {
			t.Errorf("%s: %d bytes, progress %v; whole = %v", got.Path, got.Downloaded, got.Progress, whole)
		}
	}
}

// Watched to the end without being downloaded: still whole in the cache, and
// still savable, once it is hidden again. Showing a neighbour, which shares a
// piece with it, does not change that; losing its data does, once it is shown again.
func TestInfoReportsAWatchedFileHiddenAgainAsWhole(t *testing.T) {
	f := hiddenWhole(t)
	tor, _ := f.s.Client().Torrent(f.hash)
	whole := func(when string, want ...bool) {
		t.Helper()
		info, err := f.s.Get(f.hash)
		if err != nil {
			t.Fatal(err)
		}
		for i, w := range want {
			if got := info.Files[i]; (got.Progress == 1) != w || (got.Downloaded == selFile) != w {
				t.Errorf("%s, %s: %d bytes, progress %v; whole = %v", when, got.Path, got.Downloaded, got.Progress, w)
			}
		}
	}
	whole("hidden", true, true, true, true)

	r := f.s.openReader(tor.Files()[2])
	if _, err := io.ReadAll(r); err != nil {
		t.Fatal(err)
	}
	whole("neighbour shown", true, true, true, true)
	_ = r.Close()
	f.wantHidden(t, "the seed", tor, 0, 1, 2)
	whole("neighbour hidden", true, true, true, true)

	selWrite(t, f.cached(3), make([]byte, selFile))
	release := f.s.holdPieces(tor, spanOf(tor.Files()[3]))
	verified(t, f.s, f.hash)
	release()
	f.wantHidden(t, "the seed without d", tor, 0, 1, 2)
	// c shares piece 7 with d, which can no longer be verified.
	whole("data lost", true, true, false, false)
}
