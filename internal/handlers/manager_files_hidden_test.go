package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type managerDestsFake struct{ err error }

func (f managerDestsFake) Destinations(context.Context) ([]publicationdrive.Destination, error) {
	return []publicationdrive.Destination{{AccountID: "acc", LogicalID: "movies", SeedPath: "/mnt/drive/Movies"}, {AccountID: "acc", LogicalID: "unmounted"}}, f.err
}

// knownFake is the metadata on record, counting lookups.
type knownFake struct {
	metas   map[string]*streamer.CachedMeta
	err     error
	lookups int
}

func (f *knownFake) Names(_ context.Context, hashes []string) (map[string]string, error) {
	f.lookups++
	out := map[string]string{}
	for _, h := range hashes {
		if m := f.metas[h]; m != nil {
			out[h] = m.Name
		}
	}
	return out, f.err
}

func (f *knownFake) GetBatch(_ context.Context, hashes []string) map[string]*streamer.CachedMeta {
	f.lookups++
	return f.metas
}

func packOnRecord() *knownFake {
	return &knownFake{metas: map[string]*streamer.CachedMeta{mgrHashA: {InfoHash: mgrHashA, Name: "Pack", Files: []streamer.CachedFile{
		{Index: 0, Path: "Pack/one.mkv"}, {Index: 1, Path: "Pack/Extras/two.mkv"}}}}}
}

func mgrIntent(id, hash, index, dir, name string) publicationintent.Intent {
	return publicationintent.Intent{ID: id, OwnerID: 1, SourcePath: "swarm/" + hash + "/" + index, AssetVersion: hash,
		TargetAccountID: "acc", DestinationID: "movies", State: publicationintent.RemoteVerified, RemoteDir: dir, DisplayName: name}
}

// mgrIDs lists the ids shown under the given curtain.
func mgrIDs(t *testing.T, deps ManagerFilesDeps, filter hiddenDownloadFilter) []string {
	t.Helper()
	deps.Hidden = func(*gin.Context, int) (hiddenDownloadFilter, error) { return filter, nil }
	w := managerGet(managerTestRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser}), "?limit=200")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	items, _, total := managerDecode(t, w)
	ids := []string{}
	for _, it := range items {
		ids = append(ids, managerStr(it, "id"))
	}
	if int(total) != len(ids) && len(ids) < 200 {
		t.Errorf("total = %v for %d items: the count tells about hidden ones", total, len(ids))
	}
	slices.Sort(ids)
	return ids
}

// Drive copies used to skip the curtain altogether.
func TestManagerFiles_DriveCopiesHonourTheCurtain(t *testing.T) {
	const packA = "Pack [aaaaaaaa]"
	pack := []publicationintent.Intent{
		mgrIntent("p1", mgrHashA, "0", packA, "one.mkv"),
		mgrIntent("p2", mgrHashA, "1", packA+"/Extras", "two.mkv"),
		mgrIntent("p3", mgrHashB, "0", "", "Other.mkv"),
	}
	whole := downloads.Download{ID: 1, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent, Name: "Pack", FilePath: "/data/Pack", Status: downloads.StatusCompleted}
	one := downloads.Download{ID: 2, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Pack", FilePath: "/data/secret/one.mkv", Status: downloads.StatusCompleted}
	auto := downloads.Download{ID: 3, UserID: 1, InfoHash: mgrHashB, FileIndex: downloads.FileIndexAuto, Name: "Other", FilePath: "/data/secret/Other.mkv", Status: downloads.StatusCompleted}
	names := func(n string) hiddenDownloadFilter {
		return hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{n: true}}}
	}
	paths := func(p string) hiddenDownloadFilter { return hiddenDownloadFilter{prefixes: []string{p}} }

	cases := []struct {
		name    string
		rows    []downloads.Download
		intents []publicationintent.Intent
		filter  hiddenDownloadFilter
		known   *knownFake // nil: the pack is on record
		want    []string
	}{
		{name: "open curtain", intents: pack, want: []string{"drive:p1", "drive:p2", "drive:p3"}},
		{name: "torrent by hash", intents: pack, filter: hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Hashes: map[string]bool{mgrHashA: true}}}, want: []string{"drive:p3"}},
		{name: "torrent by name", intents: pack, filter: names("pack"), want: []string{"drive:p3"}},
		{name: "file by name", intents: pack, filter: names("other.mkv"), want: []string{"drive:p1", "drive:p2"}},
		{name: "local copy of one file", rows: []downloads.Download{one}, intents: pack, filter: paths("/data/secret"), want: []string{"drive:p2", "drive:p3"}},
		{name: "local copy, file picked by the server", rows: []downloads.Download{auto}, intents: pack, filter: paths("/data/secret"), want: []string{"drive:p1", "drive:p2"}},
		{name: "local folder of the whole torrent", rows: []downloads.Download{whole}, intents: pack, filter: paths("/data/Pack"), want: []string{"drive:p3"}},
		{name: "local sub-folder, torrent not live", rows: []downloads.Download{whole}, intents: pack, filter: paths("/data/Pack/Extras"), want: []string{"drive:p1", "drive:p3", "local:1"}},
		{name: "local sub-folder, torrent not on record", rows: []downloads.Download{whole}, intents: pack, filter: paths("/data/Pack/Extras"), known: &knownFake{}, want: []string{"drive:p3", "local:1"}},
		{name: "local sub-folder, path shortened on Drive", rows: []downloads.Download{whole}, filter: paths("/data/Pack/Extras"),
			intents: []publicationintent.Intent{mgrIntent("s1", mgrHashA, "1", packA+"/0123456789abcdef", "two.mkv")}, want: []string{"local:1"}},
		{name: "torrent by name, folder does not tell", filter: names("pack"),
			intents: []publicationintent.Intent{mgrIntent("n1", mgrHashA, "0", "", "one.mkv"), mgrIntent("n2", mgrHashB, "0", "", "Other.mkv")}, want: []string{"drive:n2"}},
		{name: "torrent by name, not on record", intents: pack, filter: names("pack"), known: &knownFake{}, want: []string{"drive:p3"}},
		{name: "torrent by name on one file's row, not on record", known: &knownFake{}, filter: names("pack"),
			rows:    []downloads.Download{{ID: 4, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Pack", FilePath: "/data/one.mkv", Status: downloads.StatusCompleted}},
			intents: []publicationintent.Intent{mgrIntent("o1", mgrHashA, "0", "", "one.mkv"), mgrIntent("o2", mgrHashA, "1", "", "two.mkv")}, want: []string{}},
		{name: "a file named like another torrent's favourite", intents: pack, filter: names("one.mkv"), want: []string{"drive:p1", "drive:p2", "drive:p3"}},
		{name: "a Drive seed named like another torrent's favourite", intents: pack, filter: names("one.mkv"), want: []string{"drive:p1", "drive:p2", "drive:p3"},
			rows: []downloads.Download{{ID: 5, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "one.mkv", KeepSeeding: true, FilePath: "/mnt/drive/Movies/one.mkv", Status: downloads.StatusCompleted}}},
		{name: "copies at two destinations, one folder hidden", filter: paths("/mnt/drive/Movies"), want: []string{"drive:m2"},
			rows:    []downloads.Download{{ID: 6, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "one.mkv", KeepSeeding: true, FilePath: "/mnt/drive/Movies/one.mkv", Status: downloads.StatusCompleted}},
			intents: []publicationintent.Intent{mgrIntent("m1", mgrHashA, "0", "", "one.mkv"), elsewhere(mgrIntent("m2", mgrHashA, "0", "", "one.mkv"))}},
		{name: "a file named like a favourite, torrent named by its download", known: &knownFake{}, filter: names("one.mkv"), want: []string{"drive:k1", "local:7:0"},
			rows:    []downloads.Download{{ID: 7, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Pack", FilePath: "/data/one.mkv", Status: downloads.StatusCompleted}},
			intents: []publicationintent.Intent{mgrIntent("k1", mgrHashA, "0", "", "one.mkv")}},
		{name: "a label like a favourite, real name on record", filter: names("secret"), want: []string{"drive:p1", "drive:p2", "drive:p3"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Secret", Status: downloads.StatusPaused}}},
		{name: "a label like a favourite, real name unknown", known: &knownFake{}, filter: names("secret"), want: []string{"drive:p3"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Secret", Status: downloads.StatusPaused}}},
		{name: "a label like a favourite on a linked row", filter: names("secret"), want: []string{"drive:p1", "drive:p2", "drive:p3"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Secret", FilePath: "/data/one.mkv", Linked: true, Status: downloads.StatusCompleted}}},
		{name: "a linked row in a hidden folder", filter: hiddenDownloadFilter{curtain: names("secret").curtain, prefixes: []string{"/data/x"}}, want: []string{"drive:p2", "drive:p3"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Secret", FilePath: "/data/x/one.mkv", Linked: true, Status: downloads.StatusCompleted}}},
		{name: "a file named like a favourite, torrent still downloading", known: &knownFake{}, filter: names("one.mkv"), want: []string{"local:9:0"}, // which of the two it names is not known yet
			rows:    []downloads.Download{{ID: 9, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Pack", FilePath: "/cache/Pack/one.mkv", Status: downloads.StatusDownloading}},
			intents: []publicationintent.Intent{mgrIntent("k1", mgrHashA, "0", "", "one.mkv")}},
		{name: "torrent by a name Drive does not take", known: &knownFake{}, filter: names(`pa/c\k`), want: []string{},
			intents: []publicationintent.Intent{mgrIntent("d1", mgrHashA, "0", "Pa_c_k ["+mgrHashA[:8]+"]", "one.mkv"), mgrIntent("d2", mgrHashB, "0", "", `pa_c\k`)}},
		{name: "torrent by name, path and label sent with the request", known: &knownFake{}, filter: names("pack"), want: []string{"drive:p3", "local:8:0"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Show S01E01", FilePath: "Pack/one.mkv", Status: downloads.StatusPaused}}},
		{name: "torrent by name, absolute path and label from an old client", known: &knownFake{}, filter: names("pack"), want: []string{"drive:p3", "local:8:0"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Other", FilePath: "/data/x.mkv", Status: downloads.StatusPaused}}},
		{name: "torrent by name, its finished download was renamed", known: &knownFake{}, filter: names("pack"), want: []string{"drive:p3", "local:8:0"}, intents: pack,
			rows: []downloads.Download{{ID: 8, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "Clean", FilePath: "/data/x.mkv", Status: downloads.StatusCompleted}}},
		{name: "torrent by name, only the last copy tells it", known: &knownFake{}, filter: names("pack"), want: []string{"drive:p3"},
			intents: []publicationintent.Intent{mgrIntent("a1", mgrHashA, "0", "", "one.mkv"), mgrIntent("p3", mgrHashB, "0", "", "Other.mkv"), elsewhere(mgrIntent("z1", mgrHashA, "0", packA, "one.mkv"))}},
		{name: "torrent by name, under a chosen folder that looks like a pack's", known: &knownFake{}, filter: names("pack"), want: []string{"drive:p3"},
			intents: []publicationintent.Intent{mgrIntent("c1", mgrHashA, "0", "Other [aaaaaaaa]/"+packA, "one.mkv"), mgrIntent("p3", mgrHashB, "0", "", "Other.mkv")}},
		{name: "torrent by a name with nothing usable", known: &knownFake{}, filter: names(".."), want: []string{"drive:p3"},
			intents: []publicationintent.Intent{mgrIntent("d1", mgrHashA, "0", "_ ["+mgrHashA[:8]+"]", "one.mkv"), mgrIntent("p3", mgrHashB, "0", "", "Other.mkv")}},
		{name: "local sub-folder, record without that file", rows: []downloads.Download{whole}, filter: paths("/data/Pack/Extras"), want: []string{"drive:p1", "drive:p3", "local:1"}, intents: pack,
			known: &knownFake{metas: map[string]*streamer.CachedMeta{mgrHashA: {Name: "Pack", Files: []streamer.CachedFile{{Index: 0, Path: "Pack/one.mkv"}}}}}},
		{name: "local sub-folder, record without the torrent's name", rows: []downloads.Download{whole}, filter: paths("/data/Pack/Extras"), want: []string{"drive:p3", "local:1"}, intents: pack,
			known: &knownFake{metas: map[string]*streamer.CachedMeta{mgrHashA: {Files: []streamer.CachedFile{{Index: 0, Path: "Pack/one.mkv"}, {Index: 1, Path: "Pack/Extras/two.mkv"}}}}}},
		{name: "torrent by name, record cannot be read", filter: names("pack"), want: []string{"drive:n2"}, known: &knownFake{metas: map[string]*streamer.CachedMeta{mgrHashA: {}}},
			intents: []publicationintent.Intent{mgrIntent("n1", mgrHashA, "0", "", "one.mkv"), mgrIntent("n2", mgrHashB, "0", "", "Other.mkv")}},
		{name: "folder of the Drive mount", intents: pack, filter: paths("/mnt/drive/Movies/" + packA + "/Extras"), want: []string{"drive:p1", "drive:p3"}},
		{name: "loose file on the Drive mount", intents: pack, filter: paths("/mnt/drive/Movies/Other.mkv"), want: []string{"drive:p1", "drive:p2"}},
		{name: "folder with a longer name", intents: pack, filter: paths("/mnt/drive/Mov"), want: []string{"drive:p1", "drive:p2", "drive:p3"}},
		{name: "pack under a user's folder", rows: []downloads.Download{whole}, filter: paths("/data/Pack/Extras"),
			intents: []publicationintent.Intent{mgrIntent("u1", mgrHashA, "1", "ana/"+packA+"/Extras", "two.mkv")}, want: []string{"local:1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.known == nil {
				tc.known = packOnRecord()
			}
			got := mgrIDs(t, ManagerFilesDeps{Known: tc.known, Downloads: &managerRowsFake{rows: tc.rows}, Intents: &managerIntentsFake{rows: tc.intents}, Destinations: managerDestsFake{}}, tc.filter)
			if !slices.Equal(got, tc.want) {
				t.Errorf("shown = %v, want %v", got, tc.want)
			}
		})
	}
}

// The only copy that tells the torrent's name may be archived: not in this list,
// but the others are hidden all the same.
func TestManagerFiles_ArchivedCopyTellsTheTorrent(t *testing.T) {
	intents := &managerIntentsFake{rows: []publicationintent.Intent{mgrIntent("a1", mgrHashA, "0", "", "one.mkv")},
		archived: []publicationintent.Intent{mgrIntent("a2", mgrHashA, "0", "Pack [aaaaaaaa]", "one.mkv")}}
	filter := hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{"pack": true}}}
	if got := mgrIDs(t, ManagerFilesDeps{Intents: intents, Known: &knownFake{}}, filter); len(got) != 0 {
		t.Errorf("shown = %v, want none", got)
	}
}

// A copy created while the list is read, on a later page, hides those already read.
func TestManagerFiles_LaterPageTellsTheTorrent(t *testing.T) {
	rows := make([]publicationintent.Intent, managerIntentsPageSize, managerIntentsPageSize+1)
	for i := range rows {
		rows[i] = mgrIntent(fmt.Sprintf("p%06d", i), mgrHashA, strconv.Itoa(i), "", "f.mkv")
	}
	intents := &managerIntentsFake{rows: append(rows, mgrIntent("z", mgrHashA, "9999", "Pack [aaaaaaaa]", "one.mkv")), unseen: 1}
	filter := hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{"pack": true}}}
	if got := mgrIDs(t, ManagerFilesDeps{Intents: intents, Known: &knownFake{}}, filter); len(got) != 0 {
		t.Errorf("%d shown, want none", len(got))
	}
}

func elsewhere(in publicationintent.Intent) publicationintent.Intent {
	in.DestinationID = "unmounted"
	return in
}

// A torrent's name may hold a "/"; its folder on disk does not.
func TestManagerFiles_HiddenSubfolderOfTorrentNamedWithSlash(t *testing.T) {
	rows := []downloads.Download{{ID: 1, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent,
		Name: "Show/S1", FilePath: "/data/Show_S1", Status: downloads.StatusCompleted}}
	intents := []publicationintent.Intent{mgrIntent("d0", mgrHashA, "0", "", "one.mkv"), mgrIntent("d1", mgrHashA, "1", "", "two.mkv")}
	filter := hiddenDownloadFilter{prefixes: []string{"/data/Show_S1/Secret"}}
	live := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{mgrHashA: managerTorrent(mgrHashA, "Show/S1", "seeding", []streamer.FileInfo{
		mgrFiles(0, "Show/S1/one.mkv", 1, 1, 1), mgrFiles(1, "Show/S1/Secret/two.mkv", 1, 1, 1)})}}
	record := &knownFake{metas: map[string]*streamer.CachedMeta{mgrHashA: {Name: "Show/S1", Files: []streamer.CachedFile{
		{Index: 0, Path: "Show/S1/one.mkv"}, {Index: 1, Path: "Show/S1/Secret/two.mkv"}}}}}
	deps := ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}, Intents: &managerIntentsFake{rows: intents}, Known: record}

	if got, want := mgrIDs(t, deps, filter), []string{"drive:d0", "local:1"}; !slices.Equal(got, want) {
		t.Errorf("not live: shown = %v, want %v", got, want)
	}
	deps.Meta = live
	if got, want := mgrIDs(t, deps, filter), []string{"drive:d0", "local:1:0"}; !slices.Equal(got, want) {
		t.Errorf("live: shown = %v, want %v", got, want)
	}
}

// The files of a whole torrent are listed one by one, but only the torrent's
// own folder used to be judged. The Drive copy of a dropped file goes with it.
func TestManagerFiles_WholeTorrentHiddenSubfolder(t *testing.T) {
	rows := []downloads.Download{{ID: 1, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent,
		Name: "Pack", FilePath: "/data/Renamed", Status: downloads.StatusCompleted}}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{mgrHashA: managerTorrent(mgrHashA, "Pack", "seeding", []streamer.FileInfo{
		mgrFiles(0, "Pack/one.mkv", 1, 1, 1), mgrFiles(1, "Pack/Secret/two.mkv", 1, 1, 1), mgrFiles(2, "Pack/Secrets/three.mkv", 1, 1, 1)})}}
	// A cleaned name on Drive: only the index ties it to the local file.
	intents := []publicationintent.Intent{mgrIntent("d1", mgrHashA, "1", "Pack [aaaaaaaa]/Secret_", "two.mkv")}
	deps := ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}, Meta: meta, Intents: &managerIntentsFake{rows: intents}}

	got := mgrIDs(t, deps, hiddenDownloadFilter{prefixes: []string{"/data/Renamed/Secret"}})
	if want := []string{"local:1:0", "local:1:2"}; !slices.Equal(got, want) {
		t.Errorf("shown = %v, want %v", got, want)
	}
	if got := mgrIDs(t, deps, hiddenDownloadFilter{}); len(got) != 4 {
		t.Errorf("open curtain shows %v, want all 4", got)
	}
}

// What the curtain needs is unknown: no list rather than one that may show a
// hidden file. An account without Drive copies does not depend on it.
func TestManagerFiles_CurtainLookupFailure(t *testing.T) {
	filter := func(*gin.Context, int) (hiddenDownloadFilter, error) {
		return hiddenDownloadFilter{prefixes: []string{"/x"}, curtain: streamer.HiddenCurtain{Names: map[string]bool{"x": true}}}, nil
	}
	down := errors.New("db down")
	intents := &managerIntentsFake{rows: []publicationintent.Intent{mgrIntent("p1", mgrHashA, "0", "", "one.mkv")}}
	cases := []struct {
		name string
		deps ManagerFilesDeps
		amr  string
		want int
	}{
		{"destinations", ManagerFilesDeps{Intents: intents, Destinations: managerDestsFake{err: down}}, "", http.StatusInternalServerError},
		{"names", ManagerFilesDeps{Intents: intents, Known: &knownFake{err: down}}, "", http.StatusInternalServerError},
		{"no publications", ManagerFilesDeps{Destinations: managerDestsFake{err: down}}, "", http.StatusOK},
		{"paired device", ManagerFilesDeps{Intents: intents, Destinations: managerDestsFake{err: down}}, auth.AMRDevice, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.deps.Hidden = filter
			if w := managerGet(managerTestRouter(tc.deps, &auth.Claims{UserID: 1, Role: auth.RoleUser, AMR: tc.amr}), ""); w.Code != tc.want {
				t.Errorf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// A pack of many files is looked up once, not once per file or per page.
func TestManagerFiles_CurtainLooksUpEachTorrentOnce(t *testing.T) {
	rows := make([]publicationintent.Intent, 3*managerIntentsPageSize)
	for i := range rows {
		rows[i] = mgrIntent(fmt.Sprintf("p%06d", i), mgrHashB, strconv.Itoa(i), "Big [bbbbbbbb]", "f.mkv")
	}
	known := packOnRecord()
	mgrIDs(t, ManagerFilesDeps{Intents: &managerIntentsFake{rows: rows}, Known: known},
		hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{"x": true}}})
	if known.lookups != 1 {
		t.Errorf("lookups = %d for one torrent, want 1", known.lookups)
	}
}
