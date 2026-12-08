package streamer

import (
	"context"
	"testing"
)

// A health probe or an art lookup writes a row with no torrent metadata. Get
// and GetBatch must report those hashes as a cache miss: callers that see a
// hit stop resolving, so a fileless hit left the download picker with no file
// list (and the Drive destination unusable) for every probed search result.
func TestMetadataCache_FilelessRowsAreAMiss(t *testing.T) {
	ctx := context.Background()
	c := newTestCache(t)
	const probed, drawn, real = "aaaa000000", "bbbb000000", "cccc000000"

	if err := c.SetHealth(ctx, probed, 68, 77); err != nil {
		t.Fatalf("SetHealth: %v", err)
	}
	if err := c.SetArt(ctx, drawn, &CachedArt{Source: "frame", Path: ".art/x.jpg"}); err != nil {
		t.Fatalf("SetArt: %v", err)
	}
	info := &TorrentInfo{InfoHash: real, Name: "debian.iso", TotalSize: 10,
		Files: []FileInfo{{Index: 0, Path: "debian.iso", Size: 10}}}
	if err := c.Set(ctx, info); err != nil {
		t.Fatalf("Set: %v", err)
	}

	for _, h := range []string{probed, drawn} {
		if got := c.Get(ctx, h); got != nil {
			t.Errorf("Get(%s) = %+v, want nil for a row without metadata", h, got)
		}
	}
	if got := c.Get(ctx, real); got == nil || len(got.Files) != 1 {
		t.Fatalf("Get(real) = %+v, want the cached file", got)
	}

	batch := c.GetBatch(ctx, []string{probed, drawn, real})
	if len(batch) != 1 || batch[real] == nil {
		t.Fatalf("GetBatch = %v, want only %s", batch, real)
	}
	// The health data itself is still there for the cards.
	if h := c.GetHealth(ctx, probed); h == nil || h.Seeders != 68 {
		t.Fatalf("GetHealth = %+v, want the probe result", h)
	}
}
