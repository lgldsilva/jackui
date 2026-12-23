package downloadpurge

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// verified records pieces as the engine does once it checked them.
func (f *fixture) verified(hash string, pieces ...int) {
	f.t.Helper()
	f.must(f.s.MarkCompleteForTesting(metainfo.NewHashFromHex(hash), pieces...))
}

// gone deletes the row alone.
func (f *fixture) gone(id int) {
	f.t.Helper()
	_, err := f.st.DeleteScoped(context.Background(), me, id, false)
	f.must(err)
}

// overRPC removes the row and its files the way the RPC does.
func (f *fixture) overRPC(id int) []Result {
	f.t.Helper()
	all, err := f.st.ListAllStrict(context.Background())
	f.must(err)
	p := New(f.cfg)
	rows, rest, err := p.DeleteRows(all, func(d downloads.Download) bool { return d.ID == id })
	f.must(err)
	return p.Purge(rows, rest)
}

// A stub is proven like any other file: by the pieces the engine says it has.
func TestPart_NeedsProof(t *testing.T) {
	const film = payload + payload
	for name, tc := range map[string]struct {
		part     string
		verified []int
		reason   Reason // "" when it goes
	}{
		"somebody's notes, no record":      {"notes", nil, ReasonUnverified},
		"somebody's notes":                 {"notes", []int{0}, ReasonDiffers},
		"half of it, no record":            {payload + "\x00\x00", nil, ReasonUnverified},
		"half of it":                       {payload + "\x00\x00", []int{0}, ""},
		"half of it, and one that differs": {payload + "changed", []int{0, 1}, ReasonDiffers},
		"another piece is what it has":     {payload + "\x00\x00", []int{2}, ReasonUnverified},
		"all of it, no record":             {film, nil, ""},
		"larger than the file":             {film + "more", []int{0}, ReasonOtherFile},
	} {
		for _, rpc := range []bool{false, true} {
			f := newFixture(t)
			h, part := f.mixed(), f.write("a/Pack/film.mkv.part", tc.part)
			if tc.verified != nil {
				f.verified(h, tc.verified...)
			}
			d := f.unfinished(me, h, 0, filepath.Dir(part))
			var got []Kept
			if rpc {
				got = f.overRPC(d.ID)[0].Kept
			} else {
				got = f.remove(d).Torrents[0].Kept
			}
			if tc.reason == "" && len(got) != 0 || tc.reason != "" && !reflect.DeepEqual(got, kept(tc.reason, 1)) {
				t.Errorf("%s, rpc %v: kept %+v, want %q", name, rpc, got, tc.reason)
			}
			f.want(tc.reason != "", part)
		}
	}
}

// Without v1 hashes nothing can be proven, stubs included.
func TestPart_TorrentWithoutV1Hashes(t *testing.T) {
	f := newFixture(t)
	h, p, part := f.mixed(), f.write("a/Pack/film.mkv", payload+payload), f.write("a/Pack/film.mkv.part", payload)
	f.verified(h, 0)
	d := *f.done(me, h, 0, p)
	d.CompletionDest, d.FilePath, d.Status = filepath.Dir(p), p, downloads.StatusCompleted
	f.gone(d.ID)
	purger := New(f.cfg)
	refs := purger.newDataRefs(nil)
	refs.metainfoOf(h).layout.Pieces = nil
	if got := purger.purge([]downloads.Download{d}, refs)[0]; got.Deleted != 0 || !reflect.DeepEqual(got.Kept, kept(ReasonUnverified, 2)) {
		t.Errorf("result = %+v", got)
	}
	f.want(true, p, part)
}

// A file smaller than a piece is proven by that piece, read across its neighbours.
func TestShared_PieceAcrossFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		nfo, srt string // "" when not there
		gone     bool
	}{
		"both as they were":   {"nfo", "sr", true},
		"one edited":          {"NFO", "sr", false},
		"the other edited":    {"nfo", "SR", false},
		"the other is gone":   {"nfo", "", false},
		"the other is a stub": {"nfo", ".part", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			h, film := f.mixed(), f.write("a/Pack/film.mkv", payload+payload)
			nfo := f.write("a/Pack/a.nfo", tc.nfo)
			switch tc.srt {
			case "":
			case ".part":
				f.write("a/Pack/b.srt.part", "sr")
			default:
				f.write("a/Pack/b.srt", tc.srt)
			}
			rep := f.remove(f.done(me, h, whole, filepath.Dir(film)))
			f.want(false, film)
			f.want(!tc.gone, nfo)
			if got := rep.Torrents[0].Kept; !tc.gone && (len(got) != 1 || got[0].Reason != ReasonUnverified) {
				t.Errorf("kept = %+v", got)
			}
		})
	}
}

// padded is a pack of a small file, the padding that fills its piece, a film and an
// empty file.
func (f *fixture) padded() string {
	first := sha1Of("nfo\x00\x00\x00\x00")
	info := metainfo.Info{Name: "Pack", PieceLength: 7, Pieces: append(first, pieces(1)...)}
	info.Files = []metainfo.FileInfo{
		{Path: []string{"a.nfo"}, Length: 3},
		{Path: []string{".pad", "4"}, Length: 4, ExtendedFileAttrs: metainfo.ExtendedFileAttrs{Attr: "p"}},
		{Path: []string{"film.mkv"}, Length: 7}, {Path: []string{"empty"}, Length: 0},
	}
	return f.cache(info)
}

func TestShared_PaddingIsZeros(t *testing.T) {
	f := newFixture(t)
	h, nfo := f.padded(), f.write("a/Pack/a.nfo", "nfo")
	f.wantTorrents(f.remove(f.done(me, h, whole, filepath.Dir(nfo))), Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, nfo)
}

// An empty file has nothing to check: it goes only when still empty, from the
// folder of a torrent proven by another file.
func TestContent_EmptyFile(t *testing.T) {
	for name, tc := range map[string]struct {
		film, empty string
		gone        bool
	}{
		"beside a proven file":  {payload, "", true},
		"beside a changed file": {"changed", "", false},
		"written to":            {payload, "notes", false},
		"alone":                 {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			h, empty := f.padded(), f.write("a/Pack/empty", tc.empty)
			if tc.film != "" {
				f.write("a/Pack/film.mkv", tc.film)
			}
			f.remove(f.done(me, h, whole, filepath.Dir(empty)))
			f.want(!tc.gone, empty)
		})
	}
}

// The folder of the last file is replaced by a file while that one goes.
func TestFolder_ReplacedByAFile(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/Pack/e1.mkv")
	dir := filepath.Dir(p)
	d := f.done(me, f.torrent("Pack", "e1.mkv"), whole, dir)
	purger := New(f.cfg)
	purger.renamed = func() {
		f.must(os.Rename(dir, dir+"-old"))
		f.must(os.WriteFile(dir, []byte("a file"), 0o600))
	}
	if _, err := purger.RemoveOwned(Request{Owner: me, IDs: []int{d.ID}}); err != nil {
		t.Fatal(err)
	}
	f.want(true, dir)
}

// Past its budget a removal still reads the first and the last piece.
func TestBudget_FirstAndLastPiece(t *testing.T) {
	f := newFixture(t)
	h, p := f.mixed(), f.write("a/film.mkv", payload+"changed")
	d := *f.done(me, h, 0, p)
	d.Status = downloads.StatusCompleted
	f.gone(d.ID)
	purger := New(f.cfg)
	refs := purger.newDataRefs(nil)
	refs.readBytes = totalBytes
	if got := purger.purge([]downloads.Download{d}, refs)[0]; !reflect.DeepEqual(got.Kept, kept(ReasonDiffers, 1)) {
		t.Errorf("result = %+v", got)
	}
	f.want(true, p)
}

// Two torrents of the same layout in the cache: the paused one of another user
// keeps its file, whichever way the finished row names it.
func TestCache_SharedOverRPC(t *testing.T) {
	for _, whichRow := range []string{"folder", "file"} {
		f := newFixture(t)
		p := f.file("../cache/Pack/film.mkv")
		h, theirs := f.torrent("Pack", "film.mkv"), f.torrent("Pack", "film.mkv", "b.nfo")
		f.row(other, theirs, whole, filepath.Dir(p), downloads.StatusPaused)
		d := f.done(me, h, whole, filepath.Dir(p))
		if whichRow == "file" {
			d = f.done(me, h, 0, p)
		}
		f.cfg.PerUser = true
		if got := f.overRPC(d.ID)[0]; got.Deleted != 0 || !reflect.DeepEqual(got.Kept, kept(ReasonInUse, 1)) {
			t.Errorf("%s: %+v", whichRow, got)
		}
		f.want(true, p)
	}
}

func TestCache_FinishedWithoutMetainfo(t *testing.T) {
	f := newFixture(t)
	p := f.file("../cache/Pack/film.mkv")
	d := f.done(me, hash("c"), 0, p)
	if got := f.overRPC(d.ID)[0]; got.Deleted != 0 || !reflect.DeepEqual(got.Kept, kept(ReasonNoMetainfo, 0)) {
		t.Errorf("result = %+v", got)
	}
	f.want(true, p)
}

// frozen counts the claims on moves not released yet.
type frozen struct{ held int }

func (*frozen) MovingPaths() []string { return nil }
func (m *frozen) Freeze() func()      { m.held++; return func() { m.held-- } }

type panics struct {
	mounts
	refreshes, answers int // the call that panics; 0: none
}

func (p *panics) Refresh(context.Context) bool {
	if p.refreshes--; p.refreshes == 0 {
		panic("refresh")
	}
	return true
}

func (p *panics) RootOf(ctx context.Context, path string) (string, Place) {
	if p.answers--; p.answers == 0 {
		panic("answer")
	}
	return p.mounts.RootOf(ctx, path)
}

// Whatever breaks on the way, everything claimed is let go and the file stays.
func TestClaim_ReleasedOnPanic(t *testing.T) {
	for name, tc := range map[string]struct{ refreshes, answers int }{
		"examining":           {1, 0},
		"claiming":            {2, 0},
		"claiming again":      {3, 0},
		"asking":              {0, 1},
		"asking once claimed": {0, 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			held := &frozen{}
			f.cfg.Moves = held
			p := f.file("a/Pack/e1.mkv")
			ids, last := []int{f.done(me, f.torrent("Pack", "e1.mkv"), whole, filepath.Dir(p)).ID}, p
			if name == "claiming again" {
				last = f.file("b/a.mkv")
				ids = append(ids, f.done(me, f.film("a"), 0, last).ID)
			}
			purger := New(f.cfg)
			purger.renamed = func() { claimedLongAgo(t) }
			func() {
				defer func() { _ = recover() }()
				_, _ = purger.RemoveOwned(Request{Owner: me, IDs: ids, Rule: &panics{mounts{f.dl}, tc.refreshes, tc.answers}})
			}()
			f.want(true, last)
			if held.held != 0 {
				t.Errorf("moves frozen %d times", held.held)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			claim, err := f.st.ClaimFiles(ctx)
			if err != nil {
				t.Fatalf("the claim is still held: %v", err)
			}
			claim.Release()
			if _, ok := f.s.HoldAdds(0); !ok {
				t.Error("adds are still held")
			}
		})
	}
}

// claimedLongAgo makes the claim that is held too old for the next file.
func claimedLongAgo(t *testing.T) {
	old := claimLimit
	claimLimit = 0
	t.Cleanup(func() { claimLimit = old })
}
