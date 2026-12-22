package downloadpurge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// mixed is a pack of a film of two pieces and, after it, two small files that share
// the third.
func (f *fixture) mixed() string {
	info := metainfo.Info{Name: "Pack", PieceLength: int64(len(payload)), Pieces: append(pieces(2), make([]byte, 20)...)}
	for _, x := range []struct {
		name string
		size int64
	}{{"film.mkv", 2 * int64(len(payload))}, {"a.nfo", 3}, {"b.srt", 2}} {
		info.Files = append(info.Files, metainfo.FileInfo{Path: []string{x.name}, Length: x.size})
	}
	return f.cache(info)
}

func (f *fixture) write(rel, content string) string {
	f.t.Helper()
	p := f.file(rel)
	f.must(os.WriteFile(p, []byte(content), 0o600))
	return p
}

// A file too small to check goes with a sibling that was, and only from the
// torrent's own folder.
func TestContent_SmallFiles(t *testing.T) {
	film := payload + payload
	for name, tc := range map[string]struct {
		film  string
		index []int // rows; nil: one for all
		want  Torrent
		left  bool // the small file
	}{
		"beside the film":            {film: film, want: Torrent{DeletedFiles: 2, Kept: []Kept{}}},
		"rows of their own":          {film: film, index: []int{1, 0}, want: Torrent{DeletedFiles: 2, Kept: []Kept{}}},
		"beside another film":        {film: strings.Repeat("x", len(film)), want: Torrent{Kept: append(kept(ReasonDiffers, 1), kept(ReasonUnverified, 1)...)}, left: true},
		"alone":                      {want: Torrent{Kept: kept(ReasonUnverified, 1)}, left: true},
		"beside a film half changed": {film: payload + "changed", want: Torrent{Kept: append(kept(ReasonDiffers, 1), kept(ReasonUnverified, 1)...)}, left: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newFixture(t), context.Background()
			h := f.mixed()
			nfo := f.write("a/Pack/a.nfo", "nfo")
			dir := filepath.Dir(nfo)
			if tc.film != "" {
				f.write("a/Pack/film.mkv", tc.film)
			}
			var rows []*downloads.Download
			if tc.index == nil {
				rows = append(rows, f.done(me, h, whole, dir))
			}
			for _, i := range tc.index {
				d := f.done(me, h, i, filepath.Join(dir, []string{"film.mkv", "a.nfo"}[i]))
				f.must(f.st.SetCompletionDest(ctx, me, d.ID, dir))
				rows = append(rows, d)
			}
			tc.want.InfoHash = h
			f.wantTorrents(f.remove(rows...), tc.want)
			f.want(tc.left, nfo)
		})
	}
}

func TestContent_PartFiles(t *testing.T) {
	film := payload + payload
	for name, tc := range map[string]struct {
		part     string
		recorded bool // the worker put the torrent in that folder
		want     []Kept
		gone     bool
	}{
		"half of it, where the worker writes": {part: payload + "\x00\x00", recorded: true, want: []Kept{}, gone: true},
		"nothing of it yet, there too":        {part: "\x00", recorded: true, want: []Kept{}, gone: true},
		"larger than the file":                {part: film + "more", recorded: true, want: kept(ReasonOtherFile, 1)},
		"all of it, by a guessed name":        {part: film, want: []Kept{}, gone: true},
		"half of it, by a guessed name":       {part: payload, want: []Kept{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			h, part := f.mixed(), f.write("a/Pack/film.mkv.part", tc.part)
			var d *downloads.Download
			if tc.recorded {
				d = f.unfinished(me, h, 0, filepath.Dir(part))
			} else {
				d = f.done(me, h, 0, strings.TrimSuffix(part, partSuffix))
			}
			want := Torrent{InfoHash: h, Kept: tc.want}
			if tc.gone {
				want.DeletedFiles = 1
			}
			f.wantTorrents(f.remove(d), want)
			f.want(!tc.gone, part)
		})
	}
}

// A finished file the metainfo cannot vouch for: no metainfo, or no such file in it.
func TestContent_NothingToCheckWith(t *testing.T) {
	f := newFixture(t)
	p, q := f.file("a/a.mkv"), f.file("a/b.mkv")
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	f.wantTorrents(f.remove(f.done(me, hash("a"), 0, p), f.done(me, h, 7, q)),
		Torrent{InfoHash: hash("a"), Kept: kept(ReasonNoMetainfo, 1)}, Torrent{InfoHash: h, Kept: kept(ReasonUnverified, 1)})
	f.want(true, p, q)
}

// Past its budget a removal reads less of each file, never nothing.
func TestVerify_BudgetSpent(t *testing.T) {
	f := newFixture(t)
	h, p := f.mixed(), f.write("a/film.mkv", payload+"changed")
	refs := New(f.cfg).newDataRefs(nil)
	file, root := dataFile{path: p, hash: h, index: 0, size: 14}, newDataRoot(f.dl)
	if _, err := refs.verify(file, root, "a/film.mkv"); reasonOf(downloads.Download{}, err) != ReasonDiffers {
		t.Errorf("err = %v", err)
	}
	refs.readBytes = totalBytes
	if _, err := refs.verify(file, root, "a/film.mkv"); err != nil {
		t.Errorf("the first piece alone: %v", err)
	}
	f.must(os.WriteFile(p, []byte("changed"+payload), 0o600))
	if _, err := refs.verify(file, root, "a/film.mkv"); err == nil {
		t.Error("nothing was read")
	}
}
