package contentid

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"errors"
	"io"
	"testing"
	"testing/quick"
)

func hashes(data []byte, pieceLen int64) (out []byte) {
	for len(data) > 0 {
		n := min(int64(len(data)), pieceLen)
		sum := sha1.Sum(data[:n]) //nolint:gosec // BitTorrent v1
		out, data = append(out, sum[:]...), data[n:]
	}
	return out
}

func TestPieceSample_Inside(t *testing.T) {
	data := bytes.Repeat([]byte("abcdefghij"), 5) // 50 bytes, pieces of 8: the last has 2
	for name, tc := range map[string]struct{ start, size, want int64 }{
		"the whole torrent, its short last piece too": {0, 50, 7},
		"between two pieces":                          {3, 9, 0},
		"one piece, not aligned":                      {5, 11, 1},
		"the end only":                                {47, 3, 1},
		"the end, sharing the last piece":             {49, 1, 0},
		"empty":                                       {8, 0, 0},
	} {
		s := PieceSample{PieceLen: 8, FileStart: tc.start, FileLen: tc.size, Total: 50, Hashes: hashes(data, 8)}
		if got := s.Count(); got != tc.want {
			t.Errorf("%s: %d pieces, want %d", name, got, tc.want)
		}
		checked, matched, _, err := s.Check(context.Background(), bytes.NewReader(data[tc.start:tc.start+tc.size]), 100, 1<<20)
		if err != nil || int64(checked) != tc.want || matched != checked {
			t.Errorf("%s: checked %d, matched %d, %v", name, checked, matched, err)
		}
	}
	for _, s := range []PieceSample{{}, {PieceLen: maxSamplePiece + 1, FileLen: 1 << 40, Total: 1 << 40, Hashes: make([]byte, 100)}, {PieceLen: 8, FileStart: -1, FileLen: 16, Total: 16, Hashes: make([]byte, 40)}} {
		if s.Count() != 0 {
			t.Errorf("%+v has pieces", s)
		}
	}
}

// Whatever the layout, the first and the last piece inside the file are read, and
// a change in either is seen.
func TestPieceSample_EndsAreAlwaysChecked(t *testing.T) {
	property := func(raw []byte, a, b, p uint8) bool {
		pieceLen := int64(p%16) + 1
		start := int64(a) % (int64(len(raw)) + 1)
		size := int64(b) % (int64(len(raw)) - start + 1)
		s := PieceSample{PieceLen: pieceLen, FileStart: start, FileLen: size, Total: int64(len(raw)), Hashes: hashes(raw, pieceLen)}
		first, n := s.inside()
		if n == 0 {
			return true
		}
		for _, piece := range []int64{first, first + n - 1} {
			file := bytes.Clone(raw[start : start+size])
			file[piece*pieceLen-start] ^= 0xff
			checked, matched, _, err := s.Check(context.Background(), bytes.NewReader(file), 2, 0)
			if err != nil || matched != checked-1 {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Error(err)
	}
}

func TestPieceSample_CheckLimits(t *testing.T) {
	data := make([]byte, 80)
	s := PieceSample{PieceLen: 8, FileLen: 80, Total: 80, Hashes: hashes(data, 8)}
	for _, tc := range []struct {
		limit   int
		budget  int64
		checked int
	}{{5, 1000, 5}, {5, 24, 3}, {5, 1, 2}, {1, 1000, 1}, {0, 1000, 0}} {
		checked, matched, read, err := s.Check(context.Background(), bytes.NewReader(data), tc.limit, tc.budget)
		if err != nil || checked != tc.checked || matched != checked || read != int64(8*checked) {
			t.Errorf("%+v: checked %d, matched %d, read %d, %v", tc, checked, matched, read, err)
		}
	}
	if checked, matched, _, err := s.Check(context.Background(), bytes.NewReader(data[:12]), 10, 1000); err != nil || checked != 10 || matched != 1 {
		t.Errorf("a file cut short: checked %d, matched %d, %v", checked, matched, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := s.Check(ctx, bytes.NewReader(data), 5, 1000); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if _, _, _, err := s.Check(context.Background(), broken{}, 5, 1000); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("broken disk: %v", err)
	}
}

type broken struct{}

func (broken) ReadAt([]byte, int64) (int, error) { return 0, io.ErrClosedPipe }
