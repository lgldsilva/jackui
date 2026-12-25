package transcode

import (
	"io"
	"math/bits"
)

const (
	mkvSegment      = 0x18538067
	mkvSeekHead     = 0x114D9B74
	mkvSeek         = 0x4DBB
	mkvSeekID       = 0x53AB
	mkvSeekPos      = 0x53AC
	mkvInfo         = 0x1549A966
	mkvTimeScale    = 0x2AD7B1
	mkvTracks       = 0x1654AE6B
	mkvTrackEntry   = 0xAE
	mkvTrackNumber  = 0xD7
	mkvTrackType    = 0x83
	mkvCues         = 0x1C53BB6B
	mkvCuePoint     = 0xBB
	mkvCueTime      = 0xB3
	mkvCuePositions = 0xB7
	mkvCueTrack     = 0xF7
	mkvCluster      = 0x1F43B675
)

type mkvElement struct {
	id   uint64
	data []byte // cut short when the element goes past the buffer
	size uint64
}

// ebmlNumber reads one variable-length number; ids keep their length marker.
func ebmlNumber(b []byte, keepMarker bool) (v uint64, n int, ok bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	n = bits.LeadingZeros8(b[0]) + 1
	if len(b) < n {
		return 0, 0, false
	}
	v = uint64(b[0])
	if !keepMarker {
		v &= 1<<(8-n) - 1
	}
	for _, c := range b[1:n] {
		v = v<<8 | uint64(c)
	}
	return v, n, true
}

func mkvHeader(b []byte) (id, size uint64, n int, ok bool) {
	id, a, ok := ebmlNumber(b, true)
	if !ok || a > 4 {
		return 0, 0, 0, false
	}
	size, c, ok := ebmlNumber(b[a:], false)
	return id, size, a + c, ok
}

// mkvEach walks sibling elements until one is cut short or visit says stop.
func mkvEach(b []byte, visit func(mkvElement) bool) {
	for len(b) > 0 {
		id, size, n, ok := mkvHeader(b)
		if !ok {
			return
		}
		b = b[n:]
		end := min(size, uint64(len(b)))
		if !visit(mkvElement{id: id, data: b[:end], size: size}) || end < size {
			return
		}
		b = b[end:]
	}
}

func mkvUint(b []byte) uint64 {
	var v uint64
	if len(b) > 8 {
		return 0
	}
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

// mkvLayout is what the elements before the first cluster say.
type mkvLayout struct {
	base  int64 // file offset the seek positions count from
	seek  map[uint64]int64
	scale uint64
	video uint64 // number of the first video track
}

func (l *mkvLayout) take(e mkvElement) {
	switch e.id {
	case mkvSeekHead:
		mkvEach(e.data, func(s mkvElement) bool {
			f := mkvFields(s.data)
			if pos := f[mkvSeekPos]; s.id == mkvSeek && pos < 1<<62 {
				switch id := f[mkvSeekID]; id {
				case mkvInfo, mkvTracks, mkvCues:
					l.seek[id] = int64(pos)
				}
			}
			return true
		})
	case mkvInfo:
		l.scale = 1_000_000
		if v, ok := mkvFields(e.data)[mkvTimeScale]; ok {
			l.scale = v
		}
	case mkvTracks:
		mkvEach(e.data, func(t mkvElement) bool {
			if t.id == mkvTrackEntry && l.video == 0 {
				l.video = mkvVideoTrack(t.data)
			}
			return l.video == 0
		})
	}
}

// mkvVideoTrack is the number of a video track, 0 for any other. It makes no map:
// a hostile file may have millions of entries.
func mkvVideoTrack(entry []byte) uint64 {
	var kind, number uint64
	mkvEach(entry, func(f mkvElement) bool {
		switch f.id {
		case mkvTrackType:
			kind = mkvUint(f.data)
		case mkvTrackNumber:
			number = mkvUint(f.data)
		}
		return true
	})
	if kind != 1 {
		return 0
	}
	return number
}

// mkvFields reads the children this package knows as numbers. The others are
// left out: a hostile file may have millions.
func mkvFields(b []byte) map[uint64]uint64 {
	out := make(map[uint64]uint64)
	mkvEach(b, func(f mkvElement) bool {
		switch f.id {
		case mkvSeekID, mkvSeekPos, mkvTimeScale:
			out[f.id] = mkvUint(f.data)
		}
		return true
	})
	return out
}

func mkvKeyframes(r io.ReaderAt, size int64, head []byte) ([]float64, error) {
	l, cues := mkvReadLayout(head)
	for _, id := range []uint64{mkvInfo, mkvTracks} {
		if (id == mkvInfo && l.scale != 0) || (id == mkvTracks && l.video != 0) {
			continue
		}
		b, err := l.fetch(r, size, id)
		if err != nil {
			return nil, err
		}
		l.take(mkvElement{id: id, data: b})
	}
	if l.scale == 0 || l.video == 0 {
		return nil, errNoKeyframeIndex
	}
	if cues == nil {
		var err error
		if cues, err = l.fetch(r, size, mkvCues); err != nil {
			return nil, err
		}
	}
	keys := l.cueTimes(cues)
	if len(keys) > keyframesMax {
		return nil, errNoKeyframeIndex
	}
	return keys, nil
}

func mkvReadLayout(head []byte) (l mkvLayout, cues []byte) {
	l.seek = make(map[uint64]int64)
	_, ebml, n, ok := mkvHeader(head)
	if !ok || ebml > uint64(len(head)-n) {
		return l, nil
	}
	at := n + int(ebml) // #nosec G115 -- bounded by len(head) above
	id, _, n, ok := mkvHeader(head[at:])
	if !ok || id != mkvSegment {
		return l, nil
	}
	l.base = int64(at + n)
	mkvEach(head[at+n:], func(e mkvElement) bool {
		if e.id == mkvCluster {
			return false
		}
		if uint64(len(e.data)) == e.size {
			if l.take(e); e.id == mkvCues {
				cues = e.data
			}
		}
		return true
	})
	return l, cues
}

// fetch reads one element through its seek entry.
func (l *mkvLayout) fetch(r io.ReaderAt, size int64, id uint64) ([]byte, error) {
	pos, ok := l.seek[id]
	if !ok || pos > size {
		return nil, errNoKeyframeIndex
	}
	at := l.base + pos
	h, err := readRange(r, at, min(12, size-at), size)
	if err != nil {
		return nil, err
	}
	got, length, n, ok := mkvHeader(h)
	if !ok || got != id || length > keyframeIndexMax {
		return nil, errNoKeyframeIndex
	}
	return readRange(r, at+int64(n), int64(length), size) // #nosec G115 -- length checked above
}

func (l *mkvLayout) cueTimes(cues []byte) []float64 {
	var out []float64
	mkvEach(cues, func(p mkvElement) bool {
		var ticks uint64
		video := false
		mkvEach(p.data, func(f mkvElement) bool {
			switch f.id {
			case mkvCueTime:
				ticks = mkvUint(f.data)
			case mkvCuePositions:
				mkvEach(f.data, func(t mkvElement) bool {
					video = video || (t.id == mkvCueTrack && mkvUint(t.data) == l.video)
					return true
				})
			}
			return true
		})
		if p.id == mkvCuePoint && video {
			out = append(out, float64(ticks)*float64(l.scale)/1e9)
		}
		return len(out) <= keyframesMax
	})
	return out
}
