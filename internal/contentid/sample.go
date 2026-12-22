package contentid

import (
	"bytes"
	"context"
	// #nosec G505 -- sha1 import for BitTorrent v1 piece hashing (protocol), not security crypto
	"crypto/sha1"
	"errors"
	"io"
	"sort"
)

// maxSamplePiece is the largest piece worth reading to tell a file apart.
const maxSamplePiece = 256 << 20

// ErrShort: a file ends before the part of it a piece needs.
var ErrShort = errors.New("the file ends inside the piece")

// Span is where a file lies in its torrent's data.
type Span struct {
	Start, Len int64
	Pad        bool // zeros, not kept on disk
}

// PieceMap relates the pieces of a v1 torrent to its files, to check one piece at a
// time where PieceCheck reads a whole file.
type PieceMap struct {
	PieceLen, Total int64
	Hashes          []byte // the SHA-1 of every piece, one after the other
	Files           []Span // in order, without gaps
}

func (m PieceMap) usable(file int) bool {
	return m.PieceLen > 0 && m.PieceLen <= maxSamplePiece && file >= 0 && file < len(m.Files) &&
		m.Files[file].Len > 0 && m.count()*m.PieceLen >= m.Total
}

func (m PieceMap) count() int64 { return int64(len(m.Hashes) / sha1.Size) }

// Inside returns the pieces first <= p < end that lie wholly inside the file. The
// torrent's last piece may be short, and counts when it does.
func (m PieceMap) Inside(file int) (first, end int64) {
	if !m.usable(file) {
		return 0, 0
	}
	f := m.Files[file]
	first, end = (f.Start+m.PieceLen-1)/m.PieceLen, (f.Start+f.Len)/m.PieceLen
	if f.Start+f.Len == m.Total && m.Total%m.PieceLen != 0 {
		end++
	}
	return first, max(first, end)
}

// Touching returns the pieces first <= p < end that hold some of the file.
func (m PieceMap) Touching(file int) (first, end int64) {
	if !m.usable(file) {
		return 0, 0
	}
	f := m.Files[file]
	return f.Start / m.PieceLen, (f.Start+f.Len-1)/m.PieceLen + 1
}

// Check reads a piece from the files that make it up. open returns a file that has
// at least size bytes; its error is returned as it is.
func (m PieceMap) Check(ctx context.Context, piece int64, open func(file int, size int64) (io.ReaderAt, error)) (matched bool, read int64, err error) {
	at, end := piece*m.PieceLen, min((piece+1)*m.PieceLen, m.Total)
	// #nosec G401 -- sha1 is the BitTorrent v1 piece hash (protocol), not a security-crypto use
	sum := sha1.New()
	for i := sort.Search(len(m.Files), func(i int) bool { return m.Files[i].Start+m.Files[i].Len > at }); at < end; i++ {
		if err := ctx.Err(); err != nil {
			return false, read, err
		}
		f := m.Files[i]
		size := min(end, f.Start+f.Len) - at
		if size <= 0 {
			continue
		}
		var from io.ReaderAt = zeros{}
		if !f.Pad {
			if from, err = open(i, at-f.Start+size); err != nil {
				return false, read, err
			}
		}
		n, err := io.Copy(sum, io.NewSectionReader(from, at-f.Start, size))
		read += n
		if err != nil {
			return false, read, err
		}
		if n < size {
			return false, read, ErrShort
		}
		at += size
	}
	return bytes.Equal(sum.Sum(nil), m.Hashes[piece*sha1.Size:(piece+1)*sha1.Size]), read, nil
}

type zeros struct{}

func (zeros) ReadAt(p []byte, _ int64) (int, error) { clear(p); return len(p), nil }

// Spread picks at most limit of the items, evenly, always with the first and the
// last (limit is at least two then).
func Spread(items []int64, limit int) []int64 {
	if len(items) <= limit {
		return items
	}
	out := make([]int64, limit)
	for i := range out {
		out[i] = items[i*(len(items)-1)/max(1, limit-1)]
	}
	return out
}
