package handlers

// Item builders and request-param helpers for the manager file listing
// (see manager_files.go for the route and source collection).

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// managerLocalIDPrefix is the ID stem of kind-local manager rows:
// "local:<downloadId>" (fallback) or "local:<downloadId>:<fileIndex>".
const managerLocalIDPrefix = "local:"

func managerHiddenFilter(deps ManagerFilesDeps, c *gin.Context, userID int) hiddenDownloadFilter {
	if deps.Hidden == nil {
		return hiddenDownloadFilter{}
	}
	return deps.Hidden(c, userID)
}

// managerLocalItems renders one download row as manager items.
func managerLocalItems(d downloads.Download, meta ManagerTorrentMeta, hidden *managerCurtain) []ManagerFile {
	// Seed-only rows exist to seed a Drive copy the drive source already
	// lists; archived rows are invisible everywhere else too.
	if d.KeepSeeding || d.Archived() {
		return nil
	}
	hash := strings.ToLower(d.InfoHash)
	switch {
	case d.FileIndex == downloads.FileIndexWholeTorrent:
		if files, ok := managerFilesOf(meta, hash); ok {
			files = hidden.visibleFiles(hash, files)
			out := make([]ManagerFile, 0, len(files))
			id := d.ID
			for _, f := range files {
				idx := f.Index
				out = append(out, ManagerFile{
					ID:   managerLocalIDPrefix + strconv.Itoa(id) + ":" + strconv.Itoa(idx),
					Kind: managerKindLocal, DownloadID: &id, InfoHash: hash, FileIndex: &idx,
					Name: managerBaseName(f.Path), Size: f.Size, Downloaded: f.Downloaded, Progress: f.Progress,
					Status: d.Status, CompletedAt: managerCompletedAt(d),
				})
			}
			return out
		}
		return []ManagerFile{managerLocalFallback(d, hash)}
	case d.FileIndex >= 0:
		idx := d.FileIndex
		id := d.ID
		return []ManagerFile{{
			ID:   managerLocalIDPrefix + strconv.Itoa(id) + ":" + strconv.Itoa(idx),
			Kind: managerKindLocal, DownloadID: &id, InfoHash: hash, FileIndex: &idx,
			Name: managerRowDisplayName(d), Size: d.FileSize, Downloaded: d.BytesDownloaded, Progress: d.Progress,
			Status: d.Status, CompletedAt: managerCompletedAt(d),
		}}
	default: // FileIndexAuto and any unknown sentinel: single fallback row
		return []ManagerFile{managerLocalFallback(d, hash)}
	}
}

// managerRowDisplayName is what a selected-file row (FileIndex >= 0) shows:
// the file's OWN basename, not the batch title the row was created under —
// rows picked from one pack all carry the pack's name, so the episode would
// otherwise be indistinguishable and unsearchable. The last component of
// FilePath (Windows separators tolerated) supplies it; without a usable
// path the row keeps its stored name. Only the component crosses the wire,
// never the directory.
func managerRowDisplayName(d downloads.Download) string {
	if base := managerBaseName(d.FilePath); base != "" && base != "." && base != "/" {
		return base
	}
	return d.Name
}

// managerLocalFallback is the one row an inactive whole torrent (or an
// unresolved auto sentinel) keeps: the stored download identity, no
// per-file claims.
func managerLocalFallback(d downloads.Download, hash string) ManagerFile {
	id := d.ID
	return ManagerFile{
		ID: managerLocalIDPrefix + strconv.Itoa(id), Kind: managerKindLocal, DownloadID: &id, InfoHash: hash,
		Name: d.Name, Size: d.FileSize, Downloaded: d.BytesDownloaded, Progress: d.Progress,
		Status: d.Status, CompletedAt: managerCompletedAt(d),
	}
}

// managerStreamItems renders one favourite: the live torrent's files —
// an inactive favourite (no live torrent) is NOT a manager file and returns
// nothing.
func managerStreamItems(fav streamer.Favorite, meta ManagerTorrentMeta) []ManagerFile {
	hash := strings.ToLower(strings.TrimSpace(fav.InfoHash))
	info, ok := managerTorrentOf(meta, hash)
	if !ok || len(info.Files) == 0 {
		return nil
	}
	status := info.Status
	if status == "" {
		status = "active"
	}
	out := make([]ManagerFile, 0, len(info.Files))
	for _, f := range info.Files {
		idx := f.Index
		out = append(out, ManagerFile{
			ID: "stream:" + hash + ":" + strconv.Itoa(idx), Kind: managerKindStream, InfoHash: hash, FileIndex: &idx,
			Name: managerBaseName(f.Path), Size: f.Size, Downloaded: f.Downloaded, Progress: f.Progress,
			Status: status,
		})
	}
	return out
}

// managerDriveItem renders one publication intent. Only pack-matching and
// display fields cross the wire — never source paths, Drive object ids,
// revisions or magnets. progress is the publication routes' live upload
// counter (nil: no live fields); a verified publication reports progress 1.
func managerDriveItem(in publicationintent.Intent, progress PublicationProgress) ManagerFile {
	name := in.DisplayName
	if name == "" {
		name = managerBaseName(strings.ReplaceAll(in.RemoteDir, "\\", "/"))
	}
	if name == "" {
		name = in.ID
	}
	f := ManagerFile{
		ID: managerKindDrive + ":" + in.ID, Kind: managerKindDrive, PublicationID: in.ID,
		InfoHash: strings.ToLower(in.AssetVersion), Name: name, Size: in.ContentSize,
		Status: string(in.State), AccountID: in.TargetAccountID, LogicalID: in.DestinationID,
	}
	if in.Verification != nil {
		at := in.Verification.VerifiedAt
		f.CompletedAt = &at
	}
	if in.State == publicationintent.RemoteVerified {
		f.Progress = 1 // verified: every byte is on Drive
	}
	if progress != nil && (in.State == publicationintent.Staged || in.State == publicationintent.Publishing) {
		if n, ok := progress.BytesRead(in.ID); ok {
			f.ProgressBytes = &n
		}
		if r, ok := rateOf(progress, in.ID); ok {
			f.RateBps = &r
		}
	}
	return f
}

// managerMetaCache memoizes ManagerTorrentMeta per info hash so one listing
// resolves each torrent once, however many rows reference it.
type managerMetaCache struct {
	inner    ManagerTorrentMeta
	resolved map[string]*streamer.TorrentInfo
}

func (m *managerMetaCache) Info(infoHash string) (*streamer.TorrentInfo, bool) {
	key := strings.ToLower(strings.TrimSpace(infoHash))
	if v, ok := m.resolved[key]; ok {
		return v, v != nil
	}
	var v *streamer.TorrentInfo
	if m.inner != nil {
		if info, ok := m.inner.Info(key); ok && info != nil {
			v = info
		}
	}
	m.resolved[key] = v
	return v, v != nil
}

// managerFilesOf returns the live file list of hash (nil meta = not live).
func managerFilesOf(meta ManagerTorrentMeta, hash string) ([]streamer.FileInfo, bool) {
	if meta == nil {
		return nil, false
	}
	info, ok := meta.Info(hash)
	if !ok || info == nil || len(info.Files) == 0 {
		return nil, false
	}
	return info.Files, true
}

// managerTorrentOf returns the live torrent info of hash (nil meta = not live).
func managerTorrentOf(meta ManagerTorrentMeta, hash string) (*streamer.TorrentInfo, bool) {
	if meta == nil {
		return nil, false
	}
	info, ok := meta.Info(hash)
	if !ok || info == nil {
		return nil, false
	}
	return info, true
}

// managerBaseName is the last path component of a torrent file path
// ('/'-separated; '\' tolerated).
func managerBaseName(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" {
		return ""
	}
	return path.Base(p)
}

// managerSearch filters items BEFORE pagination (name or info hash,
// case-insensitive substring).
func managerSearch(items []ManagerFile, q string) []ManagerFile {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return items
	}
	out := items[:0]
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Name), q) || strings.Contains(strings.ToLower(it.InfoHash), q) {
			out = append(out, it)
		}
	}
	return out
}

// managerLess is the stable total order: kind, then name (case-insensitive),
// then id — ids are unique, so it is a strict total order and pagination
// never skips or repeats an item.
func managerLess(a, b ManagerFile) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
	if an != bn {
		return an < bn
	}
	return a.ID < b.ID
}

// managerPageResponse searches (BEFORE pagination), sorts and slices ONE
// page out of the collected items. The cursor is the LAST returned item's
// sort key (kind, lower name, id), not an offset: rows inserted before the
// next page are picked up on the next walk instead of being skipped.
func managerPageResponse(c *gin.Context, items []ManagerFile, limit int, cursor *managerCursorKey) gin.H {
	items = managerSearch(items, c.Query("search"))
	sort.Slice(items, func(i, j int) bool { return managerLess(items[i], items[j]) })
	total := len(items)
	start := 0
	if cursor != nil {
		start = sort.Search(total, func(i int) bool { return managerKeyAfter(*cursor, items[i]) })
	}
	resp := gin.H{"items": []ManagerFile{}, "total": total}
	if start >= total {
		return resp
	}
	end := start + limit
	if end > total {
		end = total
	}
	page := items[start:end]
	resp["items"] = page
	if end < total {
		resp["nextCursor"] = managerEncodeCursor(managerKeyOf(page[len(page)-1]))
	}
	return resp
}

// managerLimit parses ?limit (default 50, bounded 1..managerLimitMax).
func managerLimit(c *gin.Context) (int, bool) {
	raw := strings.TrimSpace(c.Query("limit"))
	if raw == "" {
		return managerLimitDefault, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > managerLimitMax {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "limit must be an integer between 1 and 200")
		return 0, false
	}
	return n, true
}

// managerSearchMax bounds ?search at 256 CHARACTERS (runes, the OpenAPI
// maxLength) so a pathological query cannot fan over every item's strings
// twice for nothing.
const managerSearchMax = 256

// managerCursorKey is the stable sort key of the last item of a page: the
// cursor resumes STRICTLY after it in the (kind, lower name, id) order, so
// rows inserted before the next page are picked up on the next walk instead
// of being skipped (an offset cursor would jump over them).
type managerCursorKey struct {
	Kind string `json:"k"`
	Name string `json:"n"` // lower-cased, as sorted
	ID   string `json:"i"`
}

// managerKeyOf captures an item's sort key.
func managerKeyOf(it ManagerFile) managerCursorKey {
	return managerCursorKey{Kind: it.Kind, Name: strings.ToLower(it.Name), ID: it.ID}
}

// managerKeyAfter reports whether it sorts strictly after the cursor key.
func managerKeyAfter(key managerCursorKey, it ManagerFile) bool {
	itKey := managerKeyOf(it)
	if key.Kind != itKey.Kind {
		return key.Kind < itKey.Kind
	}
	if key.Name != itKey.Name {
		return key.Name < itKey.Name
	}
	return key.ID < itKey.ID
}

// managerEncodeCursor renders a page's resume key as an opaque token.
func managerEncodeCursor(key managerCursorKey) string {
	raw, err := json.Marshal(key)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// managerCursor decodes ?cursor into the resume key (nil: first page).
func managerCursor(c *gin.Context) (*managerCursorKey, bool) {
	raw := strings.TrimSpace(c.Query("cursor"))
	if raw == "" {
		return nil, true
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid cursor")
		return nil, false
	}
	var key managerCursorKey
	if err := json.Unmarshal(decoded, &key); err != nil || !managerValidCursorKey(key) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid cursor")
		return nil, false
	}
	return &key, true
}

// managerValidCursorKey rejects keys that could never name an item.
func managerValidCursorKey(key managerCursorKey) bool {
	switch key.Kind {
	case managerKindDrive, managerKindLocal, managerKindStream:
		return key.ID != ""
	default:
		return false
	}
}

// managerCompletedAt exposes the row's completion stamp only once the row
// is actually completed: a queued/downloading/failed row never claims a
// completion time even if the column holds a stale value.
func managerCompletedAt(d downloads.Download) *time.Time {
	if d.Status != downloads.StatusCompleted {
		return nil
	}
	return d.CompletedAt
}
