package downloadpurge

import (
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestNumbers(t *testing.T) {
	if numbers(3, 3) != nil || numbers(4, 3) != nil {
		t.Fatal("empty piece ranges must return nil")
	}
	if got := numbers(3, 6); !slices.Equal(got, []int64{3, 4, 5}) {
		t.Fatalf("numbers(3, 6) = %v", got)
	}
}

// mixed is a pack of a film of two pieces and, after it, two small files that share
// the third.
func (f *fixture) mixed() string {
	last := sha1.Sum([]byte("nfosr")) //nolint:gosec // BitTorrent v1
	info := metainfo.Info{Name: "Pack", PieceLength: int64(len(payload)), Pieces: append(pieces(2), last[:]...)}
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

// Each row's files prove one another, also when one of them goes with its own row.
func TestContent_RowsOfTheirOwn(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	h, film := f.mixed(), f.write("a/Pack/film.mkv", strings.Repeat("x", 14))
	dir := filepath.Dir(film)
	nfo, srt := f.write("a/Pack/a.nfo", "nfo"), f.write("a/Pack/b.srt", "sr")
	var rows []*downloads.Download
	for i, p := range []string{film, nfo, srt} {
		d := f.done(me, h, i, p)
		f.must(f.st.SetCompletionDest(ctx, me, d.ID, dir))
		rows = append(rows, d)
	}
	f.wantTorrents(f.remove(rows...), Torrent{InfoHash: h, DeletedFiles: 2, Kept: kept(ReasonDiffers, 1)})
	f.want(true, film)
	f.want(false, nfo, srt)
}

// A stub nobody recorded: beside a finished file, or named after one.
func TestContent_GuessedPartFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		part string
		gone bool
	}{"all of it": {payload + payload, true}, "half of it": {payload, false}, "notes": {"notes", false}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			h, part := f.mixed(), f.write("a/Pack/film.mkv.part", tc.part)
			want := Torrent{InfoHash: h, Kept: []Kept{}}
			if tc.gone {
				want.DeletedFiles = 1
			}
			f.wantTorrents(f.remove(f.done(me, h, 0, strings.TrimSuffix(part, partSuffix))), want)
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
