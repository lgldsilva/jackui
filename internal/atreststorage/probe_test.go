package atreststorage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

const probeUnits = 3

var probeScopeKey = bytes.Repeat([]byte{7}, atrest.KeySize)

// writeProbeContainer lays out a container for a plaintext of probeUnits
// units: a valid header, then a non-zero nonce at every unit in sealed. The
// other units stay sparse holes, which is what a never-written piece looks
// like on disk.
func writeProbeContainer(t *testing.T, path string, size int64, sealed ...int64) {
	t.Helper()
	hdr, err := atrest.NewHeader(size, 0)
	if err != nil {
		t.Fatal(err)
	}
	fileKey, err := atrest.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := atrest.MarshalHeader(hdr, probeScopeKey, fileKey)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	for _, idx := range sealed {
		nonce := bytes.Repeat([]byte{0xa5}, atrest.NonceSize)
		if _, err := f.WriteAt(nonce, atrest.UnitOffset(idx, hdr.UnitSize)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(atrest.CiphertextSize(size, hdr.UnitSize)); err != nil {
		t.Fatal(err)
	}
}

func TestProbeSegmentSamplesOnlyTheEndUnitsOfTheRange(t *testing.T) {
	const size = probeUnits * atrest.UnitSize
	path := filepath.Join(t.TempDir(), "f")
	writeProbeContainer(t, path, size, 0, 2) // the middle unit is a hole
	cases := []struct {
		name        string
		off, length int64
		want        bool
	}{
		{"whole file: both ends sealed", 0, size, true},
		{"first unit only", 0, atrest.UnitSize, true},
		{"last unit only", 2 * atrest.UnitSize, atrest.UnitSize, true},
		{"range ending in the hole", 0, 2 * atrest.UnitSize, false},
		{"range starting in the hole", atrest.UnitSize, 2 * atrest.UnitSize, false},
		{"range inside the hole", atrest.UnitSize, atrest.UnitSize, false},
		{"last byte of a unit stays in that unit", atrest.UnitSize - 1, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := probeSegment("", path, size, probeScopeKey, tc.off, tc.length); got != tc.want {
				t.Fatalf("probeSegment(off=%d, len=%d) = %v, want %v", tc.off, tc.length, got, tc.want)
			}
		})
	}
}

// An empty range has no unit to sample: a valid container of the right size
// and scope is enough, even when nothing was ever written to it.
func TestProbeSegmentOfAnEmptyRangeNeedsOnlyAValidHeader(t *testing.T) {
	const size = probeUnits * atrest.UnitSize
	path := filepath.Join(t.TempDir(), "f")
	writeProbeContainer(t, path, size) // no sealed unit at all
	for _, length := range []int64{0, -1} {
		if !probeSegment("", path, size, probeScopeKey, 0, length) {
			t.Fatalf("length %d over a valid header read as absent", length)
		}
	}
	if probeSegment("", path, size, probeScopeKey, 0, atrest.UnitSize) {
		t.Fatal("an unwritten unit read as present")
	}
}

func TestProbeSegmentRejectsAContainerThatIsNotThisFile(t *testing.T) {
	const size = probeUnits * atrest.UnitSize
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	writeProbeContainer(t, path, size, 0, 1, 2)
	if !probeSegment("", path, size, probeScopeKey, 0, size) {
		t.Fatal("control: a complete container must read as present")
	}
	if probeSegment("", path, size+1, probeScopeKey, 0, size) {
		t.Fatal("a container of another plaintext size read as present")
	}
	if probeSegment("", path, size, bytes.Repeat([]byte{8}, atrest.KeySize), 0, size) {
		t.Fatal("a container of another scope read as present")
	}
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	if probeSegment("", short, size, probeScopeKey, 0, size) {
		t.Fatal("a file shorter than a header read as present")
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, bytes.Repeat([]byte("x"), atrest.HeaderSize*2), 0o600); err != nil {
		t.Fatal(err)
	}
	if probeSegment("", plain, size, probeScopeKey, 0, size) {
		t.Fatal("a plaintext file read as present")
	}
	if probeSegment("", filepath.Join(dir, "missing"), size, probeScopeKey, 0, size) {
		t.Fatal("a missing file read as present")
	}
}

func TestProbeSegmentTreatsATruncatedGridAsAbsent(t *testing.T) {
	const size = probeUnits * atrest.UnitSize
	path := filepath.Join(t.TempDir(), "f")
	writeProbeContainer(t, path, size, 0, 2)
	if err := os.Truncate(path, atrest.HeaderSize); err != nil { // header only
		t.Fatal(err)
	}
	if probeSegment("", path, size, probeScopeKey, 0, atrest.UnitSize) {
		t.Fatal("a unit past the end of the file read as present")
	}
}

// With a base directory, a symlinked parent component is refused even though
// the final path component is a regular container.
func TestProbeSegmentRefusesASymlinkedParent(t *testing.T) {
	const size = probeUnits * atrest.UnitSize
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	writeProbeContainer(t, filepath.Join(real, "f"), size, 0, 1, 2)
	if err := os.Symlink(real, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	viaLink := filepath.Join(base, "link", "f")
	if !probeSegment("", viaLink, size, probeScopeKey, 0, size) {
		t.Fatal("control: without a base the path resolves and reads as present")
	}
	if probeSegment(base, viaLink, size, probeScopeKey, 0, size) {
		t.Fatal("a path through a symlinked directory read as present")
	}
	if !probeSegment(base, filepath.Join(real, "f"), size, probeScopeKey, 0, size) {
		t.Fatal("the real path under the same base must read as present")
	}
}
