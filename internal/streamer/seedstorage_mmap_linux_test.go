package streamer

import (
	"os"
	"strings"
	"testing"
)

// Reading a relocated file must not map it: a page fault on a slow Drive mount
// holds a scheduler slot (P) of the Go runtime, unlike a read call, and two of
// them stop everything else on a node with GOMAXPROCS=2.
func TestRelocatedPack_FilesAreNotMapped(t *testing.T) {
	f := newEmptyFilesFixture(t)
	layout := f.driveLayout(t, nil, map[int]bool{0: true, 2: true})
	tor := f.addRelocated(t, layout)
	waitComplete(tor)
	if tor.BytesMissing() != 0 {
		t.Fatalf("missing %d bytes: nothing was read", tor.BytesMissing())
	}
	maps, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		t.Skip(err)
	}
	for _, i := range []int{1, 3} {
		if strings.Contains(string(maps), layout[i]) {
			t.Errorf("%s is memory-mapped", layout[i])
		}
	}
}
