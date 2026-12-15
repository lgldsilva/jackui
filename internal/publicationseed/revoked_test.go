package publicationseed

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func linkedSeed(t *testing.T) (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	t.Helper()
	r, in, dl, sd := newFakes()
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash,
		FilePath: filepath.Join(driveCopy(t, 5), "movie.mkv"), FileSize: 5}
	sd.pinned[hashOf(t)] = true
	sd.relocated[hashOf(t)] = true
	in.links = []Link{{IntentID: "pub-1", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", Requested: true, DownloadID: 10}}
	in.orphans = []downloads.Download{{ID: 10, UserID: 5, InfoHash: testHash, KeepSeeding: true}}
	return r, in, dl, sd
}

func requireSeedKept(t *testing.T, in *fakeIntents, dl *fakeDownloads) {
	t.Helper()
	if len(dl.deleted) != 0 || len(in.forgets) != 0 || len(in.unlinks) != 0 {
		t.Fatalf("deleted=%v forgets=%v unlinks=%v, want the seed kept", dl.deleted, in.forgets, in.unlinks)
	}
}

// Losing the destination grant or the drive permission stops a running seed
// without removing anything; having it back resumes the seed.
func TestTickStopsASeedWhoseOwnerLostDrive(t *testing.T) {
	cases := map[string]func(*Reconciler, *fakeIntents, bool){
		"destination grant": func(_ *Reconciler, in *fakeIntents, revoked bool) { in.links[0].NoGrant = revoked },
		"drive permission": func(r *Reconciler, _ *fakeIntents, revoked bool) {
			r.Allowed = func(context.Context, int64) (bool, error) { return !revoked, nil }
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			r, in, dl, sd := linkedSeed(t)
			set(r, in, true)
			r.Tick(context.Background())
			sd.relocated[hashOf(t)] = false // the drop closed the handle
			r.Tick(context.Background())
			r.wg.Wait()
			if sd.dropSeed != 1 || sd.pinned[hashOf(t)] || len(sd.ensured) != 0 {
				t.Fatalf("dropSeed=%d pinned=%v ensured=%v, want one stop", sd.dropSeed, sd.pinned, sd.ensured)
			}
			if got := in.errs["pub-1"]; got != errNotAllowed.Error() {
				t.Fatalf("seed error = %q, want %q", got, errNotAllowed)
			}
			requireSeedKept(t, in, dl)

			set(r, in, false)
			in.links[0].SeedError = errNotAllowed.Error()
			in.orphans = nil
			r.Tick(context.Background())
			r.wg.Wait()
			if !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 || in.errs["pub-1"] != "" {
				t.Fatalf("pinned=%v ensured=%v err=%q, want the seed back", sd.pinned, sd.ensured, in.errs["pub-1"])
			}
		})
	}
}

// Something else (boot, a resume button) may bring a revoked seed back after
// it was parked: the next tick stops it again.
func TestTickStopsARevokedSeedAgainIfItComesBack(t *testing.T) {
	r, in, dl, sd := linkedSeed(t)
	in.links[0].NoGrant = true
	r.Tick(context.Background())
	sd.relocated[hashOf(t)], sd.pinned[hashOf(t)] = true, true
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.dropSeed != 2 {
		t.Fatalf("dropSeed = %d, want the revived seed stopped again", sd.dropSeed)
	}
	requireSeedKept(t, in, dl)
}

// "Could not ask" is not "no": a running seed goes on.
func TestTickKeepsASeedWhenThePolicyDoesNotAnswer(t *testing.T) {
	r, _, _, sd := linkedSeed(t)
	r.Allowed = func(context.Context, int64) (bool, error) { return false, errors.New("database away") }
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.dropSeed != 0 || !sd.pinned[hashOf(t)] {
		t.Fatalf("dropSeed=%d pinned=%v, want the seed untouched", sd.dropSeed, sd.pinned)
	}
}

// A request whose owner no longer holds the destination grant is never linked.
func TestTickRefusesToStartASeedWithoutTheGrant(t *testing.T) {
	r, in, dl, _ := newFakes()
	c := candidate(driveCopy(t, 5))
	c.NoGrant = true
	in.pending = []Candidate{c}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 0 || in.errs["pub-1"] != errNotAllowed.Error() {
		t.Fatalf("created=%v err=%q, want a refusal", dl.created, in.errs["pub-1"])
	}
}

// No answer is not a "yes" either: a revoked seed stays stopped.
func TestTickKeepsARevokedSeedStoppedWhenThePolicyDoesNotAnswer(t *testing.T) {
	r, _, _, sd := linkedSeed(t)
	r.Allowed = func(context.Context, int64) (bool, error) { return false, nil }
	r.Tick(context.Background())
	sd.relocated[hashOf(t)] = false
	r.Allowed = func(context.Context, int64) (bool, error) { return false, errors.New("database away") }
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.pinned[hashOf(t)] || len(sd.ensured) != 0 {
		t.Fatalf("pinned=%v ensured=%v, want the seed still stopped", sd.pinned, sd.ensured)
	}
}

// Somebody playing the torrent of a revoked seed is not cut off every tick:
// only a torrent pinned as a seed again is stopped again.
func TestTickLeavesAPlayingTorrentOfARevokedSeedAlone(t *testing.T) {
	r, in, _, sd := linkedSeed(t)
	in.links[0].NoGrant = true
	r.Tick(context.Background())
	sd.relocated[hashOf(t)] = true // a stream opened it again, nothing pinned it
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.dropSeed != 1 {
		t.Fatalf("dropSeed = %d, want playback left alone", sd.dropSeed)
	}
}
