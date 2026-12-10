package atrest

import (
	"bytes"
	"math/rand/v2"
	"os"
	"sync"
	"testing"
)

// Concurrent ReadAt calls on one Reader share the reused unit buffers: every
// copy must happen under the lock, so no caller ever sees another unit's bytes
// (run with -race).
func TestReaderConcurrentReadAtIsConsistent(t *testing.T) {
	plain, enc, key := sc004Fixture(t, 9*UnitSize+123)
	want, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	r, err := openContainerFile(enc, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ra := r.(*ReadSeeker)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := range 8 {
		wg.Add(1)
		go func(seed uint64) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(seed, 99)) // #nosec G404 -- test offsets
			for range 300 {
				off := rng.IntN(len(want))
				n := 1 + rng.IntN(3*UnitSize)
				if off+n > len(want) {
					n = len(want) - off
				}
				got := make([]byte, n)
				if _, err := ra.ReadAt(got, int64(off)); err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(got, want[off:off+n]) {
					errs <- errMismatch
					return
				}
			}
		}(uint64(g))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

var errMismatch = os.ErrInvalid

// A unit that fails to open must not disturb the cached one, now that units
// decrypt into a reused spare buffer.
func TestReaderFailedOpenKeepsTheCachedUnit(t *testing.T) {
	plain, enc, key := sc004Fixture(t, 3*UnitSize)
	want, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt unit 1 on disk.
	f, err := os.OpenFile(enc, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xff, 0xee}, UnitOffset(1, UnitSize)+NonceSize+5); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := openContainerFile(enc, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ra := r.(*ReadSeeker)
	got := make([]byte, 100)
	for _, step := range []struct {
		off     int64
		wantErr bool
	}{{0, false}, {UnitSize, true}, {10, false}, {2 * UnitSize, false}, {UnitSize + 1, true}, {20, false}} {
		_, err := ra.ReadAt(got, step.off)
		if (err != nil) != step.wantErr {
			t.Fatalf("ReadAt(%d) err = %v, want error %v", step.off, err, step.wantErr)
		}
		if !step.wantErr && !bytes.Equal(got, want[step.off:step.off+100]) {
			t.Fatalf("ReadAt(%d) served wrong bytes after a failed unit", step.off)
		}
	}
}
