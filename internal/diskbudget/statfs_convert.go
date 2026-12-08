package diskbudget

import (
	"fmt"
	"math"
)

// The conversions from the statfs structure to (unit, blocks) are split by
// the SIGNEDNESS of the field, because the structure's types differ per
// platform: a signed Bavail that is negative means the kernel reports more
// reserved than free and must close admission, while an unsigned Bavail
// above MaxInt64 is merely a count with no int64 representation. Mixing the
// two is how -1 once became MaxInt64.

// unitFromBsize converts a block unit received as an unsigned 64-bit value
// (every platform's Bsize/Frsize is widened to uint64 by the adapter): zero
// or beyond int64 is ErrMeasure.
func unitFromBsize(u uint64) (int64, error) {
	if u == 0 || u > math.MaxInt64 {
		return 0, fmt.Errorf("%w: a block unit of %d", ErrMeasure, u)
	}
	return int64(u), nil
}

// blocksFromSignedBavail converts a SIGNED Bavail. A negative count is
// ErrMeasure, never saturation.
func blocksFromSignedBavail(b int64) (int64, error) {
	if b < 0 {
		return 0, fmt.Errorf("%w: %d available blocks", ErrMeasure, b)
	}
	return b, nil
}

// blocksFromUnsignedBavail converts an UNSIGNED Bavail: a count above
// MaxInt64 has no int64 representation and saturates (no real volume has
// that many blocks, and the byte product saturates anyway).
func blocksFromUnsignedBavail(b uint64) (int64, error) {
	if b > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(b), nil
}
