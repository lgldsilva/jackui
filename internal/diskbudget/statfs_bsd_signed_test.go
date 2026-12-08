//go:build freebsd || dragonfly

package diskbudget

import (
	"errors"
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

// Compile-time: on these systems Bavail is SIGNED, which is why the adapter
// must never treat it as an unsigned count that saturates.
var _ int64 = unix.Statfs_t{}.Bavail

// The adapter's own path (Statfs_t in, bytes out): a negative Bavail is
// ErrMeasure — never MaxInt64 — and nothing is charged for it.
func TestSignedStatfsAdapterFailsClosedOnNegativeBavail(t *testing.T) {
	for _, bavail := range []int64{-1, -4096, math.MinInt64} {
		unit, blocks, err := availableFromSignedStatfs(unix.Statfs_t{Bsize: 4096, Bavail: bavail})
		if !errors.Is(err, ErrMeasure) || unit != 0 || blocks != 0 {
			t.Fatalf("adapter with Bavail %d = (%d, %d, %v), want (0, 0, ErrMeasure)", bavail, unit, blocks, err)
		}
	}
	unit, blocks, err := availableFromSignedStatfs(unix.Statfs_t{Bsize: 4096, Bavail: 10})
	if err != nil || unit != 4096 || blocks != 10 {
		t.Fatalf("adapter with Bavail 10 = (%d, %d, %v), want (4096, 10, nil)", unit, blocks, err)
	}
	if _, _, err := availableFromSignedStatfs(unix.Statfs_t{Bsize: 0, Bavail: 10}); !errors.Is(err, ErrMeasure) {
		t.Fatalf("adapter with Bsize 0 error = %v, want ErrMeasure", err)
	}
}
