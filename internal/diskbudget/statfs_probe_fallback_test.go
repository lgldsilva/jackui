//go:build !linux && !darwin && !freebsd && !dragonfly

package diskbudget

import (
	"context"
	"errors"
	"os"
	"testing"
)

// On a platform deliberately without a probe the probe fails closed: the
// coordinator refuses every reservation with ErrMeasure and charges nothing.
func TestStatfsProbeFailsClosedWithoutAProbe(t *testing.T) {
	dir := t.TempDir()
	probe := StatfsProbe(dir)
	if avail, err := probe(context.Background()); !errors.Is(err, ErrMeasure) || avail != 0 {
		t.Fatalf("probe on a platform without statfs = (%d, %v), want (0, ErrMeasure)", avail, err)
	}
	c, err := New(Config{Domain: dir, Probe: probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r, err := c.Reserve(context.Background(), "ns", 1)
	if !errors.Is(err, ErrMeasure) || r != nil {
		t.Fatalf("Reserve = (%v, %v), want (nil, ErrMeasure)", r, err)
	}
	if c.InFlight() != 0 {
		t.Fatalf("a refused reservation charged %d bytes", c.InFlight())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the probe touched the directory: %v %v", entries, err)
	}
}
