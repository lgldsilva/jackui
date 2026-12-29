package streamer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

func TestSeedOpenUnreadableSelection(t *testing.T) {
	f := selectionFixture(t, NewOfflineForTesting, 0, 1)
	f.stopped[1] = true
	resolve := f.s.seedSelection
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) { return nil, context.DeadlineExceeded })
	tor := f.activate(t)
	g := f.s.seedGateOf(tor)
	if g == nil || g.offers(0) || g.offers(4) {
		t.Fatal("offered a file before knowing the selection")
	}
	f.s.SetSeedSelection(resolve)
	f.s.hideUnselected(time.Now())
	wantPieces(t, "recovered selection", tor, 0, 1, 2)
	f.s.SetSeedSelection(nil)
	all, _ := f.s.activeFiles(f.hash)
	if !all(1) {
		t.Fatal("without a resolver every finished file is selected")
	}
}

func TestCompleteFileInspectionDoesNotOfferPieces(t *testing.T) {
	f := selectionFixture(t, NewOfflineForTesting, 0, 1)
	tor := f.activate(t)
	wantPieces(t, "before stop", tor, 0, 1, 2, 3, 4)
	f.stopped[1] = true
	f.s.hideUnselected(time.Now())
	g := f.s.seedGateOf(tor)
	file, err := f.s.CompleteFile(f.hash, 1)
	if err != nil {
		t.Fatal(err)
	}
	if file.Path != f.layout[1] || g.offers(4) {
		t.Error("inspection exposed a stopped file before the ownership check")
	}
	_ = file.Close() // refused by the caller
	if _, err := f.s.CompleteFile(f.hash, 3); !errors.Is(err, ErrFileIncomplete) {
		t.Fatalf("missing file: %v", err)
	}
	if g.offers(4) || g.offers(9) || f.openHolds() != 0 {
		t.Fatal("a refused or incomplete save exposed pieces")
	}
	requireWhole(t, f.s, f.hash, 1, f.content[1], f.layout[1])
}

func TestReopenDuringFileAccess(t *testing.T) {
	f := selectionFixture(t, NewOfflineForTesting, 0, 1)
	tor := f.activate(t)
	wantPieces(t, "seed", tor, 0, 1, 2, 3, 4)
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for range 20 {
			f.s.registerOpen(tor, false)
		}
	}()
	close(start)
	for range 20 {
		file, err := f.s.CompleteFile(f.hash, 0)
		if err != nil {
			t.Error(err)
		} else {
			_ = file.Close()
		}
		f.s.OfferFile(f.hash, 0)()
		if got := f.s.SourcePath(f.hash, 0); got.Path != f.layout[0] {
			t.Errorf("source = %+v", got)
		}
	}
	<-done
}

func TestCompleteFileHiddenCacheStaysReadable(t *testing.T) {
	f := selectionFixture(t, NewOfflineForTesting, 0)
	for i := range selNames {
		selWrite(t, f.cached(i), f.content[i])
	}
	tor := f.activate(t)
	verified(t, f.s, f.hash)
	f.wantHidden(t, "seed", tor, 0, 1, 2)
	file, err := f.s.CompleteFile(f.hash, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	f.s.hideUnselected(time.Now().Add(time.Hour))
	if f.openHolds() != 1 {
		t.Fatal("lost reader during pause")
	}
	got, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(got, f.content[3]) {
		t.Fatalf("read %d bytes after pause: %v", len(got), err)
	}
}

func TestRefusedExportDoesNotRenewPreviousPlayback(t *testing.T) {
	f := selectionFixture(t, NewOfflineForTesting, 0, 1)
	tor := f.activate(t)
	wantPieces(t, "before stop", tor, 0, 1, 2, 3, 4)
	f.stopped[1] = true
	f.s.hideUnselected(time.Now())
	f.s.OfferFile(f.hash, 1)()
	cutoff := time.Now()
	denied := errors.New("not the owner")
	_, err := f.s.CompleteFileFor(f.hash, 1, func(path string) error {
		if path != f.layout[1] || f.openHolds() != 0 {
			t.Fatal("wrong source or premature hold")
		}
		return denied
	})
	if !errors.Is(err, denied) {
		t.Fatalf("refused export: %v", err)
	}
	file, err := f.s.CompleteFile(f.hash, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	g := f.s.seedGateOf(tor)
	g.hide(tor, cutoff)
	if g.offers(4) {
		t.Fatal("a refused export renewed the previous playback's seed")
	}
}
