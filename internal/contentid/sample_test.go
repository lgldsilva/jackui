package contentid

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"errors"
	"io"
	"slices"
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

// split maps data to files of these sizes.
func split(data []byte, pieceLen int64, sizes ...int64) (m PieceMap, files [][]byte) {
	m = PieceMap{PieceLen: pieceLen, Total: int64(len(data)), Hashes: hashes(data, pieceLen)}
	at := int64(0)
	for _, n := range sizes {
		m.Files = append(m.Files, Span{Start: at, Len: n})
		files = append(files, bytes.Clone(data[at:at+n]))
		at += n
	}
	return m, files
}

func opener(files [][]byte) func(int, int64) (io.ReaderAt, error) {
	return func(i int, _ int64) (io.ReaderAt, error) { return bytes.NewReader(files[i]), nil }
}

func TestPieceMap_InsideAndTouching(t *testing.T) {
	data := bytes.Repeat([]byte("abcdefghij"), 5) // 50 bytes, pieces of 8: the last has 2
	for name, tc := range map[string]struct{ before, size, first, end, from, to int64 }{
		"the whole torrent, its short last piece too": {0, 50, 0, 7, 0, 7},
		"between two pieces":                          {3, 9, 1, 1, 0, 2},
		"one piece, not aligned":                      {5, 11, 1, 2, 0, 2},
		"the end only":                                {47, 3, 6, 7, 5, 7},
		"the end, sharing the last piece":             {49, 1, 7, 7, 6, 7},
		"empty":                                       {8, 0, 0, 0, 0, 0},
	} {
		m, _ := split(data, 8, tc.before, tc.size, 50-tc.before-tc.size)
		first, end := m.Inside(1)
		from, to := m.Touching(1)
		if first != tc.first || end != tc.end || from != tc.from || to != tc.to {
			t.Errorf("%s: inside %d-%d, touching %d-%d", name, first, end, from, to)
		}
	}
	one := []Span{{Len: 16}}
	for name, m := range map[string]PieceMap{
		"nothing known": {}, "a file not there": {PieceLen: 8, Total: 16, Hashes: make([]byte, 40)},
		"huge pieces":    {PieceLen: maxSamplePiece + 1, Total: 16, Hashes: make([]byte, 20), Files: one},
		"hashes missing": {PieceLen: 8, Total: 16, Hashes: make([]byte, 20), Files: one},
	} {
		first, end := m.Inside(0)
		if from, to := m.Touching(0); first != end || from != to {
			t.Errorf("%s: has pieces", name)
		}
	}
}

// Whatever the layout, every piece matches when read across its files, and a change
// of any byte is seen in its piece and in no other.
func TestPieceMap_CheckSeesAnyChange(t *testing.T) {
	property := func(data []byte, cuts []uint8, p, where uint8) bool {
		if len(data) == 0 {
			return true
		}
		sizes, left := []int64{}, int64(len(data))
		for _, c := range cuts {
			n := int64(c) % (left + 1)
			sizes, left = append(sizes, n), left-n
		}
		m, files := split(data, int64(p%16)+1, append(sizes, left)...)
		changed := int64(where) % int64(len(data))
		for i, f := range m.Files {
			if changed >= f.Start && changed < f.Start+f.Len {
				files[i][changed-f.Start] ^= 0xff
			}
		}
		for piece := range m.count() {
			ok, _, err := m.Check(context.Background(), piece, opener(files))
			if err != nil || ok == (piece == changed/m.PieceLen) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Error(err)
	}
}

func TestPieceMap_CheckFailures(t *testing.T) {
	ctx := context.Background()
	m, files := split([]byte("abcd\x00\x00\x00\x00efgh"), 8, 4, 4, 4)
	m.Files[1].Pad, files[1] = true, nil
	if ok, read, err := m.Check(ctx, 0, opener(files)); !ok || read != 8 || err != nil {
		t.Errorf("padding is zeros nobody opens: %v %d %v", ok, read, err)
	}
	files[2] = files[2][:2]
	if ok, _, err := m.Check(ctx, 1, opener(files)); ok || !errors.Is(err, ErrShort) {
		t.Errorf("a file cut short: %v %v", ok, err)
	}
	gone := func(int, int64) (io.ReaderAt, error) { return nil, io.ErrClosedPipe }
	if _, _, err := m.Check(ctx, 1, gone); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("a file that does not open: %v", err)
	}
	if _, _, err := m.Check(ctx, 1, func(int, int64) (io.ReaderAt, error) { return broken{}, nil }); !errors.Is(err, io.ErrNoProgress) {
		t.Errorf("a disk that fails: %v", err)
	}
	over, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := m.Check(over, 0, opener(files)); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

type broken struct{}

func (broken) ReadAt([]byte, int64) (int, error) { return 0, io.ErrNoProgress }

func TestSpread(t *testing.T) {
	items := []int64{3, 5, 7, 9, 11, 13}
	for limit, want := range map[int][]int64{2: {3, 13}, 3: {3, 7, 13}, 6: items, 9: items} {
		if got := Spread(items, limit); !slices.Equal(got, want) {
			t.Errorf("%d of them: %v, want %v", limit, got, want)
		}
	}
}
