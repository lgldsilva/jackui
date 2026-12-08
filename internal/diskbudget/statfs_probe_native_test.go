//go:build linux || darwin || freebsd || dragonfly

package diskbudget

import (
	"context"
	"errors"
	"os"
	"testing"
)

// Where a probe exists it measures a readable directory, admits, and never
// writes under the root; a missing root is ErrMeasure, never "zero".
func TestStatfsProbeMeasuresATempDirWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	probe := StatfsProbe(dir)
	avail, err := probe(context.Background())
	if err != nil {
		t.Fatalf("StatfsProbe: %v", err)
	}
	if avail <= 0 {
		t.Fatalf("available = %d, want > 0 on a readable temporary directory", avail)
	}
	c, err := New(Config{Domain: dir, Probe: probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mustReserve(t, c, "ns", 1).Release()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("the probe wrote %v under the directory", entries)
	}
	if _, err := StatfsProbe(dir + "/does-not-exist")(context.Background()); !errors.Is(err, ErrMeasure) {
		t.Fatalf("StatfsProbe on a missing path error = %v, want ErrMeasure", err)
	}
}
