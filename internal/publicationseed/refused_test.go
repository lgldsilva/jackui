package publicationseed

import (
	"context"
	"testing"
)

// A seed its tracker refuses keeps running, says why on ONE file of the pack
// (one write, not one per file) and is healthy again once accepted.
func TestTickReportsATrackerRefusal(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	sd.relocated[hashOf(t)] = true
	refusals := func() (n int) {
		in.links = withErrors(in.links, in.errsSnapshot())
		r.Tick(context.Background())
		r.wg.Wait()
		for _, reason := range in.errsSnapshot() {
			if reason == errTrackerRefused.Error() {
				n++
			} else if reason != "" {
				t.Errorf("unexpected reason %q", reason)
			}
		}
		return n
	}
	sd.refused = true
	for range 2 {
		if n := refusals(); n != 1 {
			t.Fatalf("%d files carry the refusal, want 1", n)
		}
	}
	if sd.dropSeed != 0 || len(dl.deleted) != 0 || len(in.unlinks) != 0 || len(in.forgets) != 0 {
		t.Error("a refused seed must keep its rows, links and torrent")
	}
	sd.refused = false
	if n := refusals(); n != 0 {
		t.Errorf("%d files still carry the refusal", n)
	}
}

func withErrors(links []Link, errs map[string]string) []Link {
	for i := range links {
		links[i].SeedError = errs[links[i].IntentID]
	}
	return links
}
