package transcode

import (
	"encoding/binary"
	"io"
)

// mp4Each walks the child boxes until visit says stop or one is malformed.
func mp4Each(b []byte, visit func(kind, data []byte) bool) {
	for len(b) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		if size == 1 && len(b) >= 16 {
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < head || size > uint64(len(b)) {
			return
		}
		if !visit(b[4:8], b[head:size]) {
			return
		}
		b = b[size:]
	}
}

func mp4Find(b []byte, path ...string) []byte {
	for _, name := range path {
		var next []byte
		mp4Each(b, func(kind, data []byte) bool {
			if string(kind) == name {
				next = data
			}
			return string(kind) != name
		})
		if next == nil {
			return nil
		}
		b = next
	}
	return b
}

// mp4Table returns the entries of a full box holding a counted table.
func mp4Table(b []byte, width int) []byte {
	if len(b) < 8 {
		return nil
	}
	n := uint64(binary.BigEndian.Uint32(b[4:])) * uint64(width)
	if n > uint64(len(b)-8) {
		return nil
	}
	return b[8 : 8+n]
}

func mp4Keyframes(r io.ReaderAt, size int64) ([]float64, error) {
	moov, err := mp4Moov(r, size)
	if err != nil {
		return nil, err
	}
	movieScale := mp4Timescale(mp4Find(moov, "mvhd"))
	var video []byte
	mp4Each(moov, func(kind, data []byte) bool {
		if string(kind) == "trak" {
			if h := mp4Find(data, "mdia", "hdlr"); len(h) >= 12 && string(h[8:12]) == "vide" {
				video = data
			}
		}
		return video == nil
	})
	if out := mp4TrackKeyframes(video, movieScale); out != nil {
		return out, nil
	}
	return nil, errNoKeyframeIndex
}

func mp4Moov(r io.ReaderAt, size int64) ([]byte, error) {
	at := int64(0)
	for range 64 {
		h, err := readRange(r, at, min(16, size-at), size)
		if err != nil {
			return nil, err
		}
		if len(h) < 8 {
			break
		}
		n, head := uint64(binary.BigEndian.Uint32(h)), int64(8)
		if n == 1 && len(h) == 16 {
			n, head = binary.BigEndian.Uint64(h[8:]), 16
		}
		if n < uint64(head) || n > uint64(size-at) { // #nosec G115 -- both positive
			break
		}
		if string(h[4:8]) == "moov" {
			return readRange(r, at+head, int64(n)-head, size) // #nosec G115 -- n <= size
		}
		at += int64(n) // #nosec G115 -- n <= size
	}
	return nil, errNoKeyframeIndex
}

// mp4Timescale reads mvhd and mdhd, which share their first fields.
func mp4Timescale(b []byte) float64 {
	at := 12
	if len(b) > 0 && b[0] == 1 {
		at = 20
	}
	if len(b) < at+4 {
		return 0
	}
	return float64(binary.BigEndian.Uint32(b[at:]))
}

func mp4TrackKeyframes(trak []byte, movieScale float64) []float64 {
	scale := mp4Timescale(mp4Find(trak, "mdia", "mdhd"))
	stbl := mp4Find(trak, "mdia", "minf", "stbl")
	keys := mp4Table(mp4Find(stbl, "stss"), 4)
	decode := mp4Runs{table: mp4Table(mp4Find(stbl, "stts"), 8)}
	shift := mp4Runs{table: mp4Table(mp4Find(stbl, "ctts"), 8)}
	offset, ok := mp4EditOffset(mp4Find(trak, "edts", "elst"), scale, movieScale)
	if scale == 0 || len(keys) == 0 || len(keys)/4 > keyframesMax || !ok {
		return nil
	}
	out := make([]float64, 0, len(keys)/4)
	for ; len(keys) > 0; keys = keys[4:] {
		sample := uint64(binary.BigEndian.Uint32(keys))
		if sample == 0 || !decode.seek(sample-1) {
			return nil
		}
		// #nosec G115 -- 32-bit fields; composition offsets may be negative
		at := float64(decode.sum + (sample-1-decode.first)*uint64(decode.value))
		if len(shift.table) > 0 || shift.count > 0 {
			if !shift.seek(sample - 1) {
				return nil
			}
			at += float64(int32(shift.value)) // #nosec G115 -- signed in version 1, small in version 0
		}
		out = append(out, at/scale+offset)
	}
	return out
}

// mp4Runs walks a (count, value) table forward, so all keyframes cost one pass.
type mp4Runs struct {
	table        []byte
	first, count uint64 // samples covered by the current run
	sum          uint64 // count*value of the runs before it
	value        uint32
}

func (r *mp4Runs) seek(sample uint64) bool {
	for sample >= r.first+r.count {
		if len(r.table) == 0 {
			return false
		}
		r.first += r.count
		r.sum += r.count * uint64(r.value)
		r.count = uint64(binary.BigEndian.Uint32(r.table))
		r.value = binary.BigEndian.Uint32(r.table[4:])
		r.table = r.table[8:]
	}
	return sample >= r.first
}

// mp4EditOffset is what the edit list adds to the presentation times. Only the
// common shape is understood: optional empty edits, then one plain edit.
func mp4EditOffset(elst []byte, scale, movieScale float64) (float64, bool) {
	if elst == nil {
		return 0, true
	}
	wide := len(elst) > 0 && elst[0] == 1
	width := 12
	if wide {
		width = 20
	}
	t := mp4Table(elst, width)
	offset := 0.0
	for ; len(t) > 0; t = t[width:] {
		duration, media := uint64(binary.BigEndian.Uint32(t)), int64(int32(binary.BigEndian.Uint32(t[4:]))) // #nosec G115 -- signed field
		if wide {
			duration, media = binary.BigEndian.Uint64(t), int64(binary.BigEndian.Uint64(t[8:])) // #nosec G115 -- signed field
		}
		if media >= 0 {
			return offset - float64(media)/scale, len(t) == width && scale > 0
		}
		if movieScale == 0 {
			return 0, false
		}
		offset += float64(duration) / movieScale
	}
	return 0, false
}
