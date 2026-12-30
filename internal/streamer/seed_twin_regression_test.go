package streamer

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
)

type twinRequest struct {
	hash              metainfo.Hash
	path, left, event string
}

func (f *twinFixture) restart(t *testing.T) {
	cfg := f.s.cfg
	f.s.Close()
	f.start(t, cfg)
	f.assertSeedComplete(t)
}

func (f *twinFixture) assertSeedComplete(t *testing.T) {
	t.Helper()
	seed, _ := f.s.client.Torrent(f.old)
	if seed.BytesMissing() != 0 {
		t.Error("original seed lost pieces")
	}
	for i := range f.info.NumPieces() {
		c, err := f.s.dlPieceCompletion.Get(metainfo.PieceKey{InfoHash: f.old, Index: i})
		if err != nil || !c.Ok || !c.Complete {
			t.Errorf("S durable piece %d: %+v %v", i, c, err)
		}
	}
}

func TestTwinAnnouncesZeroLeftOnItsOwnURLAcrossRestart(t *testing.T) {
	f := newTwinFixture(t)
	f.again = f.reissue(t, func(i *metainfo.Info) { i.Source = f.info.Source }) // only private changed
	f.again.AnnounceList = [][]string{{f.announce + "/new"}}
	f.save(t)
	for run := 1; run <= 2; run++ {
		if run == 2 {
			f.restart(t)
		}
		f.mu.Lock()
		before := len(f.requests)
		f.mu.Unlock()
		f.sync(twinOwner)
		eventually(t, "started with new hash on its own URL", func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			started := false
			for _, r := range f.requests[before:] {
				if strings.HasSuffix(r.path, "/new") != (r.hash == f.again.HashInfoBytes()) {
					t.Fatal("wrong hash for tracker URL")
				}
				if r.hash != f.again.HashInfoBytes() {
					continue
				}
				if r.left != "0" {
					t.Fatalf("left = %q", r.left)
				}
				if r.event == "started" {
					started = true
				}
			}
			return started
		})
	}
}

func TestTwinRejectsKnownIncomplete(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	seed, _ := f.s.client.Torrent(f.old)
	if err := f.s.dlPieceCompletion.Set(metainfo.PieceKey{InfoHash: f.old, Index: 0}, g.Some(false)); err != nil {
		t.Fatal(err)
	}
	seed.Piece(0).UpdateCompletion()
	if p := seed.PieceState(0); !p.Ok || p.Complete {
		t.Fatalf("bad fixture: %+v", p)
	}
	f.sync(twinOwner)
	if got := f.s.ReplacementStatus(f.old, twinOwner); got != "incomplete" {
		t.Errorf("status %q", got)
	}
	if f.running() != nil || f.announces(f.again.HashInfoBytes()) != 0 {
		t.Error("opened over a known incomplete seed")
	}
	key := metainfo.PieceKey{InfoHash: f.old, Index: 0}
	for range 2 {
		f.sync(twinOwner)
		c, err := f.s.dlPieceCompletion.Get(key)
		if err != nil || !c.Ok || c.Complete || seed.PieceState(0).Complete || f.running() != nil {
			t.Fatalf("replacement changed S or opened early: %+v %v", c, err)
		}
	}
	if err := seed.Piece(0).VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if f.running() == nil || f.s.activeHandle(f.old) != seed {
		t.Fatal("N did not start on the next tick with the same S")
	}
}

func TestTwinMissingFileDoesNotPoisonSeed(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	p := f.layout[0]
	if err := os.Rename(p, p+".away"); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if f.running() != nil {
		t.Error("twin opened over missing file")
	}
	f.assertSeedComplete(t)
	if got := f.s.ReplacementStatus(f.old, twinOwner); got != "unavailable" {
		t.Errorf("status %q", got)
	}
	if err := os.Rename(p+".away", p); err != nil {
		t.Fatal(err)
	}
	if f.announces(f.again.HashInfoBytes()) != 0 {
		t.Error("announced with a missing file")
	}
	f.expirePackRetry()
	for i := range 2 {
		if i == 1 {
			f.restart(t)
		}
		f.sync(twinOwner)
		if tor := f.running(); tor == nil || tor.BytesMissing() != 0 {
			t.Error("did not recover automatically")
		}
		f.assertSeedComplete(t)
	}
}

func TestTwinSelectionWithdrawalStopsIt(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) { return func(i int) bool { return i != 0 }, nil })
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("partial selection still announced")
	}
	f.s.SetSeedSelection(nil)
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("selection restored but twin missing")
	}
}

func TestTwinFollowsControls(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if err := f.s.Pause(f.old); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if f.running() != nil {
		t.Error("opened while paused")
	}
	if err := f.s.Resume(f.old); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetPeerLimit(f.old, 7); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	tor := f.running()
	if tor == nil {
		t.Fatal("did not open")
	}
	check := func(want int) {
		t.Helper()
		if got := tor.SetMaxEstablishedConns(want); got != want {
			t.Errorf("connections %d want %d", got, want)
		}
	}
	check(7)
	f.s.PauseAll()
	check(0)
	f.sync(twinOwner)
	f.s.ResumeAll()
	check(7)
	if err := f.s.Pause(f.old); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := f.s.SetPeerLimit(f.old, 5); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Resume(f.old); err != nil {
		t.Fatal(err)
	}
	check(5)
	if err := f.s.SetPeerLimit(f.old, 8); err != nil {
		t.Fatal(err)
	}
	check(8)
}

func TestTwinRejectsTrackerEdits(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	for _, replace := range []bool{true, false} {
		if err := f.s.EditTrackers(f.again.HashInfoBytes(), [][]string{{f.announce + "/changed"}}, replace); !errors.Is(err, ErrTorrentNotActive) {
			t.Errorf("edit accepted: %v", err)
		}
	}
	if got := announcesOf(f.running()); len(got) != 1 || got[0] != f.announce {
		t.Error("trackers changed")
	}
}

func TestTwinSharesSeedsUploadBudget(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	// A small upload fits in the burst. Only the shared bucket can show the charge.
	f.s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) { return 0, 1, nil })
	up := f.s.activeEntry(f.old).limits.upTo
	mi := &metainfo.MetaInfo{InfoBytes: f.again.InfoBytes}
	fetch(t, f.s.client, mi, func(*Streamer) {}, func(*Streamer) {})
	if spent := float64(up.Burst()) - up.Tokens(); spent < 50 {
		t.Errorf("only %.1f of 100 bytes charged to the seed", spent)
	}
	f.s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) { return 0, 0, nil })
	before := up.Tokens()
	fetch(t, f.s.client, mi, func(*Streamer) {}, func(*Streamer) {})
	if up.Tokens() < before {
		t.Error("twin still charges the removed limiter")
	}
}

func TestTwinReadFailureSuspendsUntilRetry(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tor := f.running()
	if tor == nil {
		t.Fatal("twin did not start")
	}
	p := f.layout[0]
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	// Root can read a mode-000 file. Simulate the mount losing it instead.
	if file, err := os.Open(p); err == nil {
		_ = file.Close()
		if err := os.Rename(p, p+".offline"); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	r := tor.NewReader()
	r.SetContext(ctx)
	_, err := r.Read(make([]byte, 1))
	_ = r.Close()
	if err == nil {
		t.Fatal("unexpected read success")
	}
	select {
	case <-tor.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("twin still running after read error")
	}
	f.assertSeedComplete(t)
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.Rename(p+".offline", p); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("reopened before the read backoff expired")
	}
	f.expirePackRetry()
	f.sync(twinOwner)
	if f.running() == nil || f.running() == tor {
		t.Fatal("sync did not retry")
	}
}
