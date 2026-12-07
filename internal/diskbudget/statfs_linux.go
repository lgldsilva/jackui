//go:build linux

package diskbudget

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// statfsAvailableBlocks reports the unit and the blocks available to
// unprivileged users. Linux fills Frsize with the fundamental block size
// (the unit of every other count in the structure); Bsize is a legacy alias
// and is used only when Frsize is not reported. Frsize and Bsize are int32
// on 386/arm and int64 or uint32 elsewhere, so both are converted to int64
// explicitly; Bavail is unsigned on every Linux target.
func statfsAvailableBlocks(root string) (unit, blocks int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	unit, blocks, err = availableFromLinuxStatfs(st)
	if err != nil {
		return 0, 0, fmt.Errorf("statfs %q: %w", root, err)
	}
	return unit, blocks, nil
}

// availableFromLinuxStatfs is the adapter from the structure to (unit,
// blocks); it does no I/O so its conversions are testable on every target.
func availableFromLinuxStatfs(st unix.Statfs_t) (unit, blocks int64, err error) {
	frsize := int64(st.Frsize)
	if frsize <= 0 {
		frsize = int64(st.Bsize)
	}
	unit, err = unitFromBsize(uint64(frsize))
	if err != nil {
		return 0, 0, err
	}
	blocks, err = blocksFromUnsignedBavail(st.Bavail)
	if err != nil {
		return 0, 0, err
	}
	return unit, blocks, nil
}
