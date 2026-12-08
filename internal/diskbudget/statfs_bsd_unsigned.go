//go:build darwin

package diskbudget

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// statfsAvailableBlocks reports the unit and the blocks available to
// unprivileged users on macOS, where Bsize is uint32 and Bavail is UNSIGNED
// uint64 (there is no Frsize): a count above MaxInt64 saturates.
func statfsAvailableBlocks(root string) (unit, blocks int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	unit, blocks, err = availableFromUnsignedStatfs(st)
	if err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	return unit, blocks, nil
}

// availableFromUnsignedStatfs is the adapter for unsigned-Bavail systems; it
// does no I/O so its conversions are testable on those targets.
func availableFromUnsignedStatfs(st unix.Statfs_t) (unit, blocks int64, err error) {
	unit, err = unitFromBsize(uint64(st.Bsize))
	if err != nil {
		return 0, 0, err
	}
	blocks, err = blocksFromUnsignedBavail(st.Bavail)
	if err != nil {
		return 0, 0, err
	}
	return unit, blocks, nil
}
