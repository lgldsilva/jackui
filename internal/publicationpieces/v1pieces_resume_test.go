package publicationpieces

import (
	"context"
	"crypto/sha256"
	"encoding"
	"errors"
	"io"
	"testing"
)

// passUntil reads a fresh pass over the target until it delivered at least
// n bytes and returns its checkpoint there.
func passUntil(t *testing.T, f *v1Fixture, target int, n int64) Checkpoint {
	t.Helper()
	b, err := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewV1PieceReader(context.Background(), b, newMemPieces(f))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	for r.Offset() < n {
		if _, err := r.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	cp, ok := r.Checkpoint()
	if !ok || cp.Offset != n {
		t.Fatalf("checkpoint = %+v, %v; want offset %d", cp, ok, n)
	}
	return cp
}

// TestResumeAtEveryOffsetYieldsTheWholeFileDigest: a pass resumed from the
// checkpoint of an earlier pass — at every offset, mid-piece and on piece
// boundaries — delivers exactly the remaining bytes and observes the digest
// of the WHOLE file, reading only the pieces from the checkpoint on.
func TestResumeAtEveryOffsetYieldsTheWholeFileDigest(t *testing.T) {
	f, target := standard(t)
	want := sha256Hex(f.target(target))
	for off := int64(1); off < f.sizes[target]; off++ {
		cp := passUntil(t, f, target, off)
		b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
		src := newMemPieces(f)
		r, err := NewV1PieceReader(context.Background(), b, src)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.ResumeAt(cp); err != nil {
			t.Fatalf("offset %d: ResumeAt: %v", off, err)
		}
		if r.Offset() != off {
			t.Fatalf("offset %d: Offset after resume = %d", off, r.Offset())
		}
		got, err := readAll(r)
		if err != nil {
			t.Fatalf("offset %d: %v", off, err)
		}
		if string(got) != string(f.target(target)[off:]) {
			t.Fatalf("offset %d: resumed bytes differ", off)
		}
		digest, ok := r.Observed()
		if !ok || digest.String() != want {
			t.Fatalf("offset %d: digest %q,%v want %q", off, digest, ok, want)
		}
		firstPiece := int((f.offset(target) + off) / f.pieceLength)
		if src.calls[0] != firstPiece {
			t.Fatalf("offset %d: first piece read %d, want %d", off, src.calls[0], firstPiece)
		}
	}
}

// TestResumeAtRefusesInvalidCheckpoints: a checkpoint is accepted only on a
// fresh pass and only when it is a SHA-256 state at exactly its offset,
// strictly inside the file.
func TestResumeAtRefusesInvalidCheckpoints(t *testing.T) {
	f, target := standard(t)
	good := passUntil(t, f, target, 7)
	other := passUntil(t, f, target, 9)
	mismatched := Checkpoint{Offset: 7, State: other.State}
	h := sha256.New()
	h.Write(make([]byte, 7))
	state, _ := h.(encoding.BinaryMarshaler).MarshalBinary()
	badMagic := append([]byte(nil), good.State...)
	badMagic[0] ^= 0xff
	cases := map[string]Checkpoint{
		"bad magic":           {Offset: 7, State: badMagic},
		"zero offset":         {Offset: 0, State: good.State},
		"negative offset":     {Offset: -1, State: good.State},
		"at the end":          {Offset: f.sizes[target], State: good.State},
		"past the end":        {Offset: f.sizes[target] + 1, State: good.State},
		"state of another n":  mismatched,
		"garbage state":       {Offset: 7, State: []byte("not a sha256 state")},
		"empty state":         {Offset: 7},
		"truncated state":     {Offset: 7, State: good.State[:len(good.State)-1]},
		"zeros of the length": {Offset: 7, State: state[:len(state)-1]},
	}
	for name, cp := range cases {
		b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
		r, _ := NewV1PieceReader(context.Background(), b, newMemPieces(f))
		if err := r.ResumeAt(cp); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: ResumeAt = %v, want ErrInvalid", name, err)
		}
		// A refused checkpoint leaves the pass untouched: it still reads the
		// whole file from byte zero.
		got, err := readAll(r)
		if err != nil || string(got) != string(f.target(target)) {
			t.Errorf("%s: pass after refusal: %d bytes, %v", name, len(got), err)
		}
	}
	// Not on a pass that already delivered bytes, failed or was closed.
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	r, _ := NewV1PieceReader(context.Background(), b, newMemPieces(f))
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err := r.ResumeAt(good); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ResumeAt after a read = %v", err)
	}
	r.Close()
	if err := r.ResumeAt(good); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ResumeAt after Close = %v", err)
	}
	var nilReader *V1PieceReader
	if err := nilReader.ResumeAt(good); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ResumeAt = %v", err)
	}
	if _, ok := nilReader.Checkpoint(); ok {
		t.Fatal("nil reader has a checkpoint")
	}
}

// TestCheckpointOnlyForAHealthyPass: no checkpoint before the first byte,
// after a failure, or after Close; the checkpoint is a copy the caller may
// scribble on.
func TestCheckpointOnlyForAHealthyPass(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	src := newMemPieces(f)
	r, _ := NewV1PieceReader(context.Background(), b, src)
	if _, ok := r.Checkpoint(); ok {
		t.Fatal("checkpoint before any byte")
	}
	if _, err := io.ReadFull(r, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	cp, ok := r.Checkpoint()
	if !ok || cp.Offset != 4 {
		t.Fatalf("checkpoint = %+v, %v", cp, ok)
	}
	for i := range cp.State {
		cp.State[i] = 0
	}
	again, _ := r.Checkpoint()
	if again.State[len(again.State)-1] != 4 {
		t.Fatal("checkpoint shares memory with the pass")
	}
	src.missing[2] = true
	if _, err := readAll(r); err == nil {
		t.Fatal("pass over a missing piece succeeded")
	}
	if _, ok := r.Checkpoint(); ok {
		t.Fatal("checkpoint of a failed pass")
	}
	r2, _ := NewV1PieceReader(context.Background(), b, newMemPieces(f))
	_, _ = r2.Read(make([]byte, 4))
	r2.Close()
	if _, ok := r2.Checkpoint(); ok {
		t.Fatal("checkpoint of a closed pass")
	}
}

// TestResumedPassStillProvesEveryPiece: resuming does not trust the source
// any more than a pass from zero — a corrupted piece after the checkpoint
// fails the pass with no digest.
func TestResumedPassStillProvesEveryPiece(t *testing.T) {
	f, target := standard(t)
	cp := passUntil(t, f, target, 6)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	src := newMemPieces(f)
	src.corruptByte(int(f.offset(target)) + 6)
	r, _ := NewV1PieceReader(context.Background(), b, src)
	if err := r.ResumeAt(cp); err != nil {
		t.Fatal(err)
	}
	if _, err := readAll(r); !errors.Is(err, ErrPieceMismatch) {
		t.Fatalf("resumed pass over a corrupted piece = %v", err)
	}
	if _, ok := r.Observed(); ok {
		t.Fatal("digest from a failed resumed pass")
	}
}
