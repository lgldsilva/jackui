package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ── fakes ──────────────────────────────────────────────────────────────────

// managerRowsFake pages download rows like downloads.OwnerRowsAfter: rows
// after afterID (by ascending id), at most limit, recording the user it saw.
type managerRowsFake struct {
	rows    []downloads.Download
	userIDs []int
	err     error
	// stuck simulates a source whose keyset never advances: it answers
	// every request with a full page of the same row.
	stuck bool
}

func (f *managerRowsFake) OwnerRowsAfter(ctx context.Context, userID int, afterID int64, limit int) ([]downloads.Download, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.userIDs = append(f.userIDs, userID)
	if f.stuck {
		page := make([]downloads.Download, limit)
		for i := range page {
			page[i] = f.rows[0]
		}
		return page, nil
	}
	out := []downloads.Download{}
	for _, d := range f.rows {
		if int64(d.ID) > afterID {
			out = append(out, d)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// managerIntentsFake pages intents like publicationintent.OwnerRowsAfter.
type managerIntentsFake struct {
	archived []publicationintent.Intent // told by OwnerIdentities alone
	unseen   int                        // last rows created after OwnerIdentities
	rows     []publicationintent.Intent
	owners   []int64
	err      error
	// stuck simulates a source whose keyset never advances.
	stuck bool
}

func (f *managerIntentsFake) OwnerRowsAfter(ctx context.Context, owner int64, afterID string, limit int) ([]publicationintent.Intent, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.owners = append(f.owners, owner)
	if f.stuck {
		page := make([]publicationintent.Intent, limit)
		for i := range page {
			page[i] = f.rows[0]
		}
		return page, nil
	}
	out := []publicationintent.Intent{}
	for _, in := range f.rows {
		if in.ID > afterID {
			out = append(out, in)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *managerIntentsFake) OwnerIdentities(context.Context, int64, string) ([]publicationintent.Intent, error) {
	return slices.Concat(f.rows[:len(f.rows)-f.unseen], f.archived), f.err
}

// managerFavoritesFake is the favorites listing the manager consumes.
type managerFavoritesFake struct {
	rows    []streamer.Favorite
	userIDs []int
	flags   [][2]bool
	err     error
}

func (f *managerFavoritesFake) List(ctx context.Context, userID int, includeAll, includeHidden bool) ([]streamer.Favorite, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.userIDs = append(f.userIDs, userID)
	f.flags = append(f.flags, [2]bool{includeAll, includeHidden})
	return f.rows, nil
}

// managerMetaFake answers live torrent metadata, counting lookups so the
// no-N+1 regression can assert one lookup per UNIQUE hash.
type managerMetaFake struct {
	byHash  map[string]*streamer.TorrentInfo
	lookups []string
}

func (f *managerMetaFake) Info(infoHash string) (*streamer.TorrentInfo, bool) {
	f.lookups = append(f.lookups, infoHash)
	info, ok := f.byHash[strings.ToLower(infoHash)]
	return info, ok
}

// managerProgressFake is the publication progress dependency: live bytes
// read and upload rate per intent id.
type managerProgressFake struct {
	bytes map[string]int64
	rates map[string]int64
}

func (f *managerProgressFake) BytesRead(intentID string) (int64, bool) {
	n, ok := f.bytes[intentID]
	return n, ok
}

func (f *managerProgressFake) RateBps(intentID string) (int64, bool) {
	n, ok := f.rates[intentID]
	return n, ok
}

func managerTestRouter(deps ManagerFilesDeps, claims *auth.Claims) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if claims != nil {
			c.Set("auth.claims", claims)
		}
		c.Next()
	})
	r.GET("/api/downloads/manager/files", ManagerFilesList(deps))
	return r
}

func managerGet(r *gin.Engine, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/downloads/manager/files"+query, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func managerDecode(t *testing.T, w *httptest.ResponseRecorder) (items []map[string]any, next string, total float64) {
	t.Helper()
	var body struct {
		Items      []map[string]any `json:"items"`
		NextCursor string           `json:"nextCursor"`
		Total      int              `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, w.Body.String())
	}
	return body.Items, body.NextCursor, float64(body.Total)
}

func managerStr(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func managerNum(m map[string]any, key string) float64 {
	v, _ := m[key].(float64)
	return v
}

// managerTorrent builds live metadata for one hash with the given files.
func managerTorrent(hash, name, status string, files []streamer.FileInfo) *streamer.TorrentInfo {
	return &streamer.TorrentInfo{InfoHash: hash, Name: name, Status: status, Files: files}
}

const mgrHashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const mgrHashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const mgrHashC = "cccccccccccccccccccccccccccccccccccccccc"

func mgrFiles(idx int, path string, size, downloaded int64, progress float64) streamer.FileInfo {
	return streamer.FileInfo{Index: idx, Path: path, Size: size, Downloaded: downloaded, Progress: progress}
}

func mgrTime(t *testing.T, at time.Time) *time.Time { return &at }

// ── auth and scoping ───────────────────────────────────────────────────────

func TestManagerFiles_Unauthenticated(t *testing.T) {
	r := managerTestRouter(ManagerFilesDeps{}, nil)
	w := managerGet(r, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestManagerFiles_ScopesEverySourceToTheCurrentUser(t *testing.T) {
	dl := &managerRowsFake{rows: []downloads.Download{{ID: 1, UserID: 7, InfoHash: mgrHashA, FileIndex: 0, Name: "one", FileSize: 10, Status: downloads.StatusCompleted}}}
	favs := &managerFavoritesFake{}
	intents := &managerIntentsFake{}
	r := managerTestRouter(ManagerFilesDeps{Downloads: dl, Favorites: favs, Intents: intents},
		&auth.Claims{UserID: 7, Username: "seven", Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	if len(dl.userIDs) == 0 || dl.userIDs[0] != 7 {
		t.Fatalf("downloads queried with users %v, want 7", dl.userIDs)
	}
	if len(favs.userIDs) == 0 || favs.userIDs[0] != 7 {
		t.Fatalf("favorites queried with users %v, want 7", favs.userIDs)
	}
	for _, fl := range favs.flags {
		if fl[0] || fl[1] {
			t.Fatalf("favorites listed with includeAll=%v includeHidden=%v, want false/false", fl[0], fl[1])
		}
	}
	if len(intents.owners) == 0 || intents.owners[0] != 7 {
		t.Fatalf("intents queried with owners %v, want 7", intents.owners)
	}
}

func TestManagerFiles_NilSourcesAnswerEmpty(t *testing.T) {
	r := managerTestRouter(ManagerFilesDeps{}, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	items, next, total := managerDecode(t, w)
	if len(items) != 0 || total != 0 || next != "" {
		t.Fatalf("want empty page, got items=%d total=%v next=%q", len(items), total, next)
	}
}

func TestManagerFiles_SourceErrorsAreGeneric(t *testing.T) {
	claims := &auth.Claims{UserID: 1, Role: auth.RoleUser}
	for name, deps := range map[string]ManagerFilesDeps{
		"downloads": {Downloads: &managerRowsFake{err: context.Canceled}},
		"favorites": {Favorites: &managerFavoritesFake{err: context.Canceled}},
		"intents":   {Intents: &managerIntentsFake{err: context.Canceled}},
	} {
		r := managerTestRouter(deps, claims)
		w := managerGet(r, "")
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("%s: status = %d, want 500 (body %s)", name, w.Code, w.Body.String())
		}
		// The raw error never crosses the wire — only a generic message.
		if strings.Contains(w.Body.String(), "context canceled") {
			t.Fatalf("%s: raw error leaked: %s", name, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "failed to list files") {
			t.Fatalf("%s: generic message missing: %s", name, w.Body.String())
		}
	}
}

// A source whose keyset never advances (full pages, same rows) must be cut
// off with a 500 instead of looping forever.
func TestManagerFiles_StuckPagingTerminatesWith500(t *testing.T) {
	claims := &auth.Claims{UserID: 1, Role: auth.RoleUser}
	dl := &managerRowsFake{stuck: true, rows: []downloads.Download{{ID: 1, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "a", FileSize: 1, Status: downloads.StatusCompleted}}}
	w := managerGet(managerTestRouter(ManagerFilesDeps{Downloads: dl}, claims), "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("stuck downloads paging: status = %d, want 500", w.Code)
	}
	in := &managerIntentsFake{stuck: true, rows: []publicationintent.Intent{{ID: "pub-1", OwnerID: 1, AssetVersion: mgrHashA, State: publicationintent.Staged, ContentSize: 1, DisplayName: "a"}}}
	w = managerGet(managerTestRouter(ManagerFilesDeps{Intents: in}, claims), "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("stuck intents paging: status = %d, want 500", w.Code)
	}
}

// ── local source ───────────────────────────────────────────────────────────

func TestManagerFiles_LocalWholeTorrentExpandsViaLiveMetadata(t *testing.T) {
	completed := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	row := downloads.Download{ID: 11, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent,
		Name: "Pack", FileSize: 300, BytesDownloaded: 120, Progress: 0.4, Status: downloads.StatusDownloading, CompletedAt: &completed}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Pack", "downloading", []streamer.FileInfo{
			mgrFiles(0, "Pack/one.mkv", 100, 100, 1),
			mgrFiles(1, "Pack/two.mkv", 100, 20, 0.2),
			mgrFiles(2, "Pack/three.mkv", 100, 0, 0),
		}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: []downloads.Download{row}}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s)", w.Code, w.Body.String())
	}
	items, _, total := managerDecode(t, w)
	if total != 3 || len(items) != 3 {
		t.Fatalf("want 3 expanded files, got total=%v items=%d", total, len(items))
	}
	wantNames := []string{"one.mkv", "three.mkv", "two.mkv"} // stable order is by name
	wantIndex := map[string]int{"one.mkv": 0, "two.mkv": 1, "three.mkv": 2}
	for i, it := range items {
		if managerStr(it, "kind") != "local" {
			t.Fatalf("item %d kind = %q, want local", i, managerStr(it, "kind"))
		}
		if managerStr(it, "name") != wantNames[i] {
			t.Fatalf("item %d name = %q, want %q", i, managerStr(it, "name"), wantNames[i])
		}
		idx := wantIndex[managerStr(it, "name")]
		if managerStr(it, "id") != fmt.Sprintf("local:11:%d", idx) {
			t.Fatalf("item %d id = %q, want local:11:%d", i, managerStr(it, "id"), idx)
		}
		if managerNum(it, "fileIndex") != float64(idx) {
			t.Fatalf("item %d fileIndex = %v, want %d", i, it["fileIndex"], idx)
		}
		if managerStr(it, "infoHash") != mgrHashA {
			t.Fatalf("item %d infoHash = %q", i, managerStr(it, "infoHash"))
		}
		if managerNum(it, "downloadId") != 11 {
			t.Fatalf("item %d downloadId = %v", i, it["downloadId"])
		}
		if managerStr(it, "status") != downloads.StatusDownloading {
			t.Fatalf("item %d status = %q", i, managerStr(it, "status"))
		}
		if managerStr(it, "completedAt") != "" {
			t.Fatalf("item %d completedAt = %q, want omitted while still downloading", i, managerStr(it, "completedAt"))
		}
	}
	byName := map[string]map[string]any{}
	for _, it := range items {
		byName[managerStr(it, "name")] = it
	}
	if managerNum(byName["two.mkv"], "size") != 100 || managerNum(byName["two.mkv"], "downloaded") != 20 || managerNum(byName["two.mkv"], "progress") != 0.2 {
		t.Fatalf("two.mkv metrics wrong: %+v", byName["two.mkv"])
	}
}

func TestManagerFiles_LocalWholeTorrentInactiveKeepsSingleFallback(t *testing.T) {
	completed := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	row := downloads.Download{ID: 12, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent,
		Name: "Pack", FileSize: 300, BytesDownloaded: 300, Progress: 1, Status: downloads.StatusCompleted, CompletedAt: &completed}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: []downloads.Download{row}},
		Meta: &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{}}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 {
		t.Fatalf("want single fallback item, got total=%v items=%d", total, len(items))
	}
	it := items[0]
	if managerStr(it, "id") != "local:12" {
		t.Fatalf("fallback id = %q, want local:12", managerStr(it, "id"))
	}
	if managerStr(it, "name") != "Pack" || managerNum(it, "size") != 300 || managerNum(it, "progress") != 1 {
		t.Fatalf("fallback metrics wrong: %+v", it)
	}
	if _, has := it["fileIndex"]; has {
		t.Fatalf("fallback item must not claim a fileIndex: %+v", it)
	}
	if managerStr(it, "completedAt") == "" {
		t.Fatalf("fallback item lost completedAt: %+v", it)
	}
}

func TestManagerFiles_LocalPartialListsOnlyTheSelectedFile(t *testing.T) {
	row := downloads.Download{ID: 13, UserID: 1, InfoHash: mgrHashB, FileIndex: 5,
		Name: "five.mkv", FileSize: 50, BytesDownloaded: 25, Progress: 0.5, Status: downloads.StatusDownloading}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashB: managerTorrent(mgrHashB, "Pack", "downloading", []streamer.FileInfo{
			mgrFiles(4, "Pack/four.mkv", 10, 10, 1), mgrFiles(5, "Pack/five.mkv", 50, 25, 0.5),
		}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: []downloads.Download{row}}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 {
		t.Fatalf("want only the selected file, got total=%v items=%d", total, len(items))
	}
	it := items[0]
	if managerStr(it, "id") != "local:13:5" || managerStr(it, "name") != "five.mkv" || managerNum(it, "fileIndex") != 5 {
		t.Fatalf("partial item wrong: %+v", it)
	}
}

// Two selected files downloaded from the SAME batch share the row's batch
// title (d.Name): the listing must show each file's own basename instead
// (FilePath's last component, Windows separators tolerated), keeping the
// right index and id, and never leaking a path. A row without a usable
// FilePath keeps its stored name.
func TestManagerFiles_PartialBatchRowsShowDistinctEpisodeNames(t *testing.T) {
	const pack = "GreatPack S01"
	rows := []downloads.Download{
		{ID: 21, UserID: 1, InfoHash: mgrHashB, FileIndex: 1, Name: pack, FilePath: "/data/GreatPack S01/E01.mkv", FileSize: 10, Status: downloads.StatusCompleted},
		{ID: 22, UserID: 1, InfoHash: mgrHashB, FileIndex: 2, Name: pack, FilePath: `C:\data\GreatPack S01\E02.mkv`, FileSize: 20, Status: downloads.StatusDownloading},
		{ID: 23, UserID: 1, InfoHash: mgrHashB, FileIndex: 3, Name: pack, FileSize: 30, Status: downloads.StatusQueued},
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 3 || len(items) != 3 {
		t.Fatalf("want 3 items, got total=%v items=%d", total, len(items))
	}
	wantIdx := map[string]int{"local:21:1": 1, "local:22:2": 2, "local:23:3": 3}
	wantName := map[string]string{"local:21:1": "E01.mkv", "local:22:2": "E02.mkv", "local:23:3": pack}
	seen := map[string]bool{}
	for _, it := range items {
		id := managerStr(it, "id")
		name := managerStr(it, "name")
		if wantName[id] == "" {
			t.Fatalf("unexpected item %q (%+v)", id, it)
		}
		if name != wantName[id] {
			t.Fatalf("%s name = %q, want %q", id, name, wantName[id])
		}
		if managerNum(it, "fileIndex") != float64(wantIdx[id]) {
			t.Fatalf("%s fileIndex = %v, want %d", id, it["fileIndex"], wantIdx[id])
		}
		if strings.ContainsAny(name, "/\\") {
			t.Fatalf("%s leaked a path in its name %q", id, name)
		}
		seen[name] = true
	}
	if len(seen) != 3 {
		t.Fatalf("batch rows must surface distinct names, got %v", seen)
	}
}

// Searching by the episode basename finds exactly the selected file's item,
// with its own index and id — searching by the shared batch title still
// works, and both partial rows come back distinct.
func TestManagerFiles_PartialSearchMatchesEpisodeBasename(t *testing.T) {
	const pack = "Batch Show"
	rows := []downloads.Download{
		{ID: 31, UserID: 1, InfoHash: mgrHashB, FileIndex: 4, Name: pack, FilePath: "/data/Batch Show/Batch Show - S01E04.mkv", FileSize: 10, Status: downloads.StatusCompleted},
		{ID: 32, UserID: 1, InfoHash: mgrHashB, FileIndex: 7, Name: pack, FilePath: "/data/Batch Show/Batch Show - S01E07.mkv", FileSize: 20, Status: downloads.StatusCompleted},
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})

	w := managerGet(r, "?search="+url.QueryEscape("s01e07"))
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 {
		t.Fatalf("search by episode basename must hit one item, got total=%v items=%d", total, len(items))
	}
	if managerStr(items[0], "id") != "local:32:7" || managerStr(items[0], "name") != "Batch Show - S01E07.mkv" || managerNum(items[0], "fileIndex") != 7 {
		t.Fatalf("search hit the wrong item: %+v", items[0])
	}

	w = managerGet(r, "?search="+url.QueryEscape("batch show"))
	items, _, total = managerDecode(t, w)
	if total != 2 || len(items) != 2 {
		t.Fatalf("search by batch title must hit both rows, got total=%v items=%d", total, len(items))
	}
	if managerStr(items[0], "id") == managerStr(items[1], "id") || managerStr(items[0], "name") == managerStr(items[1], "name") {
		t.Fatalf("batch rows must stay distinct: %+v", items)
	}
}

func TestManagerFiles_LocalAutoSentinelFallsBack(t *testing.T) {
	row := downloads.Download{ID: 14, UserID: 1, InfoHash: mgrHashB, FileIndex: downloads.FileIndexAuto,
		Name: "best.mkv", FileSize: 80, Status: downloads.StatusQueued}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashB: managerTorrent(mgrHashB, "Pack", "downloading", []streamer.FileInfo{mgrFiles(0, "Pack/x.mkv", 80, 0, 0)}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: []downloads.Download{row}}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "id") != "local:14" {
		t.Fatalf("auto sentinel must keep a single fallback row: total=%v items=%+v", total, items)
	}
}

func TestManagerFiles_LocalExcludesSeedOnlyAndArchivedRows(t *testing.T) {
	at := mgrTime(t, time.Now())
	rows := []downloads.Download{
		{ID: 21, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "plain.mkv", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 22, UserID: 1, InfoHash: mgrHashB, FileIndex: 0, Name: "seedonly.mkv", FileSize: 1, Status: downloads.StatusCompleted, KeepSeeding: true},
		{ID: 23, UserID: 1, InfoHash: mgrHashC, FileIndex: 0, Name: "archived.mkv", FileSize: 1, Status: downloads.StatusCompleted, ArchivedAt: at},
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "name") != "plain.mkv" {
		t.Fatalf("seed-only and archived rows must be excluded: total=%v items=%+v", total, items)
	}
}

func TestManagerFiles_LocalHonoursTheHiddenCurtain(t *testing.T) {
	rows := []downloads.Download{
		{ID: 31, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "visible.mkv", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 32, UserID: 1, InfoHash: mgrHashB, FileIndex: 0, Name: "secret.mkv", FileSize: 1, Status: downloads.StatusCompleted},
	}
	hidden := func(*gin.Context, int) (hiddenDownloadFilter, error) {
		return hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Hashes: map[string]bool{mgrHashB: true}}}, nil
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}, Hidden: hidden},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "name") != "visible.mkv" {
		t.Fatalf("hidden-curtain download leaked: total=%v items=%+v", total, items)
	}
}

// The curtain must drop the ROW before whole-torrent expansion (the
// hidden_local_paths prefix and the row's own name only exist on the row),
// and a hidden row still "represents" its hash: the same torrent must not
// sneak back in as a live stream favourite.
func TestManagerFiles_HiddenRowFilteredBeforeExpansionAndDedupePreserved(t *testing.T) {
	rows := []downloads.Download{
		{ID: 33, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent,
			Name: "Hidden Pack", FilePath: "/mnt/secret/Hidden Pack", FileSize: 200, Status: downloads.StatusCompleted},
	}
	favs := []streamer.Favorite{{Name: "Hidden Pack", InfoHash: mgrHashA}}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Hidden Pack", "seeding", []streamer.FileInfo{mgrFiles(0, "Hidden Pack/one.mkv", 100, 100, 1)}),
	}}
	hidden := func(*gin.Context, int) (hiddenDownloadFilter, error) {
		return hiddenDownloadFilter{prefixes: []string{"/mnt/secret"}}, nil
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}, Favorites: &managerFavoritesFake{rows: favs}, Meta: meta, Hidden: hidden},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 0 || len(items) != 0 {
		t.Fatalf("hidden row expanded and/or its stream favourite re-exposed the content: total=%v items=%+v", total, items)
	}
}

// Two favourites of the SAME torrent must yield one expansion, not two.
func TestManagerFiles_StreamFavoritesOfTheSameHashAreDeduplicated(t *testing.T) {
	favs := []streamer.Favorite{
		{Name: "Pack", InfoHash: mgrHashA},
		{Name: "Pack (dupe)", InfoHash: strings.ToUpper(mgrHashA)},
	}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Pack", "seeding", []streamer.FileInfo{mgrFiles(0, "Pack/one.mkv", 10, 10, 1)}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Favorites: &managerFavoritesFake{rows: favs}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "id") != "stream:"+mgrHashA+":0" {
		t.Fatalf("same-hash favourites double-listed: total=%v items=%+v", total, items)
	}
}

// ── stream source ──────────────────────────────────────────────────────────

func TestManagerFiles_StreamExpandsOnlyLiveFavorites(t *testing.T) {
	favs := []streamer.Favorite{
		{Name: "Pack", InfoHash: mgrHashA, TotalSize: 200},
		{Name: "Old Movie", InfoHash: mgrHashB, TotalSize: 90}, // not live: skipped
		{Name: "no hash", InfoHash: "", TotalSize: 5},          // no identity: skipped
	}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Pack", "seeding", []streamer.FileInfo{
			mgrFiles(0, "Pack/a.mkv", 100, 100, 1),
			mgrFiles(1, "Pack/b.mkv", 100, 40, 0.4),
		}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Favorites: &managerFavoritesFake{rows: favs}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s)", w.Code, w.Body.String())
	}
	items, _, total := managerDecode(t, w)
	if total != 2 || len(items) != 2 {
		t.Fatalf("want 2 expanded stream files only (inactive/hash-less favourites skipped), got total=%v items=%d", total, len(items))
	}
	for _, it := range items {
		if managerStr(it, "kind") != "stream" {
			t.Fatalf("stream item kind = %q: %+v", managerStr(it, "kind"), it)
		}
		if managerStr(it, "infoHash") != mgrHashA {
			t.Fatalf("inactive favourite leaked into the listing: %+v", it)
		}
	}
	a, b := items[0], items[1]
	if managerStr(a, "id") != "stream:"+mgrHashA+":0" || managerStr(a, "name") != "a.mkv" || managerStr(a, "status") != "seeding" {
		t.Fatalf("expanded stream file wrong: %+v", a)
	}
	if managerStr(b, "id") != "stream:"+mgrHashA+":1" || managerNum(b, "downloaded") != 40 || managerNum(b, "progress") != 0.4 {
		t.Fatalf("expanded stream file wrong: %+v", b)
	}
}

// The hidden curtain also guards the stream source: a favourite hidden BY
// NAME (hash or not) never expands, live or not.
func TestManagerFiles_StreamCurtainHidesByName(t *testing.T) {
	favs := []streamer.Favorite{
		{Name: "Public Pack", InfoHash: mgrHashA},
		{Name: "Hidden Torrent", InfoHash: mgrHashB},
		{Name: "Hidden NoHash", InfoHash: ""},
	}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Public Pack", "seeding", []streamer.FileInfo{mgrFiles(0, "Public Pack/one.mkv", 10, 10, 1)}),
		mgrHashB: managerTorrent(mgrHashB, "Hidden Torrent", "seeding", []streamer.FileInfo{mgrFiles(0, "Hidden Torrent/one.mkv", 10, 10, 1)}),
	}}
	hidden := func(*gin.Context, int) (hiddenDownloadFilter, error) {
		return hiddenDownloadFilter{curtain: streamer.HiddenCurtain{Names: map[string]bool{"hidden torrent": true, "hidden nohash": true}}}, nil
	}
	r := managerTestRouter(ManagerFilesDeps{Favorites: &managerFavoritesFake{rows: favs}, Meta: meta, Hidden: hidden},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "infoHash") != mgrHashA {
		t.Fatalf("curtain-hidden favourites leaked: total=%v items=%+v", total, items)
	}
}

func TestManagerFiles_StreamDedupedAgainstLocalAndDrive(t *testing.T) {
	rows := []downloads.Download{{ID: 41, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "have-local.mkv", FileSize: 1, Status: downloads.StatusCompleted}}
	favs := []streamer.Favorite{
		{Name: "Also Local", InfoHash: mgrHashA},
		{Name: "Also Drive", InfoHash: mgrHashB},
		{Name: "Stream Only", InfoHash: mgrHashC},
	}
	intents := []publicationintent.Intent{{ID: "pub-1", OwnerID: 1, AssetVersion: mgrHashB, State: publicationintent.RemoteVerified, ContentSize: 2, DisplayName: "have-drive.mkv"}}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashC: managerTorrent(mgrHashC, "Stream Only", "downloading", []streamer.FileInfo{mgrFiles(0, "Stream Only/only.mkv", 7, 7, 1)}),
	}}
	r := managerTestRouter(ManagerFilesDeps{
		Downloads: &managerRowsFake{rows: rows},
		Favorites: &managerFavoritesFake{rows: favs},
		Intents:   &managerIntentsFake{rows: intents},
		Meta:      meta,
	}, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	var streamHashes []string
	for _, it := range items {
		if managerStr(it, "kind") == "stream" {
			streamHashes = append(streamHashes, managerStr(it, "infoHash"))
		}
	}
	if len(streamHashes) != 1 || streamHashes[0] != mgrHashC {
		t.Fatalf("streams must be deduped against local/drive hashes: streams=%v (total=%v)", streamHashes, total)
	}
}

// ── drive source ───────────────────────────────────────────────────────────

func TestManagerFiles_DriveItemsCarryPackMatchingAndNoSecrets(t *testing.T) {
	verified := time.Date(2026, 7, 2, 9, 30, 0, 0, time.UTC)
	intents := []publicationintent.Intent{
		{ID: "pub-77", OwnerID: 1, AssetVersion: mgrHashA, DestinationID: "logical-dest", TargetAccountID: "acct-1",
			ContentSize: 1234, State: publicationintent.RemoteVerified, DisplayName: "movie.mkv",
			Verification: &publicationintent.Verification{VerifiedAt: verified}, SourcePath: "/secret/source/path"},
		{ID: "pub-78", OwnerID: 1, AssetVersion: mgrHashA, DestinationID: "logical-dest", TargetAccountID: "acct-1",
			ContentSize: 50, State: publicationintent.Publishing, DisplayName: "part.mkv", RemoteDir: "Pack [aaaaaaaa]/sub"},
		{ID: "pub-79", OwnerID: 1, AssetVersion: mgrHashC, DestinationID: "logical-dest", TargetAccountID: "acct-1",
			ContentSize: 9, State: publicationintent.RemoteVerified, DisplayName: "archived.mkv", ArchivedAt: mgrTime(t, time.Now())},
	}
	r := managerTestRouter(ManagerFilesDeps{Intents: &managerIntentsFake{rows: intents}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s)", w.Code, w.Body.String())
	}
	items, _, total := managerDecode(t, w)
	if total != 2 || len(items) != 2 {
		t.Fatalf("want 2 drive items (archived excluded), got total=%v items=%d", total, len(items))
	}
	first := items[0]
	if managerStr(first, "kind") != "drive" || managerStr(first, "id") != "drive:pub-77" || managerStr(first, "publicationId") != "pub-77" {
		t.Fatalf("drive item identity wrong: %+v", first)
	}
	if managerStr(first, "accountId") != "acct-1" || managerStr(first, "logicalId") != "logical-dest" || managerStr(first, "infoHash") != mgrHashA {
		t.Fatalf("drive pack-matching fields wrong: %+v", first)
	}
	if managerStr(first, "name") != "movie.mkv" || managerNum(first, "size") != 1234 || managerStr(first, "status") != "remote_verified" {
		t.Fatalf("drive item fields wrong: %+v", first)
	}
	if managerStr(first, "completedAt") != verified.Format(time.RFC3339) {
		t.Fatalf("drive completedAt = %q, want %q", managerStr(first, "completedAt"), verified.Format(time.RFC3339))
	}
	second := items[1]
	if managerStr(second, "name") != "part.mkv" || managerStr(second, "completedAt") != "" {
		t.Fatalf("unverified drive item wrong: %+v", second)
	}
	// No raw secrets may leak into the JSON.
	for _, banned := range []string{"sourcePath", "magnet", "assetId", "remote", "remoteDir", "object"} {
		for _, it := range items {
			if _, has := it[banned]; has {
				t.Fatalf("drive item leaked %q: %+v", banned, it)
			}
		}
	}
}

// Drive items report the live upload counters of a RUNNING publication
// (progressBytes/rateBps, ETA client-side) and progress 1 once verified;
// finished-but-not-verified states carry neither.
func TestManagerFiles_DriveProgressAndRate(t *testing.T) {
	intents := []publicationintent.Intent{
		{ID: "pub-run", OwnerID: 1, AssetVersion: mgrHashA, State: publicationintent.Publishing, ContentSize: 100, DisplayName: "running.mkv"},
		{ID: "pub-ok", OwnerID: 1, AssetVersion: mgrHashA, State: publicationintent.RemoteVerified, ContentSize: 100, DisplayName: "verified.mkv"},
		{ID: "pub-ko", OwnerID: 1, AssetVersion: mgrHashA, State: publicationintent.Failed, ContentSize: 100, DisplayName: "failed.mkv"},
	}
	progress := &managerProgressFake{bytes: map[string]int64{"pub-run": 40}, rates: map[string]int64{"pub-run": 10}}
	r := managerTestRouter(ManagerFilesDeps{Intents: &managerIntentsFake{rows: intents}, Progress: progress},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 3 || len(items) != 3 {
		t.Fatalf("want 3 drive items, got total=%v items=%d", total, len(items))
	}
	byName := map[string]map[string]any{}
	for _, it := range items {
		byName[managerStr(it, "name")] = it
	}
	run := byName["running.mkv"]
	if managerNum(run, "progressBytes") != 40 || managerNum(run, "rateBps") != 10 {
		t.Fatalf("running publication must carry live counters: %+v", run)
	}
	if managerNum(run, "progress") != 0 {
		t.Fatalf("running publication must not claim progress: %+v", run)
	}
	ok := byName["verified.mkv"]
	if managerNum(ok, "progress") != 1 || managerNum(ok, "progressBytes") != 0 || managerNum(ok, "rateBps") != 0 {
		t.Fatalf("verified publication must report progress 1 and no live counters: %+v", ok)
	}
	ko := byName["failed.mkv"]
	if managerNum(ko, "progress") != 0 || managerNum(ko, "progressBytes") != 0 || managerNum(ko, "rateBps") != 0 {
		t.Fatalf("failed publication must carry no counters: %+v", ko)
	}
}

// ── search, ordering, pagination ───────────────────────────────────────────

func managerMixedDeps() (ManagerFilesDeps, *managerMetaFake) {
	rows := []downloads.Download{
		{ID: 51, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "alpha.mkv", FileSize: 10, Status: downloads.StatusCompleted},
		{ID: 52, UserID: 1, InfoHash: mgrHashB, FileIndex: 0, Name: "beta.mp4", FileSize: 20, Status: downloads.StatusCompleted},
	}
	favs := []streamer.Favorite{{Name: "gamma stream", InfoHash: mgrHashC}}
	intents := []publicationintent.Intent{{ID: "pub-90", OwnerID: 1, AssetVersion: mgrHashA, State: publicationintent.RemoteVerified, DisplayName: "delta drive.mkv", ContentSize: 5}}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashC: managerTorrent(mgrHashC, "gamma stream", "seeding", []streamer.FileInfo{mgrFiles(0, "gamma stream/one.mkv", 5, 5, 1)}),
	}}
	return ManagerFilesDeps{
		Downloads: &managerRowsFake{rows: rows},
		Favorites: &managerFavoritesFake{rows: favs},
		Intents:   &managerIntentsFake{rows: intents},
		Meta:      meta,
	}, meta
}

// ── per-source permissions (the access middleware's decision, no new DB
// queries) ──────────────────────────────────────────────────────────────────

// managerPolicyRouter is the test router carrying the access middleware's
// active decision in the context — what access.Enforce publishes once the
// policy is active (internal/access/http.go). perms == nil models the policy
// being OFF: nothing is published and the legacy rules are in force.
func managerPolicyRouter(deps ManagerFilesDeps, claims *auth.Claims, perms map[string]bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if claims != nil {
			c.Set("auth.claims", claims)
		}
		if perms != nil {
			c.Set("access.permissions", perms)
		}
		c.Next()
	})
	r.GET("/api/downloads/manager/files", ManagerFilesList(deps))
	return r
}

// managerGrants builds a policy decision granting every operation except the
// named denials.
func managerGrants(deny ...string) map[string]bool {
	denied := map[string]bool{}
	for _, k := range deny {
		denied[k] = true
	}
	perms := make(map[string]bool, len(access.Keys))
	for _, k := range access.Keys {
		perms[k] = !denied[k]
	}
	return perms
}

func managerKindCount(items []map[string]any, kind string) int {
	n := 0
	for _, it := range items {
		if managerStr(it, "kind") == kind {
			n++
		}
	}
	return n
}

// A paired-device token must never see drive items: GET /publication/intents
// denies AMRDevice, so the manager denies them too — explicitly, without even
// looking the intents up. The caller's own local rows survive.
func TestManagerFiles_DeviceTokenGetsNoDriveItems(t *testing.T) {
	deps, _ := managerMixedDeps()
	intents := deps.Intents.(*managerIntentsFake)
	// Drive is granted in the decision: the guard must hold regardless of it.
	r := managerPolicyRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser, AMR: auth.AMRDevice}, managerGrants())
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if managerKindCount(items, managerKindDrive) != 0 {
		t.Fatalf("a device token must not see drive items: %+v", items)
	}
	if len(intents.owners) != 0 {
		t.Fatalf("intents must not be looked up for a device token: %v", intents.owners)
	}
	// The stream favourite is a device-permitted source (lists): it stays.
	if managerKindCount(items, managerKindLocal) != 2 || managerKindCount(items, managerKindStream) != 1 || total != 3 {
		t.Fatalf("local and stream data must survive the device guard: total=%v items=%+v", total, items)
	}
}

// An interactive account whose active policy denies drive gets the same
// answer GET /publication/intents gives — no drive items, no intents lookup —
// and keeps its local rows.
func TestManagerFiles_DriveDeniedByPolicyGetsNoDriveItems(t *testing.T) {
	deps, _ := managerMixedDeps()
	intents := deps.Intents.(*managerIntentsFake)
	r := managerPolicyRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser}, managerGrants(access.Drive))
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if managerKindCount(items, managerKindDrive) != 0 {
		t.Fatalf("drive-denied account must not see drive items: %+v", items)
	}
	if len(intents.owners) != 0 {
		t.Fatalf("intents must not be looked up when drive is denied: %v", intents.owners)
	}
	// Only the drive source is gated: the authorized stream favourite stays.
	if managerKindCount(items, managerKindLocal) != 2 || managerKindCount(items, managerKindStream) != 1 || total != 3 {
		t.Fatalf("local and stream data must survive the drive denial: total=%v items=%+v", total, items)
	}
}

// The favorites source answers to the lists permission, exactly like
// GET /stream/favorites does: denied, the lookup never happens and the local
// and drive sources still answer.
func TestManagerFiles_ListsDeniedSkipsFavorites(t *testing.T) {
	deps, _ := managerMixedDeps()
	favs := deps.Favorites.(*managerFavoritesFake)
	r := managerPolicyRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser}, managerGrants(access.Lists))
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if managerKindCount(items, managerKindStream) != 0 {
		t.Fatalf("lists-denied account must not see stream items: %+v", items)
	}
	if len(favs.userIDs) != 0 {
		t.Fatalf("favorites must not be looked up when lists is denied: %v", favs.userIDs)
	}
	if managerKindCount(items, managerKindLocal) != 2 || managerKindCount(items, managerKindDrive) != 1 || total != 3 {
		t.Fatalf("local and drive data must survive the lists denial: total=%v items=%+v", total, items)
	}
}

// With the active policy granting everything, the listing is exactly what it
// was before the per-source gates: local, drive and stream all present.
func TestManagerFiles_ActivePolicyFullGrantUnchanged(t *testing.T) {
	deps, _ := managerMixedDeps()
	r := managerPolicyRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser}, managerGrants())
	w := managerGet(r, "")
	items, _, total := managerDecode(t, w)
	if total != 4 || managerKindCount(items, managerKindLocal) != 2 ||
		managerKindCount(items, managerKindDrive) != 1 || managerKindCount(items, managerKindStream) != 1 {
		t.Fatalf("full grant must keep every source: total=%v items=%+v", total, items)
	}
}

func TestManagerFiles_SearchRunsBeforePagination(t *testing.T) {
	deps, _ := managerMixedDeps()
	r := managerTestRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "?search=MKV")
	items, _, total := managerDecode(t, w)
	if total != 3 || len(items) != 3 {
		t.Fatalf("search must run before pagination: total=%v items=%d", total, len(items))
	}
	for _, it := range items {
		if !strings.Contains(strings.ToLower(managerStr(it, "name")), "mkv") {
			t.Fatalf("non-matching item returned: %+v", it)
		}
	}
	// Searching by info hash matches too.
	w = managerGet(r, "?search="+mgrHashB[:8])
	items, _, total = managerDecode(t, w)
	if total != 1 || len(items) != 1 || managerStr(items[0], "infoHash") != mgrHashB {
		t.Fatalf("search by infoHash failed: total=%v items=%+v", total, items)
	}
	// A search with no matches yields an empty page, not an error.
	w = managerGet(r, "?search=zzznothing")
	items, _, total = managerDecode(t, w)
	if total != 0 || len(items) != 0 {
		t.Fatalf("empty search must return no items: total=%v items=%d", total, len(items))
	}
}

func TestManagerFiles_StableOrdering(t *testing.T) {
	deps, _ := managerMixedDeps()
	claims := &auth.Claims{UserID: 1, Role: auth.RoleUser}
	r := managerTestRouter(deps, claims)
	var first []map[string]any
	for range 2 {
		w := managerGet(r, "")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		items, _, _ := managerDecode(t, w)
		if first == nil {
			first = items
			continue
		}
		if len(items) != len(first) {
			t.Fatalf("item count changed between calls: %d vs %d", len(items), len(first))
		}
		for i := range items {
			if managerStr(items[i], "id") != managerStr(first[i], "id") {
				t.Fatalf("order unstable: call 2 item %d = %q, call 1 = %q", i, managerStr(items[i], "id"), managerStr(first[i], "id"))
			}
		}
	}
	// kinds grouped (drive < local < stream), names ascending inside a kind.
	var saw []string
	for _, it := range first {
		saw = append(saw, managerStr(it, "kind")+":"+managerStr(it, "name"))
	}
	want := []string{
		"drive:delta drive.mkv",
		"local:alpha.mkv",
		"local:beta.mp4",
		"stream:one.mkv",
	}
	if strings.Join(saw, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %v, want %v", saw, want)
	}
}

func TestManagerFiles_CursorPagination(t *testing.T) {
	rows := []downloads.Download{
		{ID: 61, UserID: 1, InfoHash: mgrHashA, FileIndex: 0, Name: "a", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 62, UserID: 1, InfoHash: mgrHashA, FileIndex: 1, Name: "b", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 63, UserID: 1, InfoHash: mgrHashA, FileIndex: 2, Name: "c", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 64, UserID: 1, InfoHash: mgrHashA, FileIndex: 3, Name: "d", FileSize: 1, Status: downloads.StatusCompleted},
		{ID: 65, UserID: 1, InfoHash: mgrHashA, FileIndex: 4, Name: "e", FileSize: 1, Status: downloads.StatusCompleted},
	}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})

	w := managerGet(r, "?limit=2")
	items, next, total := managerDecode(t, w)
	if total != 5 || len(items) != 2 || next == "" {
		t.Fatalf("page 1 wrong: total=%v items=%d next=%q", total, len(items), next)
	}
	if managerStr(items[0], "name") != "a" || managerStr(items[1], "name") != "b" {
		t.Fatalf("page 1 items wrong: %+v", items)
	}
	seen := []string{managerStr(items[0], "id"), managerStr(items[1], "id")}

	w = managerGet(r, "?limit=2&cursor="+next)
	items, next, total = managerDecode(t, w)
	if len(items) != 2 || total != 5 || next == "" {
		t.Fatalf("page 2 wrong: total=%v items=%d next=%q", total, len(items), next)
	}
	for _, it := range items {
		seen = append(seen, managerStr(it, "id"))
	}

	w = managerGet(r, "?limit=2&cursor="+next)
	items, next, total = managerDecode(t, w)
	if len(items) != 1 || total != 5 || next != "" {
		t.Fatalf("last page wrong: total=%v items=%d next=%q", total, len(items), next)
	}
	seen = append(seen, managerStr(items[0], "id"))

	if len(seen) != 5 {
		t.Fatalf("pagination saw %d ids, want 5: %v", len(seen), seen)
	}
	uniq := map[string]bool{}
	for _, id := range seen {
		if uniq[id] {
			t.Fatalf("duplicate id across pages: %q (%v)", id, seen)
		}
		uniq[id] = true
	}
}

// OpenAPI declares search maxLength 256 in CHARACTERS, not bytes: a search
// of 256 valid multi-byte runes must be accepted, 257 rejected.
func TestManagerFiles_SearchLengthCountsRunesNotBytes(t *testing.T) {
	r := managerTestRouter(ManagerFilesDeps{}, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	if w := managerGet(r, "?search="+url.QueryEscape(strings.Repeat("á", 256))); w.Code != http.StatusOK {
		t.Fatalf("256 UTF-8 runes must be accepted: %d (body %s)", w.Code, w.Body.String())
	}
	if w := managerGet(r, "?search="+url.QueryEscape(strings.Repeat("á", 257))); w.Code != http.StatusBadRequest {
		t.Fatalf("257 UTF-8 runes must be rejected: %d (body %s)", w.Code, w.Body.String())
	}
}

func TestManagerFiles_LimitAndCursorValidation(t *testing.T) {
	r := managerTestRouter(ManagerFilesDeps{}, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	for _, q := range []string{"?limit=0", "?limit=-3", "?limit=abc", "?limit=201", "?cursor=YWJj", "?cursor=LTU=", "?search=" + strings.Repeat("x", 257)} {
		if w := managerGet(r, q); w.Code != http.StatusBadRequest {
			t.Fatalf("query %q: status = %d, want 400 (body %s)", q, w.Code, w.Body.String())
		}
	}
	if w := managerGet(r, "?limit=200"); w.Code != http.StatusOK {
		t.Fatalf("limit=200 must be accepted: %d", w.Code)
	}
}

// The cursor is the last item's SORT KEY, not an offset: a row inserted
// between pages is picked up by the next page instead of being skipped.
func TestManagerFiles_KeysetCursorSurvivesInsertionBeforeNextPage(t *testing.T) {
	row := func(id int, name string) downloads.Download {
		return downloads.Download{ID: id, UserID: 1, InfoHash: mgrHashA, FileIndex: id, Name: name, FileSize: 1, Status: downloads.StatusCompleted}
	}
	fake := &managerRowsFake{rows: []downloads.Download{row(81, "a"), row(82, "b"), row(83, "c"), row(84, "d"), row(85, "e")}}
	claims := &auth.Claims{UserID: 1, Role: auth.RoleUser}
	r := managerTestRouter(ManagerFilesDeps{Downloads: fake}, claims)

	w := managerGet(r, "?limit=2")
	items, next, total := managerDecode(t, w)
	if total != 5 || len(items) != 2 || managerStr(items[0], "name") != "a" || managerStr(items[1], "name") != "b" || next == "" {
		t.Fatalf("page 1 wrong: total=%v items=%d next=%q", total, len(items), next)
	}

	// "bb" sorts between b and c: an offset cursor would skip it forever.
	fake.rows = []downloads.Download{row(81, "a"), row(82, "b"), row(86, "bb"), row(83, "c"), row(84, "d"), row(85, "e")}

	w = managerGet(r, "?limit=3&cursor="+next)
	items, next, total = managerDecode(t, w)
	if total != 6 || len(items) != 3 {
		t.Fatalf("page 2 wrong: total=%v items=%d", total, len(items))
	}
	gotNames := []string{managerStr(items[0], "name"), managerStr(items[1], "name"), managerStr(items[2], "name")}
	if strings.Join(gotNames, ",") != "bb,c,d" {
		t.Fatalf("inserted row skipped or stale rows repeated: %v", gotNames)
	}
	if next == "" {
		t.Fatal("page 2 must carry a nextCursor with rows left")
	}
}

func TestManagerFiles_MetadataLookupDeduplicatedPerHash(t *testing.T) {
	rows := []downloads.Download{
		{ID: 71, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent, Name: "Pack A", FileSize: 10, Status: downloads.StatusCompleted},
		{ID: 72, UserID: 1, InfoHash: mgrHashA, FileIndex: downloads.FileIndexWholeTorrent, Name: "Pack A (dup hash, other owner row)", FileSize: 10, Status: downloads.StatusCompleted},
	}
	favs := []streamer.Favorite{{Name: "Pack A", InfoHash: mgrHashA}}
	meta := &managerMetaFake{byHash: map[string]*streamer.TorrentInfo{
		mgrHashA: managerTorrent(mgrHashA, "Pack A", "seeding", []streamer.FileInfo{mgrFiles(0, "Pack A/one.mkv", 10, 10, 1)}),
	}}
	r := managerTestRouter(ManagerFilesDeps{Downloads: &managerRowsFake{rows: rows}, Favorites: &managerFavoritesFake{rows: favs}, Meta: meta},
		&auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s)", w.Code, w.Body.String())
	}
	if len(meta.lookups) != 1 {
		t.Fatalf("live metadata lookups = %d (%v), want exactly 1 for the shared hash (no N+1)", len(meta.lookups), meta.lookups)
	}
}

func TestManagerFiles_PagesThroughSourceRowsBeyondOnePage(t *testing.T) {
	// More rows than one keyset page (1000): the handler must keep paging
	// until a short page and collect every row.
	const rows = 1005
	list := make([]downloads.Download, 0, rows)
	for i := range rows {
		list = append(list, downloads.Download{ID: 1000 + i, UserID: 1, InfoHash: mgrHashA, FileIndex: i,
			Name: fmt.Sprintf("f%04d.mkv", i), FileSize: 1, Status: downloads.StatusCompleted})
	}
	deps := ManagerFilesDeps{Downloads: &managerRowsFake{rows: list}}
	r := managerTestRouter(deps, &auth.Claims{UserID: 1, Role: auth.RoleUser})
	w := managerGet(r, "?limit=200")
	items, next, total := managerDecode(t, w)
	if total != rows || len(items) != 200 || next == "" {
		t.Fatalf("paged reads lost rows: total=%v items=%d next=%q", total, len(items), next)
	}
	// Walk the remaining pages with the cursors and count every item once.
	seen := make(map[string]bool, rows)
	for _, it := range items {
		seen[managerStr(it, "id")] = true
	}
	for next != "" {
		w = managerGet(r, "?limit=200&cursor="+next)
		items, next, _ = managerDecode(t, w)
		for _, it := range items {
			id := managerStr(it, "id")
			if seen[id] {
				t.Fatalf("duplicate id across pages: %q", id)
			}
			seen[id] = true
		}
	}
	if len(seen) != rows {
		t.Fatalf("cursor walk covered %d ids, want %d", len(seen), rows)
	}
}
