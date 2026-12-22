package downloads

import (
	"context"
	"strings"
	"testing"
)

// Which rows of other users keep a deleted row's torrent loaded.
func TestTorrentNeeded(t *testing.T) {
	const active, seeds = false, true
	for name, tc := range map[string]struct {
		set           string // column values of the other row
		completedSeed bool
		want          bool
	}{
		"queued":                 {"status = 'queued'", active, true},
		"downloading":            {"status = 'downloading'", active, true},
		"moving":                 {"status = 'moving'", active, true},
		"paused":                 {"status = 'paused'", seeds, false},
		"failed":                 {"status = 'failed'", seeds, false},
		"archived":               {"status = 'downloading', archived_at = now()", seeds, false},
		"finished":               {"status = 'completed'", active, false},
		"finished, seeding":      {"status = 'completed'", seeds, true},
		"finished, seed stopped": {"status = 'completed', seed_stopped_at = now()", seeds, false},
		"seed from Drive":        {"status = 'completed', keep_seeding = true", active, true},
		"Drive seed, stopped":    {"status = 'completed', keep_seeding = true, seed_stopped_at = now()", active, false},
		"Drive seed, archived":   {"status = 'completed', keep_seeding = true, archived_at = now()", active, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := newTestStore(t)
			other, err := s.Create(ctx, Download{UserID: 2, InfoHash: testHashHex, FileIndex: 0, Name: "Pack", Magnet: "magnet:?xt=urn:btih:" + testHashHex})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET `+tc.set+` WHERE id = ?`, other.ID); err != nil {
				t.Fatal(err)
			}
			got, err := s.TorrentNeeded(ctx, strings.ToUpper(testHashHex), other.ID+1, tc.completedSeed)
			if err != nil || got != tc.want {
				t.Errorf("TorrentNeeded = %v, %v; want %v", got, err, tc.want)
			}
			if self, err := s.TorrentNeeded(ctx, testHashHex, other.ID, seeds); err != nil || self {
				t.Errorf("the excepted row counted: %v, %v", self, err)
			}
		})
	}
}
