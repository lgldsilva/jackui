//go:build !linux && !darwin && !freebsd && !dragonfly

package diskbudget

import "fmt"

// statfsAvailableBlocks has no statfs on this platform. Fail closed: the
// probe returns ErrMeasure and the coordinator refuses every reservation.
func statfsAvailableBlocks(string) (unit, blocks int64, err error) {
	return 0, 0, fmt.Errorf("%w: statfs is not available on this platform", ErrMeasure)
}
