//go:build darwin

package diskbudget

import (
	"errors"
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

// Compile-time: on macOS Bavail is UNSIGNED (no Frsize either).
var _ uint64 = unix.Statfs_t{}.Bavail

func TestUnsignedStatfsAdapter(t *testing.T) {
	unit, blocks, err := availableFromUnsignedStatfs(unix.Statfs_t{Bsize: 4096, Bavail: 10})
	if err != nil || unit != 4096 || blocks != 10 {
		t.Fatalf("adapter = (%d, %d, %v), want (4096, 10, nil)", unit, blocks, err)
	}
	if _, blocks, err := availableFromUnsignedStatfs(unix.Statfs_t{Bsize: 4096, Bavail: uint64(math.MaxInt64) + 1}); err != nil || blocks != math.MaxInt64 {
		t.Fatalf("adapter above MaxInt64 = (%d, %v), want (MaxInt64, nil): an unsigned count saturates", blocks, err)
	}
	if _, _, err := availableFromUnsignedStatfs(unix.Statfs_t{Bsize: 0, Bavail: 10}); !errors.Is(err, ErrMeasure) {
		t.Fatalf("adapter with Bsize 0 error = %v, want ErrMeasure", err)
	}
}
