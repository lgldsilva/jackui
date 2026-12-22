package contentid

import (
	"bytes"
	"context"
	// #nosec G505 -- sha1 import for BitTorrent v1 piece hashing (protocol), not security crypto
	"crypto/sha1"
	"errors"
	"io"
)

// maxSamplePiece is the largest piece worth reading to tell a file apart.
const maxSamplePiece = 256 << 20

// PieceSample checks some of the pieces that lie wholly inside one file of a v1
// torrent, where PieceCheck wants them all. The torrent's last piece may be short,
// and counts when it is inside the file.
type PieceSample struct {
	PieceLen           int64
	FileStart, FileLen int64  // of the file, in the torrent's data
	Total              int64  // length of the torrent's data
	Hashes             []byte // the SHA-1 of every piece, one after the other
}

// inside returns the first piece wholly inside the file and how many there are.
func (s PieceSample) inside() (first, count int64) {
	if s.PieceLen <= 0 || s.PieceLen > maxSamplePiece || s.FileLen <= 0 || s.FileStart < 0 {
		return 0, 0
	}
	end := s.FileStart + s.FileLen
	first = (s.FileStart + s.PieceLen - 1) / s.PieceLen
	last := end / s.PieceLen // the first one not inside
	if end == s.Total && end%s.PieceLen != 0 {
		last++
	}
	last = min(last, int64(len(s.Hashes)/sha1.Size))
	return first, max(0, last-first)
}

// Count is how many pieces lie wholly inside the file.
func (s PieceSample) Count() int64 { _, n := s.inside(); return n }

// Check reads up to limit pieces, spread from the first to the last, and tells how
// many it read and how many match; no more than budget bytes once it has read two.
// A piece past the end of the file does not match.
func (s PieceSample) Check(ctx context.Context, file io.ReaderAt, limit int, budget int64) (checked, matched int, read int64, err error) {
	first, count := s.inside()
	n := min(count, int64(limit))
	if s.PieceLen > 0 {
		n = min(n, max(2, budget/s.PieceLen))
	}
	for i := range n {
		if err := ctx.Err(); err != nil {
			return checked, matched, read, err
		}
		piece := first
		if n > 1 {
			piece += i * (count - 1) / (n - 1)
		}
		size := min(s.PieceLen, s.Total-piece*s.PieceLen)
		// #nosec G401 -- sha1 is the BitTorrent v1 piece hash (protocol), not a security-crypto use
		sum := sha1.New()
		got, err := io.Copy(sum, io.NewSectionReader(file, piece*s.PieceLen-s.FileStart, size))
		if err != nil && !errors.Is(err, io.EOF) {
			return checked, matched, read, err
		}
		checked++
		read += got
		if got == size && bytes.Equal(sum.Sum(nil), s.Hashes[piece*sha1.Size:(piece+1)*sha1.Size]) {
			matched++
		}
	}
	return checked, matched, read, nil
}
