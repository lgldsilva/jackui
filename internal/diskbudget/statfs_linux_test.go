//go:build linux

package diskbudget

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// Compile-time: Frsize and Bsize are int32 on linux/386 and linux/arm, int64
// or uint32 elsewhere; the adapter converts both explicitly.
var (
	_ = int64(unix.Statfs_t{}.Frsize)
	_ = int64(unix.Statfs_t{}.Bsize)
	_ = uint64(unix.Statfs_t{}.Bavail)
)

func TestLinuxStatfsAdapterPrefersFrsize(t *testing.T) {
	cases := []struct {
		name              string
		frsize, bsize     int64
		bavail            uint64
		wantUnit, wantBlk int64
		wantErr           error
	}{
		{"frsize", 4096, 512, 10, 4096, 10, nil},
		{"frsize missing falls back to bsize", 0, 1024, 10, 1024, 10, nil},
		{"both missing", 0, 0, 10, 0, 0, ErrMeasure},
		{"bavail above MaxInt64 saturates", 4096, 512, uint64(1) << 63, 4096, int64(1<<63 - 1), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var st unix.Statfs_t
			setField(&st.Frsize, tc.frsize) // the field's own type on this target
			setField(&st.Bsize, tc.bsize)
			st.Bavail = tc.bavail
			unit, blocks, err := availableFromLinuxStatfs(st)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("adapter error = %v, want %v", err, tc.wantErr)
			}
			if unit != tc.wantUnit || blocks != tc.wantBlk {
				t.Fatalf("adapter = (%d, %d), want (%d, %d)", unit, blocks, tc.wantUnit, tc.wantBlk)
			}
		})
	}
}

// setField stores a test value in a field whose integer type differs per
// Linux target (int32 on 386/arm, uint32 on s390x, int64 elsewhere).
type linuxStatfsInt interface{ ~int32 | ~uint32 | ~int64 }

func setField[T linuxStatfsInt](dst *T, v int64) { *dst = T(v) }
