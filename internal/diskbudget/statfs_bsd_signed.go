//go:build freebsd || dragonfly

package diskbudget

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// statfsAvailableBlocks reports the unit and the blocks available to
// unprivileged users on FreeBSD and DragonFly, where Bavail is a SIGNED
// int64: a negative count (more reserved than free) is ErrMeasure, never a
// saturated positive figure. There is no Frsize; Bsize is uint64 on FreeBSD
// and int64 on DragonFly and is widened to uint64 before validation, so a
// negative int64 arrives as a value beyond int64 and is refused.
func statfsAvailableBlocks(root string) (unit, blocks int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	unit, blocks, err = availableFromSignedStatfs(st)
	if err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	return unit, blocks, nil
}

// availableFromSignedStatfs is the adapter for signed-Bavail systems; it
// does no I/O so its conversions are testable on those targets.
func availableFromSignedStatfs(st unix.Statfs_t) (unit, blocks int64, err error) {
	unit, err = unitFromBsize(uint64(st.Bsize))
	if err != nil {
		return 0, 0, err
	}
	blocks, err = blocksFromSignedBavail(st.Bavail)
	if err != nil {
		return 0, 0, err
	}
	return unit, blocks, nil
}
