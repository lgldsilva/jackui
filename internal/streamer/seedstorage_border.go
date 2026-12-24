package streamer

import (
	"bytes"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// byteSpan is a half-open byte range inside a piece.
type byteSpan struct{ begin, end int64 }

// borderPiece is a piece shared by a relocated file and one that is not. Only
// the ranges of the second are written; the relocated file is never touched.
// Refusing the whole piece would stop the torrent's downloads (write_errors.go)
// and with them the playback of a file next to a selected one.
type borderPiece struct {
	storage.PieceImpl
	writable []byteSpan // ascending
}

// WriteAt stores what belongs to files that are not relocated. The rest must be
// what the relocated file already holds: a difference means the local file or
// the received data is wrong, and neither can be repaired here.
func (p borderPiece) WriteAt(b []byte, off int64) (int, error) {
	end := off + int64(len(b))
	pos := off
	for _, s := range p.within(off, end) {
		if !p.holds(b[pos-off:s.begin-off], pos) {
			return 0, errRelocatedReadOnly
		}
		pos = s.end
	}
	if !p.holds(b[pos-off:], pos) {
		return 0, errRelocatedReadOnly
	}
	for _, s := range p.within(off, end) {
		if n, err := p.PieceImpl.WriteAt(b[s.begin-off:s.end-off], s.begin); err != nil {
			return int(s.begin-off) + n, err
		}
	}
	return len(b), nil
}

// within clips the writable ranges to [begin, end).
func (p borderPiece) within(begin, end int64) []byteSpan {
	var out []byteSpan
	for _, s := range p.writable {
		if c := (byteSpan{max(s.begin, begin), min(s.end, end)}); c.begin < c.end {
			out = append(out, c)
		}
	}
	return out
}

// holds reports whether the piece has exactly want at off.
func (p borderPiece) holds(want []byte, off int64) bool {
	if len(want) == 0 {
		return true
	}
	got := make([]byte, len(want))
	n, _ := p.ReadAt(got, off)
	return n == len(got) && bytes.Equal(got, want)
}

// borderRanges returns, for every locked piece that also holds bytes of a file
// that is not relocated, the ranges of those files.
func borderRanges(info *metainfo.Info, relocated *fileIndexSet, locked []bool) map[int][]byteSpan {
	out := map[int][]byteSpan{}
	pl := info.PieceLength
	if pl <= 0 || relocated == nil {
		return out
	}
	var off int64
	for i, f := range info.UpvertedFiles() {
		begin, end := off, off+f.Length
		off = end
		if f.Length == 0 || relocated.has(i) || strings.Contains(f.Attr, "p") { // padding is never stored
			continue
		}
		// Only its first and last piece can be shared.
		first, last := begin/pl, (end-1)/pl
		for p := first; p <= last; p += max(1, last-first) {
			if p < int64(len(locked)) && locked[p] {
				out[int(p)] = append(out[int(p)], byteSpan{max(begin-p*pl, 0), min(end-p*pl, pl)})
			}
		}
	}
	return out
}
