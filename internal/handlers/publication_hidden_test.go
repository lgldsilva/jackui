package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// identitiesFake lists intents, counting the calls.
type identitiesFake struct {
	list  []publicationintent.Intent
	err   error
	calls int
}

func (f *identitiesFake) OwnerIdentities(_ context.Context, _ int64, hash string) ([]publicationintent.Intent, error) {
	f.calls++
	out := []publicationintent.Intent{}
	for _, in := range f.list {
		if hash == "" || in.AssetVersion == hash {
			out = append(out, in)
		}
	}
	return out, f.err
}

func curtainRouter(d PublicationUserDeps, filter hiddenDownloadFilter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	d.Publisher, d.Destinations = &fakePublisher{}, fakeGranted{}
	d.UserOf = func(*gin.Context) (int64, bool) { return 5, true }
	d.Curtain.Hidden = func(*gin.Context, int) (hiddenDownloadFilter, error) { return filter, nil }
	RegisterPublicationUser(r.Group("/api"), d)
	return r
}

// The Drive listings used to skip the curtain. Run on the real store: what is
// hidden must be missing from the counts, sums and pages too.
func TestPublicationListingsHonourTheCurtain(t *testing.T) {
	store, err := publicationintent.NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	const packA, packB = "Pack [aaaaaaaa]", "Other [bbbbbbbb]"
	for _, in := range []publicationintent.Intent{
		mgrIntent("a0", mgrHashA, "0", packA, "one.mkv"), mgrIntent("a1", mgrHashA, "1", packA+"/Extras", "two.mkv"),
		mgrIntent("b0", mgrHashB, "0", packB, "three.mkv"), mgrIntent("b1", mgrHashB, "1", packB, "four.mkv"),
		mgrIntent("s0", mgrHashB, "7", "", "Alone.mkv"),
	} {
		stagePublication(t, store, in)
	}
	names := func(n string) hiddenDownloadFilter {
		return hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{n: true}}}
	}
	extras := []downloads.Download{{ID: 1, UserID: 5, InfoHash: mgrHashA, FileIndex: 1, Name: "Pack", FilePath: "/data/secret/two.mkv", Status: downloads.StatusCompleted}}

	cases := []struct {
		name   string
		filter hiddenDownloadFilter
		rows   []downloads.Download
		packs  map[string]int // folder: files counted
		files  []string       // of pack A
		alone  []string
		all    int
	}{
		{name: "open curtain", packs: map[string]int{packA: 2, packB: 2}, files: []string{"a0", "a1"}, alone: []string{"s0"}, all: 5},
		{name: "torrent by name", filter: names("pack"), packs: map[string]int{packB: 2}, files: []string{}, alone: []string{"s0"}, all: 3},
		{name: "torrent by hash", filter: hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Hashes: map[string]bool{mgrHashB: true}}},
			packs: map[string]int{packA: 2}, files: []string{"a0", "a1"}, alone: []string{}, all: 2},
		{name: "one file of a pack, by its local copy", filter: hiddenDownloadFilter{prefixes: []string{"/data/secret"}}, rows: extras,
			packs: map[string]int{packA: 1, packB: 2}, files: []string{"a0"}, alone: []string{"s0"}, all: 4},
		{name: "torrent by name, download under another label", filter: names("pack"), packs: map[string]int{packB: 2}, files: []string{}, alone: []string{"s0"}, all: 3,
			rows: []downloads.Download{{ID: 1, UserID: 5, InfoHash: mgrHashA, FileIndex: 0, Name: "Label", FilePath: "/old/one.mkv", Status: downloads.StatusPaused}}},
		{name: "folder on the Drive mount", filter: hiddenDownloadFilter{prefixes: []string{"/mnt/drive/Movies/" + packA}},
			packs: map[string]int{packB: 2}, files: []string{}, alone: []string{"s0"}, all: 3},
		{name: "loose file on the Drive mount", filter: hiddenDownloadFilter{prefixes: []string{"/mnt/drive/Movies/Alone.mkv"}},
			packs: map[string]int{packA: 2, packB: 2}, files: []string{"a0", "a1"}, alone: []string{}, all: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := curtainRouter(PublicationUserDeps{Intents: store, Packs: store, Curtain: PublicationCurtain{Intents: store,
				Downloads: &managerRowsFake{rows: tc.rows}, Destinations: managerDestsFake{}, Known: packOnRecord()}}, tc.filter)
			got := map[string]int{}
			for _, p := range getList(t, r, "/api/publication/packs") {
				got[p["folder"].(string)] = int(p["total"].(float64))
				if p["totalBytes"] != p["total"].(float64)*10 {
					t.Errorf("bytes %v of %v files", p["totalBytes"], p["total"])
				}
			}
			if len(got) != len(tc.packs) || got[packA] != tc.packs[packA] || got[packB] != tc.packs[packB] {
				t.Errorf("packs = %v, want %v", got, tc.packs)
			}
			page := "/api/publication/packs/" + mgrHashA + "/intents?accountId=acc&logicalId=movies"
			if ids := idsOf(getList(t, r, page)); !slices.Equal(ids, tc.files) {
				t.Errorf("pack files = %v, want %v", ids, tc.files)
			}
			if ids := idsOf(getList(t, r, "/api/publication/intents?standalone=1")); !slices.Equal(ids, tc.alone) {
				t.Errorf("standalone = %v, want %v", ids, tc.alone)
			}
			code, body := call(t, r, http.MethodPost, "/api/publication/files/lookup", `{"infoHashes":["`+mgrHashA+`","`+mgrHashB+`"]}`)
			if n := strings.Count(body, "assetId"); code != http.StatusOK || n != tc.all {
				t.Errorf("lookup = %d with %d files, want %d", code, n, tc.all)
			}
			if n := len(getList(t, r, "/api/publication/intents")); n != tc.all {
				t.Errorf("all = %d, want %d", n, tc.all)
			}
		})
	}
}

// What the curtain needs is unknown: no list rather than one that may show a
// hidden item. With nothing hidden, nothing is looked up.
func TestPublicationCurtainLookupFailure(t *testing.T) {
	down := errors.New("db down")
	some := []publicationintent.Intent{mgrIntent("a0", mgrHashA, "0", "", "one.mkv")}
	filter := hiddenDownloadFilter{prefixes: []string{"/x"}, curtain: streamer.HiddenCurtain{Names: map[string]bool{"x": true}}}
	paths := []string{"/api/publication/packs", "/api/publication/packs/" + mgrHashA + "/intents?accountId=a&logicalId=l", "/api/publication/intents"}
	for name, curtain := range map[string]PublicationCurtain{
		"publications": {Intents: &identitiesFake{err: down}},
		"destinations": {Intents: &identitiesFake{list: some}, Destinations: managerDestsFake{err: down}},
		"names":        {Intents: &identitiesFake{list: some}, Known: &knownFake{err: down}},
		"downloads":    {Intents: &identitiesFake{list: some}, Downloads: failingRows{down}},
	} {
		r := curtainRouter(PublicationUserDeps{Intents: &fakeOwnerIntents{}, Packs: &fakePacks{}, Curtain: curtain}, filter)
		for _, path := range paths {
			if code, _ := call(t, r, http.MethodGet, path, ""); code != http.StatusInternalServerError {
				t.Errorf("%s down: %s = %d, want 500", name, path, code)
			}
		}
	}
	idle := &identitiesFake{err: down}
	r := curtainRouter(PublicationUserDeps{Intents: &fakeOwnerIntents{}, Packs: &fakePacks{}, Curtain: PublicationCurtain{Intents: idle}}, hiddenDownloadFilter{})
	if code, _ := call(t, r, http.MethodGet, paths[0], ""); code != http.StatusOK || idle.calls != 0 {
		t.Errorf("nothing hidden: %d after %d lookups", code, idle.calls)
	}
}

type failingRows struct{ err error }

func (f failingRows) OwnerRowsAfter(context.Context, int, int64, int) ([]downloads.Download, error) {
	return nil, f.err
}

func getList(t *testing.T, r *gin.Engine, path string) []map[string]any {
	t.Helper()
	code, body := call(t, r, http.MethodGet, path, "")
	var out []map[string]any
	if err := json.Unmarshal([]byte(body), &out); code != http.StatusOK || err != nil {
		t.Fatalf("%s: %d %s", path, code, body)
	}
	return out
}

func idsOf(list []map[string]any) []string {
	ids := []string{}
	for _, it := range list {
		ids = append(ids, it["id"].(string))
	}
	slices.Sort(ids)
	return ids
}

// stagePublication stores in as one staged file of 10 bytes of user 5.
func stagePublication(t *testing.T, store *publicationintent.Store, in publicationintent.Intent) {
	t.Helper()
	index, err := strconv.Atoi(in.SourcePath[strings.LastIndex(in.SourcePath, "/")+1:])
	if err != nil {
		t.Fatal(err)
	}
	in.State, in.OwnerID, in.IdempotencyKey, in.SourceNodeID = "", 5, "key-"+in.ID, "node"
	in.AssetID = "torrent:" + in.AssetVersion + ":" + strconv.Itoa(index)
	in.ContentSize, in.DigestAlgorithm, in.ContentDigest = 10, "sha256", strings.Repeat("0", 64)
	in.EvidenceMode = publicationintent.EvidenceTorrentV1Pieces
	in.Origin = &publicationintent.OriginIdentity{InfoHash: in.AssetVersion, FileIndex: index, Offset: int64(index) * 10, Length: 10}
	if _, err := store.Create(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

// createsAfter is the store, with one more hidden file published right after the
// curtain looked at what there is.
type createsAfter struct {
	*publicationintent.Store
	then func()
}

func (s createsAfter) OwnerIdentities(ctx context.Context, owner int64, hash string) ([]publicationintent.Intent, error) {
	list, err := s.Store.OwnerIdentities(ctx, owner, hash)
	s.then()
	return list, err
}

func TestPublicationCreatedWhileListingStaysOut(t *testing.T) {
	filter := hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Hashes: map[string]bool{mgrHashA: true}}}
	for _, path := range []string{"/api/publication/packs", "/api/publication/packs/" + mgrHashA + "/intents?accountId=acc&logicalId=movies", "/api/publication/intents"} {
		store, err := publicationintent.NewPostgresStore(dbtest.NewIsolatedDB(t))
		if err != nil {
			t.Fatal(err)
		}
		r := curtainRouter(PublicationUserDeps{Intents: store, Packs: store, Curtain: PublicationCurtain{Intents: createsAfter{store, func() {
			stagePublication(t, store, mgrIntent("late", mgrHashA, "0", "Pack [aaaaaaaa]", "one.mkv"))
		}}}}, filter)
		if list := getList(t, r, path); len(list) != 0 {
			t.Errorf("%s shows %v", path, list)
		}
	}
}
