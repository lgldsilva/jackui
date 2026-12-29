package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// recItem is a recommended title plus why it surfaced. Embeds tmdb.Match so the
// JSON shape matches the trending endpoint (the UI reuses the same poster grid).
type recItem struct {
	tmdb.Match
	BecauseOf string `json:"becauseOf"` // the watched title that seeded it
	Score     int    `json:"score"`     // how many watched titles recommended it
}

const (
	recMaxSeeds = 8  // cap watched titles probed → caps TMDB calls per build
	recMaxOut   = 30 // cap returned recommendations
	recTTL      = time.Hour
	// recLibWindow is how many recently-watched rows we pull as seed candidates.
	// Widened from 20: a music binge (audio + music-videos that never match a
	// movie/tv) used to fill the whole window, leaving nothing to seed from.
	recLibWindow = 60
	// recMaxMatch caps how many candidates we resolve via TMDB per build (favorites
	// first, then recent history), bounding TMDB calls + latency even with the
	// wider window. Matches are cached 30d, so this only bites a cold cache.
	recMaxMatch = 30
)

// Per-user result cache: each build fans out up to recMaxSeeds TMDB calls, so we
// memoize the assembled list briefly instead of redoing it on every page open.
var (
	recCacheMu    sync.Mutex
	recCache      = map[int]recCacheEntry{}
	recCacheEpoch uint64
)

type recCacheEntry struct {
	at      time.Time
	curtain string // what was hidden when this result was built (see recCurtain)
	items   []recItem
}

// recCurtain is what a request must not see: the list is built at least as closed
// as the reading it is cached with, or one built while a title was briefly shown
// would be served after it was hidden again.
type recCurtain struct {
	open    bool // the request reveals hidden items
	curtain streamer.HiddenCurtain
	paths   []streamer.HiddenLocalPath
	// noLocal: the local paths could not be read, so no local file is told about.
	noLocal bool
}

func readRecCurtain(c *gin.Context, s *streamer.Streamer, userID int) (recCurtain, error) {
	if middleware.IsRevealHidden(c) {
		return recCurtain{open: true}, nil
	}
	curtain, err := hiddenCurtain(c, s, userID, false)
	if err != nil || s == nil || s.Favorites() == nil {
		return recCurtain{}, err
	}
	r := recCurtain{curtain: curtain}
	owned, err := collectHiddenLocalPaths(c.Request.Context(), s, userID, false)
	if err != nil {
		log.Printf("hidden curtain: local paths query failed (leaving local files out): %v", err)
		r.noLocal = true
	}
	for _, p := range owned {
		r.paths = append(r.paths, streamer.HiddenLocalPath{Mount: p.Mount, Path: p.Path})
	}
	return r, nil
}

// key names the reading: the cache answers only while it stays the same, so a
// title just hidden stops surfacing at once.
func (r recCurtain) key() string {
	if r.open {
		return "open"
	}
	local := make([]string, 0, len(r.paths))
	for _, p := range r.paths {
		local = append(local, fmt.Sprintf("%q/%q", p.Mount, p.Path))
	}
	slices.Sort(local)
	return fmt.Sprintf("%q %q %q %t", slices.Sorted(maps.Keys(r.curtain.Hashes)), slices.Sorted(maps.Keys(r.curtain.Names)), local, r.noLocal)
}

// visible drops the watched titles behind either curtain, the favourites' and the
// local paths', as /api/library does.
func (r recCurtain) visible(c *gin.Context, entries []library.Entry) []library.Entry {
	if r.open {
		return entries
	}
	if r.noLocal {
		entries = slices.DeleteFunc(entries, isLocalEntry)
	}
	return dropUnderHiddenPaths(filterLocalLibrary(c, dropHiddenLibrary(entries, r.curtain)), r.paths)
}

// closed is visible, by this reading and by a new one: what was hidden since counts
// too, what was shown since does not. same tells that both agree: only then is the
// result the one this reading's key stands for.
func (r recCurtain) closed(c *gin.Context, s *streamer.Streamer, userID int, entries []library.Entry) (visible []library.Entry, same bool, err error) {
	now, err := readRecCurtain(c, s, userID)
	if err != nil {
		return nil, false, err
	}
	return now.visible(c, r.visible(c, entries)), now.key() == r.key(), nil
}

// recCacheGet returns the memoized result only when it's fresh AND was built with
// the same things hidden — they change the seed set, so a mismatched entry is a
// miss (rebuilt with the new state).
func recCacheGet(userID int, curtain string, now time.Time) ([]recItem, bool) {
	recCacheMu.Lock()
	defer recCacheMu.Unlock()
	e, ok := recCache[userID]
	if !ok || now.Sub(e.at) > recTTL || e.curtain != curtain {
		return nil, false
	}
	return e.items, true
}

func recCacheGeneration() uint64 {
	recCacheMu.Lock()
	defer recCacheMu.Unlock()
	return recCacheEpoch
}

func recCachePutIfCurrent(userID int, curtain string, items []recItem, now time.Time, generation uint64) {
	recCacheMu.Lock()
	defer recCacheMu.Unlock()
	if generation != recCacheEpoch {
		return
	}
	// Drop expired entries on write so the map can't grow unbounded across users
	// (cheap: len is bounded by the user base, swept only on cache-miss writes).
	for uid, e := range recCache {
		if now.Sub(e.at) > recTTL {
			delete(recCache, uid)
		}
	}
	recCache[userID] = recCacheEntry{at: now, curtain: curtain, items: items}
}

// recCacheInvalidate drops the user's memoized result so the next GET rebuilds
// it. Called after a dismiss so the ignored title disappears immediately rather
// than lingering until the TTL elapses.
func recCacheInvalidate(userID int) {
	recCacheMu.Lock()
	delete(recCache, userID)
	recCacheEpoch++
	recCacheMu.Unlock()
}

// Recommendations — GET /api/recommendations. Builds a personalized list from
// the user's recently-watched library: resolves each watched title to a TMDB
// id+kind (Match is cached 30d) and aggregates TMDB's per-title recommendations,
// dropping anything already watched and ranking by how many watched titles point
// to it. 200+list (possibly empty), 503 when TMDB has no key. Purely additive —
// touches no existing flow.
//
// Seeds come from two sources, FAVORITES FIRST (explicit movie/tv picks, so recs
// survive a watch history dominated by music) then recently-watched titles.
// Audio rows are skipped — music never resolves to a movie/tv id, it only wastes
// a TMDB lookup and crowds out real seeds.
//
// Hidden content & the reveal curtain: hidden-folder titles are reveal-AWARE.
// With the easter egg closed they're dropped before seeding (no "Because you watched
// <hidden>" leak); with it open they DO seed, like every other hidden listing.
// The result cache is keyed by what is hidden, so any change to it rebuilds.
// The user can also explicitly dismiss a recommendation; dismissed titles are
// excluded so a rebuild never resurfaces them.
func Recommendations(lib *library.Store, s *streamer.Streamer, tc *tmdb.Client) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if tc == nil {
			httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(ctx)

		hidden, err := readRecCurtain(ctx, s, userID)
		if abortIfNoCurtain(ctx, err) {
			return
		}
		curtain := hidden.key()

		now := time.Now()
		generation := recCacheGeneration()
		if cached, ok := recCacheGet(userID, curtain, now); ok {
			ctx.JSON(http.StatusOK, cached)
			return
		}

		entries, err := lib.List(ctx.Request.Context(), userID, false, recLibWindow)
		if err != nil {
			httpshared.RespondError(ctx, http.StatusInternalServerError, err)
			return
		}
		// Reveal-aware: drop hidden-folder titles only while the curtain is
		// closed — both curtains: favourite folders (by hash OR name) and the
		// local hidden paths, mirroring what /api/library drops. Without the
		// local pass a watched file under a hidden local folder still seeded
		// recs and surfaced its title via BecauseOf.
		entries, same, err := hidden.closed(ctx, s, userID, entries)
		if abortIfNoCurtain(ctx, err) {
			return
		}
		// Favorites first, audio dropped, capped — see seedCandidates.
		candidates := seedCandidates(favoriteSeedEntries(ctx.Request.Context(), s, userID, hidden), entries)

		dismissed, derr := dismissedSet(ctx.Request.Context(), lib, userID)
		if derr != nil {
			httpshared.RespondError(ctx, http.StatusInternalServerError, derr)
			return
		}

		out, disabled := assembleRecs(ctx.Request.Context(), tc, candidates, dismissed)
		if disabled {
			httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
			return
		}
		if same {
			recCachePutIfCurrent(userID, curtain, out, now, generation)
		}
		ctx.JSON(http.StatusOK, out)
	}
}

// favoriteSeedEntries turns the user's favourites into seed candidates (Name is
// enough — buildSeeds resolves it via TMDB). Left out are those hidden
// by now and those hidden in the caller's reading. Best-effort: a nil store / error → no
// favourite seeds (recs fall back to the watched library). Kind is left empty so
// buildSeeds' audio skip doesn't apply — a music favourite simply fails to match.
func favoriteSeedEntries(ctx context.Context, s *streamer.Streamer, userID int, hidden recCurtain) []library.Entry {
	if s == nil || s.Favorites() == nil {
		return nil
	}
	favs, err := s.Favorites().List(ctx, userID, false, hidden.open)
	if err != nil {
		return nil
	}
	out := make([]library.Entry, 0, len(favs))
	for _, f := range favs {
		if !curtainHidden(f.InfoHash, f.Name, hidden.curtain) {
			out = append(out, library.Entry{Name: f.Name})
		}
	}
	return out
}

// assembleRecs resolves the watched entries into seeds, fans out one TMDB
// recommendations call per seed (best-effort), and ranks the result — dropping
// already-watched and dismissed titles. disabled=true ⇒ TMDB has no key.
func assembleRecs(ctx context.Context, tc *tmdb.Client, entries []library.Entry, dismissed map[string]bool) (out []recItem, disabled bool) {
	seeds, watched, disabled := buildSeeds(ctx, entries, tc.Match)
	if disabled {
		return nil, true
	}
	for i := range seeds {
		if recs, rErr := tc.Recommendations(ctx, seeds[i].kind, seeds[i].id); rErr == nil {
			seeds[i].recs = recs // best-effort per seed
		}
	}
	return rankRecs(seeds, watched, dismissed), false
}

// DismissRecommendation — POST /api/recommendations/dismiss with body
// {tmdbId, kind}. Persists a per-user dismissal so the title never reappears in
// the user's recommendations, then invalidates the cached result. Guests are
// blocked upstream by auth.GuestRestrict (POST on a non-whitelisted path → 403).
func DismissRecommendation(lib *library.Store) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if lib == nil {
			httpshared.RespondErrorMessage(ctx, http.StatusServiceUnavailable, ErrTMDBDisabled)
			return
		}
		var req struct {
			TmdbID int    `json:"tmdbId"`
			Kind   string `json:"kind"`
		}
		if err := ctx.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(ctx, http.StatusBadRequest, err)
			return
		}
		if req.TmdbID <= 0 || (req.Kind != "movie" && req.Kind != "tv") {
			httpshared.RespondErrorMessage(ctx, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(ctx)
		if err := lib.DismissRecommendation(ctx.Request.Context(), userID, req.Kind, req.TmdbID); err != nil {
			httpshared.RespondError(ctx, http.StatusInternalServerError, err)
			return
		}
		recCacheInvalidate(userID) // so the dismissed title drops on the next GET
		ctx.JSON(http.StatusOK, gin.H{"message": "dismissed"})
	}
}

// dismissedSet loads the user's dismissed recommendations (kind:tmdbID set),
// tolerating a nil store (returns an empty set, never errors).
func dismissedSet(ctx context.Context, lib *library.Store, userID int) (map[string]bool, error) {
	if lib == nil {
		return map[string]bool{}, nil
	}
	return lib.DismissedRecommendations(ctx, userID)
}

// seed is a watched title plus the TMDB recommendations it yielded.
type seed struct {
	kind, title string
	id          int
	recs        []tmdb.Match
}

// seedCandidates orders favourites FIRST (their seed slots should win over a wall
// of recently-watched music) then the watched history, drops audio rows (music
// never resolves to a movie/tv id), and caps the list at recMaxMatch to bound the
// TMDB lookups buildSeeds will do. Pure → unit-testable.
func seedCandidates(favs, history []library.Entry) []library.Entry {
	out := make([]library.Entry, 0, recMaxMatch)
	for _, e := range append(favs, history...) {
		if e.Kind == "audio" {
			continue
		}
		out = append(out, e)
		if len(out) >= recMaxMatch {
			break
		}
	}
	return out
}

// buildSeeds resolves each candidate to a TMDB id+kind (via matchFn, which is
// cached 30d) into recommendation seeds (capped at recMaxSeeds) plus the set of
// already-watched tmdbIDs. Unresolved titles are skipped. disabled=true means
// TMDB reported no key, so the caller should 503.
func buildSeeds(ctx context.Context, entries []library.Entry, matchFn func(context.Context, string) (*tmdb.Match, error)) (seeds []seed, watched map[int]bool, disabled bool) {
	watched = map[int]bool{}
	for _, e := range entries {
		mm, err := matchFn(ctx, e.Name)
		if err != nil {
			if errors.Is(err, tmdb.ErrDisabled) {
				return nil, nil, true
			}
			continue // unresolved title → skip
		}
		if mm == nil || mm.TmdbID <= 0 {
			continue
		}
		watched[mm.TmdbID] = true
		if len(seeds) < recMaxSeeds {
			seeds = append(seeds, seed{kind: mm.Kind, title: mm.Title, id: mm.TmdbID})
		}
	}
	return seeds, watched, false
}

// rankRecs aggregates per-seed recommendations into a deduped, ranked list:
// it drops anything in `watched` or `dismissed`, counts how many seeds point to
// each title (Score), attributes the first seed that surfaced it (BecauseOf),
// sorts by Score then popularity, and caps at recMaxOut. `dismissed` is keyed by
// library.DismissKey(kind, tmdbID). Pure → unit-testable without a live TMDB.
func rankRecs(seeds []seed, watched map[int]bool, dismissed map[string]bool) []recItem {
	agg := map[int]*recItem{}
	order := []int{} // preserve first-seen order for stable sort determinism
	for _, s := range seeds {
		for _, m := range s.recs {
			if watched[m.TmdbID] || dismissed[library.DismissKey(m.Kind, m.TmdbID)] {
				continue
			}
			if cur, ok := agg[m.TmdbID]; ok {
				cur.Score++
				continue
			}
			agg[m.TmdbID] = &recItem{Match: m, BecauseOf: s.title, Score: 1}
			order = append(order, m.TmdbID)
		}
	}
	out := make([]recItem, 0, len(order))
	for _, id := range order {
		out = append(out, *agg[id])
	}
	// Most-recommended first (pointed to by several watched titles), tie-break by
	// popularity.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Popularity > out[j].Popularity
	})
	if len(out) > recMaxOut {
		out = out[:recMaxOut]
	}
	return out
}
