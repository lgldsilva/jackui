package streamer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

func TestReplacementStatusIsPrivateAndFollowsReconciliation(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	expect := func(owner int64, want string) {
		t.Helper()
		if got := f.s.ReplacementStatus(f.old, owner); got != want {
			t.Errorf("status %q, want %q", got, want)
		}
	}
	expect(twinOwner, "saved")
	expect(twinOwner+1, "")
	f.sync()
	expect(twinOwner, "waiting")
	f.sync(twinOwner)
	expect(twinOwner, "seeding")
	expect(twinOwner+1, "")
	f.s.PauseAll()
	expect(twinOwner, "paused")
	f.s.ResumeAll()
	if _, err := f.s.SaveReplacement(f.old, twinOwner+1, f.again); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner, twinOwner+1)
	expect(twinOwner, "seeding")
	expect(twinOwner+1, "busy")
	if _, _, err := f.s.addSpec(torrent.TorrentSpecFromMetaInfo(f.again)); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	expect(twinOwner, "busy")
	if _, err := f.s.SaveReplacement(f.old, twinOwner, f.mi); err != nil {
		t.Fatal(err)
	}
	expect(twinOwner, "")
}

func TestTwinPaddingMustMatchByIndex(t *testing.T) {
	f := newTwinFixture(t)
	for i := range f.info.Files {
		mi := f.reissue(t, func(info *metainfo.Info) { info.Files[i].Attr = "xp" })
		if _, err := f.s.SaveReplacement(f.old, twinOwner, mi); !errors.Is(err, ErrReplacementMismatch) {
			t.Errorf("padding at %d accepted", i)
		}
	}
}

func TestMarkCompleteNeverTrimsRelocatedFiles(t *testing.T) {
	f := newPackFixture(t)
	for _, border := range []bool{false, true} {
		layout := f.driveLayout(t, nil, nil)
		if border {
			delete(layout, 2)
		}
		s := &Streamer{cfg: Config{DataDir: t.TempDir()}}
		h := f.mi.HashInfoBytes()
		st := s.storageFromLayout(f.info, h, layout)
		ti, err := st.OpenTorrent(context.Background(), f.info, h)
		if err != nil {
			t.Fatal(err)
		}
		if ti.Close != nil {
			t.Cleanup(func() { _ = ti.Close() })
		}
		want := bytes.Join([][]byte{f.content[0], []byte("extra")}, nil)
		if err := os.WriteFile(layout[0], want, 0600); err != nil {
			t.Fatal(err)
		}
		p := f.info.Piece(2)
		if err := ti.Piece(p).MarkComplete(); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(layout[0])
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("border=%v truncated file to %d bytes: %v", border, len(got), err)
		}
	}
}

func TestTwinVerdictsArePrivateInBothDirections(t *testing.T) {
	db := storage.NewMapPieceCompletion()
	seed := metainfo.PieceKey{InfoHash: metainfo.Hash{1}}
	twin := metainfo.PieceKey{InfoHash: metainfo.Hash{2}}
	for _, original := range []bool{true, false} {
		if err := db.Set(seed, g.Some(original)); err != nil {
			t.Fatal(err)
		}
		c := layoutCompletion{seed: seed.InfoHash, durable: db, session: storage.NewMapPieceCompletion(), settled: []bool{true}}
		if got, err := c.Get(twin); err != nil || !got.Ok || got.Complete != original {
			t.Fatalf("borrow: %+v %v", got, err)
		}
		for _, result := range []g.Option[bool]{g.Some(!original), g.None[bool]()} {
			if err := c.Set(twin, result); err != nil {
				t.Fatal(err)
			}
			if got, err := c.Get(twin); err != nil || !got.Ok || got.Complete != (result.Ok && result.Value) {
				t.Fatalf("session: %+v %v", got, err)
			}
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if got, err := db.Get(seed); err != nil || !got.Ok || got.Complete != original {
			t.Fatalf("changed original: %+v %v", got, err)
		}
		if got, err := db.Get(twin); err != nil || got.Ok {
			t.Fatalf("saved twin: %+v %v", got, err)
		}
	}
}

func TestTwinReadFailureDuringReconciliationKeepsItsReason(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	tw := f.s.twinOf(f.old)
	if tw == nil {
		t.Fatal("not running")
	}
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) {
		f.s.suspendTwin(f.old, tw)
		return func(int) bool { return true }, nil
	})
	f.sync(twinOwner)
	if got := f.s.ReplacementStatus(f.old, twinOwner); got != "unavailable" {
		t.Errorf("read failure overwritten: %q", got)
	}
}
