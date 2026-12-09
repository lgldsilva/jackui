package atrest

// unitState buffers the plaintext of one unit that is not fully written yet.
// have tracks which byte spans are real, so "complete" is exact: a unit is
// sealed only when every byte of its plaintext has been written. Without this,
// a padded buffer would mark unwritten regions as zeros and a piece could be
// reported complete before its data arrived.
type unitState struct {
	buf  []byte
	have []span
}

// span is a half-open byte range [a,b).
type span struct{ a, b int64 }

// writeAt copies p into the unit at off and records the range. Ranges are kept
// sorted and merged, so a sequence of chunks arrives at a handful of spans.
func (u *unitState) writeAt(p []byte, off int64) {
	copy(u.buf[off:], p)
	u.addSpan(span{off, off + int64(len(p))})
}

// addSpan inserts and merges one range.
func (u *unitState) addSpan(s span) {
	if s.a >= s.b {
		return
	}
	out := u.have[:0]
	placed := false
	for _, cur := range u.have {
		switch {
		case s.b < cur.a:
			if !placed {
				out = append(out, s)
				placed = true
			}
			out = append(out, cur)
		case s.a > cur.b:
			out = append(out, cur)
		default:
			if cur.a < s.a {
				s.a = cur.a
			}
			if cur.b > s.b {
				s.b = cur.b
			}
		}
	}
	if !placed {
		out = append(out, s)
	}
	u.have = out
}

// complete reports whether every byte in [0,n) has been written.
func (u *unitState) complete(n int64) bool {
	if n <= 0 {
		return true
	}
	if len(u.have) != 1 {
		return false
	}
	return u.have[0].a == 0 && u.have[0].b >= n
}
