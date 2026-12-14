package watchfolder

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// A transient owner lookup while resolving a local destination is
// infrastructure (the file waits), not destination_invalid.
func TestLocalResolveWithOwnerHiccupWaits(t *testing.T) {
	ownerDown := false
	e := newEnv(t, func(c *Config) {
		c.Resolve = func(int, string, string) (string, string, error) {
			if ownerDown {
				return "", "", errBoom
			}
			return "/media", "", nil
		}
	})
	inner := e.w.cfg.Owner
	calls := 0
	e.w.cfg.Owner = func(ctx context.Context) (int, error) {
		calls++
		if ownerDown && calls > 1 {
			return 0, errBoom
		}
		return inner(ctx)
	}
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.w.Scan(context.Background()) // observe
	ownerDown, calls = true, 0
	e.w.Scan(context.Background()) // claim; the per-item resolve hits the hiccup
	if e.exists("_failed/a.torrent") || len(e.processing()) != 1 {
		t.Fatal("an owner hiccup must leave the file in _processing")
	}
	ownerDown = false
	e.w.Scan(context.Background())
	if len(e.rows()) != 1 {
		t.Fatal("the next scan adds it")
	}
}

// A destination that could not be checked (the access policy did not answer)
// is infrastructure too, even while the owner itself still reads fine.
func TestLocalResolveUnknownDestinationWaits(t *testing.T) {
	policyDown := false
	e := newEnv(t, func(c *Config) {
		c.Resolve = func(int, string, string) (string, string, error) {
			if policyDown {
				return "", "", fmt.Errorf("%w: %w", ErrDestinationUnknown, errBoom)
			}
			return "/media", "", nil
		}
	})
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.w.Scan(context.Background()) // observe
	policyDown = true
	e.w.Scan(context.Background()) // claim; the per-item resolve gets no answer
	if e.exists("_failed/a.torrent") || len(e.processing()) != 1 {
		t.Fatal("an unanswered destination check must leave the file in _processing")
	}
	policyDown = false
	e.w.Scan(context.Background())
	if len(e.rows()) != 1 {
		t.Fatal("the next scan adds it")
	}
}

// Past the visit cap, files keep their earlier sightings, so a file seen in
// alternate scans still becomes stable.
func TestSightingsSurviveTruncatedWalks(t *testing.T) {
	e := newEnv(t)
	e.w.stable = map[string]fileSig{"homelab/old.torrent": {size: 1}}
	wk := &walker{seen: map[string]fileSig{}, visits: maxVisitsPerScan}
	e.w.carryOver(wk)
	if _, ok := wk.seen["homelab/old.torrent"]; !ok {
		t.Fatal("an unvisited sighting must carry over when the walk was cut")
	}
	wk = &walker{seen: map[string]fileSig{}}
	e.w.carryOver(wk)
	if len(wk.seen) != 0 {
		t.Fatal("a full walk forgets files that are gone")
	}
}

func TestDuplicateMessageDoesNotClaimTheAlias(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.settle()
	e.drop("homelab/b.torrent", doc)
	e.settle()
	if b := e.lastNotice().body; !strings.Contains(b, "already in Downloads") {
		t.Fatalf("got %q", b)
	}
}
