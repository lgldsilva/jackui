package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// hiddenCurtain returns the identity set (info_hashes + normalized names) of
// favourites in a hidden folder that should therefore be dropped from default
// listings (Continue Watching, downloads, the active swarm view). Returns the
// zero curtain — meaning "filter nothing" — when the request opened the curtain
// (easter egg → X-JackUI-Reveal-Hidden) or there is no favourites store, and
// errCurtainUnavailable when what is hidden cannot be read.
func hiddenCurtain(c *gin.Context, s *streamer.Streamer, userID int, includeAll bool) (streamer.HiddenCurtain, error) {
	if middleware.IsRevealHidden(c) {
		return streamer.HiddenCurtain{}, nil
	}
	return closedCurtain(c.Request.Context(), s, userID, includeAll)
}

// closedCurtain is hiddenCurtain whatever the request reveals.
func closedCurtain(parent context.Context, s *streamer.Streamer, userID int, includeAll bool) (streamer.HiddenCurtain, error) {
	if s == nil || s.Favorites() == nil {
		return streamer.HiddenCurtain{}, nil
	}
	// Detached: whether the curtain holds must not depend on the request staying
	// connected (a cancelled read used to read as "nothing hidden").
	ctx, cancel := httpshared.DetachedCtx(parent)
	defer cancel()
	curtain, err := s.Favorites().HiddenFavorites(ctx, userID, includeAll)
	if err != nil {
		log.Printf("hidden curtain: favourites query failed (failing closed): %v", err)
		return streamer.HiddenCurtain{}, errCurtainUnavailable
	}
	return curtain, nil
}

// curtainHidden reports whether an (info_hash, name) pair sits behind the
// curtain: a hash match OR a name match hides. Both sides are normalized
// (trim + lowercase) so a favourite stored with an empty or unusually-cased
// hash still hides its library/download row by title — hiding is a per-title
// decision, not a per-row one.
func curtainHidden(infoHash, name string, curtain streamer.HiddenCurtain) bool {
	if curtain.Hashes[strings.ToLower(strings.TrimSpace(infoHash))] {
		return true
	}
	return curtain.Names[strings.ToLower(strings.TrimSpace(name))]
}

// hiddenDownloadFilter aggregates every "hidden curtain" source the downloads
// list must honour. A download is hidden when EITHER it matches the favourite
// identity curtain by info_hash OR normalized name (also covers the library /
// Continue Watching, which reuses the same matching), OR its on-disk file lives
// under a path the user hid in the local browser (hidden_local_paths, keyed by
// mount+path → resolved here to an absolute prefix). Both are unioned so a
// download leaks through neither curtain.
type hiddenDownloadFilter struct {
	curtain  streamer.HiddenCurtain // identity curtain: favourite hashes + names
	prefixes []string               // absolute on-disk path prefixes (hidden local paths)
	// widened: a lookup failed, so prefixes hide more than the user did.
	widened bool
}

// empty reports whether the filter would drop nothing (so callers can skip the
// per-row work entirely).
func (h hiddenDownloadFilter) empty() bool {
	return h.curtain.Empty() && len(h.prefixes) == 0
}

// hides reports whether the given download should be dropped from the listing.
func (h hiddenDownloadFilter) hides(d downloads.Download) bool {
	if curtainHidden(d.InfoHash, d.Name, h.curtain) {
		return true
	}
	return d.FilePath != "" && h.hidesPath(d.FilePath)
}

// hidesPath reports whether path is, or sits under, a hidden local path.
func (h hiddenDownloadFilter) hidesPath(path string) bool {
	for _, p := range h.prefixes {
		if pathUnder(path, p) {
			return true
		}
	}
	return false
}

// hidesBelow reports whether a hidden path sits inside root.
func (h hiddenDownloadFilter) hidesBelow(root string) bool {
	return slices.ContainsFunc(h.prefixes, func(p string) bool { return pathUnder(p, root) })
}

// pathUnder reports whether filePath is prefix itself or sits beneath it. The
// trailing-separator guard avoids "/a/movies" matching "/a/movies-extra"
// (same pattern as downloads.Store path-prefix matching and markPromoted).
func pathUnder(filePath, prefix string) bool {
	if prefix == "" {
		return false
	}
	sep := string(os.PathSeparator) // trim first so a root prefix ("/") does not become "//"
	return filePath == prefix || strings.HasPrefix(filePath, strings.TrimSuffix(prefix, sep)+sep)
}

// buildHiddenDownloadFilter assembles the hidden filter from all sources,
// scoped to the requesting user (includeAll=true spans every user, for the
// admin "all downloads" view). Returns an empty filter (no-op) when the request
// opened the curtain (X-JackUI-Reveal-Hidden) or there is no favourites store.
// When what is hidden cannot be read it fails with errCurtainUnavailable: an
// empty filter would mean that nothing is.
func buildHiddenDownloadFilter(c *gin.Context, s *streamer.Streamer, b *local.Browser, authStore *auth.Store, userID int, includeAll bool) (hiddenDownloadFilter, error) {
	if middleware.IsRevealHidden(c) {
		return hiddenDownloadFilter{}, nil
	}
	return closedDownloadFilter(c.Request.Context(), s, b, authStore, userID, includeAll)
}

// closedDownloadFilter is buildHiddenDownloadFilter whatever the request reveals.
func closedDownloadFilter(ctx context.Context, s *streamer.Streamer, b *local.Browser, authStore *auth.Store, userID int, includeAll bool) (hiddenDownloadFilter, error) {
	if s == nil || s.Favorites() == nil {
		return hiddenDownloadFilter{}, nil
	}
	curtain, err := closedCurtain(ctx, s, userID, includeAll)
	if err != nil {
		return hiddenDownloadFilter{}, err
	}
	prefixes, widened := resolveHiddenPrefixes(ctx, s, b, authStore, userID, includeAll)
	return hiddenDownloadFilter{curtain: curtain, prefixes: prefixes, widened: widened}, nil
}

// HiddenNow reads what an account hides, for work that outlives its request.
func HiddenNow(s *streamer.Streamer, b *local.Browser, authStore *auth.Store) func(context.Context, int) (hiddenDownloadFilter, error) {
	return func(ctx context.Context, userID int) (hiddenDownloadFilter, error) {
		return closedDownloadFilter(ctx, s, b, authStore, userID, false)
	}
}

// HidesAnything tells whether the closed curtain has anything at all to hide from
// the user, on whatever node it is.
func HidesAnything(s *streamer.Streamer) func(*gin.Context, int) (bool, error) {
	return func(c *gin.Context, userID int) (bool, error) {
		if middleware.IsRevealHidden(c) || s == nil || s.Favorites() == nil {
			return false, nil
		}
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		curtain, err := s.Favorites().HiddenFavorites(ctx, userID, false)
		if err != nil || !curtain.Empty() {
			return true, err
		}
		paths, err := s.Favorites().HiddenLocalPaths(ctx, userID)
		return len(paths) > 0, err
	}
}

// errCurtainUnavailable: what the user hid could not be read, so a listing
// cannot tell what to leave out.
var errCurtainUnavailable = errors.New("hidden items could not be checked")

// abortIfNoCurtain answers 503 when err is errCurtainUnavailable.
func abortIfNoCurtain(c *gin.Context, err error) bool {
	if !errors.Is(err, errCurtainUnavailable) {
		return false
	}
	httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errCurtainUnavailable.Error())
	c.Abort()
	return true
}

// dropHiddenDownloads removes downloads hidden by any curtain source (favourite
// hidden folder by info_hash, or local hidden path by file location). An empty
// filter returns the list untouched.
func dropHiddenDownloads(list []downloads.Download, filter hiddenDownloadFilter) []downloads.Download {
	if filter.empty() {
		return list
	}
	out := list[:0]
	for _, d := range list {
		if !filter.hides(d) {
			out = append(out, d)
		}
	}
	return out
}

// dropHiddenLibrary removes library (Continue Watching) entries hidden by the
// identity curtain: an entry is dropped when its info_hash OR its normalized
// name matches. The name fallback keeps hash-less hidden favourites effective —
// a quick-favourite whose hash never resolved must still hide its Continue
// Watching row. An empty curtain returns the list untouched.
func dropHiddenLibrary(list []library.Entry, curtain streamer.HiddenCurtain) []library.Entry {
	if curtain.Empty() {
		return list
	}
	out := list[:0]
	for _, e := range list {
		if curtainHidden(e.InfoHash, e.Name, curtain) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// dropHiddenLocalLibrary drops Continue Watching rows for local files whose
// (mount, path) sits under a path the user hid in the local browser. Library
// stores local plays as `local-<base64url(json{mount,path})>` info hashes —
// the favourite-folder curtain never matches those by hash, so without this
// pass a hidden local folder still leaked into the home "Continue Watching"
// strip. Fails with errCurtainUnavailable when those paths cannot be read.
func dropHiddenLocalLibrary(c *gin.Context, s *streamer.Streamer, list []library.Entry, userID int) ([]library.Entry, error) {
	list = filterLocalLibrary(c, list)
	if middleware.IsRevealHidden(c) || s == nil || s.Favorites() == nil || !slices.ContainsFunc(list, isLocalEntry) {
		return list, nil
	}
	dctx, dcancel := httpshared.DetachedCtx(c.Request.Context())
	defer dcancel()
	paths, err := s.Favorites().HiddenLocalPaths(dctx, userID)
	if err != nil {
		log.Printf("hidden curtain: local paths query failed (failing closed): %v", err)
		return nil, errCurtainUnavailable
	}
	return dropUnderHiddenPaths(list, paths), nil
}

func isLocalEntry(e library.Entry) bool {
	_, _, ok := parseLocalInfoHash(e.InfoHash)
	return ok
}

func dropUnderHiddenPaths(list []library.Entry, paths []streamer.HiddenLocalPath) []library.Entry {
	if len(paths) == 0 {
		return list
	}
	byMount := hiddenLocalByMount(paths)
	out := list[:0]
	for _, e := range list {
		if localLibraryEntryHidden(e.InfoHash, byMount) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// hiddenLocalByMount groups hidden rows as mount → set of hidden relative
// paths, normalised with normHiddenRel like the local browser does: a row
// stored as `secret/` or `./secret` hides `secret`, and a root-like row (`./`,
// `/`) hides nothing — the browser ignores it too.
func hiddenLocalByMount(paths []streamer.HiddenLocalPath) map[string]map[string]bool {
	byMount := map[string]map[string]bool{}
	for _, p := range paths {
		rel := normHiddenRel(p.Path)
		if rel == "" {
			continue
		}
		if byMount[p.Mount] == nil {
			byMount[p.Mount] = map[string]bool{}
		}
		byMount[p.Mount][rel] = true
	}
	return byMount
}

// localLibraryEntryHidden reports whether a library infoHash encodes a local
// mount+path under a hidden folder. Non-local hashes are never hidden here.
func localLibraryEntryHidden(infoHash string, byMount map[string]map[string]bool) bool {
	mount, path, ok := parseLocalInfoHash(infoHash)
	if !ok {
		return false
	}
	set := byMount[mount]
	if len(set) == 0 {
		return false
	}
	return localPathIsHidden(normHiddenRel(path), set)
}

// parseLocalInfoHash decodes the frontend/backend `local-<base64url(json)>`
// pseudo-hash. Returns ok=false for torrent hashes or corrupt payloads.
func parseLocalInfoHash(infoHash string) (mount, path string, ok bool) {
	const prefix = "local-"
	if !strings.HasPrefix(infoHash, prefix) {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(infoHash, prefix))
	if err != nil {
		return "", "", false
	}
	var payload struct {
		Mount string `json:"mount"`
		Path  string `json:"path"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Mount == "" || payload.Path == "" {
		return "", "", false
	}
	return payload.Mount, payload.Path, true
}

// localPathIsHidden mirrors handlers/local.localPathHidden (ancestor walk) so
// this package does not import the local handler package (import cycle risk).
func localPathIsHidden(path string, hidden map[string]bool) bool {
	if len(hidden) == 0 {
		return false
	}
	p := strings.Trim(path, "/")
	for p != "" {
		if hidden[p] {
			return true
		}
		i := strings.LastIndex(p, "/")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}
