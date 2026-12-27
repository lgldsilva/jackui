package seedgoal

import (
	"encoding/binary"
	"errors"
	"maps"
	"math"
	"slices"
)

type progress map[int]int64

func sum(a, b int64) int64 { return a + min(b, math.MaxInt64-a) }
func (p progress) add(i int, n, size int64) {
	if size > 0 {
		n = min(n, size)
	}
	if i != -1 && n > p[i] {
		p[i] = n
	}
}

func (p progress) unique() int64 {
	var n int64
	for i, v := range p {
		if i >= 0 {
			n = sum(n, v)
		}
	}
	return max(n, p[-2])
}

func (p progress) pack() []byte {
	b := make([]byte, 1, 1+12*len(p))
	b[0] = 1
	for _, i := range slices.Sorted(maps.Keys(p)) {
		b = binary.BigEndian.AppendUint32(b, uint32(i))
		b = binary.BigEndian.AppendUint64(b, uint64(p[i]))
	}
	return b
}

func decode(b []byte) (progress, error) {
	bad := errors.New("invalid seed progress")
	if len(b)%12 != 1 || b[0] != 1 {
		return nil, bad
	}
	p := make(progress, len(b)/12)
	prev := -3
	for b = b[1:]; len(b) > 0; b = b[12:] {
		i := int(int32(binary.BigEndian.Uint32(b)))
		n := int64(binary.BigEndian.Uint64(b[4:]))
		if i <= prev || i == -1 || n <= 0 {
			return nil, bad
		}
		p[i] = n
		prev = i
	}
	return p, nil
}

func (g *goal) observeBytes(i int, n, size int64) {
	old := g.Progress[i]
	g.Progress.add(i, n, size)
	if old != g.Progress[i] {
		g.packed = nil
	}
}

func (g *goal) blob() []byte {
	if g.packed == nil {
		g.packed = g.Progress.pack()
	}
	return g.packed
}
