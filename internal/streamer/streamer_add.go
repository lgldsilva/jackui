package streamer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/httpretry"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// Torrent add/resolve (magnet/.torrent/cache) — extracted from streamer.go.
// Add loads a magnet OR an HTTP(S) URL to a .torrent file and waits for metadata.
// Returns the torrent info once available.
//
// For .torrent URLs (common in private trackers and some Jackett providers that
// don't return a magnet), we fetch the file, parse the metainfo, and add via
// AddTorrentSpec — same downstream behavior as magnet.
func (s *Streamer) Add(ctx context.Context, magnetOrURL string) (*TorrentInfo, error) {
	info, err := s.addWithStorage(ctx, magnetOrURL, nil)
	if err == nil {
		if h, ok := parseHex40(info.InfoHash); ok {
			s.reopenWrites(h)
		}
	}
	return info, err
}

// AddForDownload is Add but writes the torrent's data DIRECTLY to its final
// destination on bulk storage (ds.BaseDir/<sanitize(name)>/...) instead of the
// SSD piece cache. Used by the downloads worker so torrents larger than the
// cache don't overflow it and the move-on-completion becomes a no-op. The
// streaming path (Add/EnsureActive) is unaffected — it passes ds=nil.
func (s *Streamer) AddForDownload(ctx context.Context, magnetOrURL string, ds DownloadStorageSpec) (*TorrentInfo, error) {
	return s.addWithStorage(ctx, magnetOrURL, &ds)
}

func (s *Streamer) addWithStorage(ctx context.Context, magnetOrURL string, ds *DownloadStorageSpec) (*TorrentInfo, error) {
	src := cleanSource(magnetOrURL)
	t, mi, err := s.resolveSource(ctx, src, ds)
	if err != nil {
		return nil, err
	}
	return s.finishAdd(ctx, t, mi)
}

// AddMetainfo adds a parsed .torrent (upload) and registers it. Same cleanup
// guarantees as Add: on failure the handle is dropped unless it is live or
// another Add is still waiting on it — the add-file handler used to call
// AddTorrent directly and leak the handle on every later error.
func (s *Streamer) AddMetainfo(ctx context.Context, mi *metainfo.MetaInfo) (*TorrentInfo, error) {
	if s.client == nil {
		return nil, errors.New("torrent client unavailable")
	}
	t, err := s.addCachedMetainfo(mi, mi.HashInfoBytes(), nil)
	if err != nil {
		return nil, err
	}
	return s.finishAdd(ctx, t, mi)
}

// finishAdd waits for t's metadata and registers it, or cleans the handle up.
// mi is the .torrent t came from, or nil.
func (s *Streamer) finishAdd(ctx context.Context, t *torrent.Torrent, mi *metainfo.MetaInfo) (*TorrentInfo, error) {
	return s.finishOpen(ctx, t, mi, false)
}

func (s *Streamer) finishOpen(ctx context.Context, t *torrent.Torrent, mi *metainfo.MetaInfo, preview bool) (*TorrentInfo, error) {
	h := t.InfoHash()
	defer s.rememberAuthorship(h, mi)()
	if err := waitForMetadata(ctx, t, s.cfg.MetadataWait); err != nil {
		// The handle the client created must not outlive the failed Add: it was
		// never registered in s.active, so no reaper can reach it — left
		// behind, it announces to trackers+DHT forever and, on late metadata,
		// holds make([]Piece, NumPieces) (288 B/piece on v1.61.0) for the life
		// of the process. Keep it when it went live meanwhile (a concurrent Add
		// registered it) or when another Add is still waiting on the same
		// handle (dropping it would fail that Add). Drop is idempotent.
		s.cancelOpen(t)
		return nil, err
	}
	// Never announce an unknown or private hash to the public fallback list.
	if info := t.Info(); info != nil && (info.Private == nil || !*info.Private) {
		s.addFallbacks(t)
	}
	// Do not leave a gap between the waiter and the active entry.
	defer s.endAddWait(h)
	return s.registerOpen(t, preview), nil
}

// Keep new Adds out between the orphan check and Drop. No metadata wait and no
// long database call runs under the gate.
func (s *Streamer) cancelOpen(t *torrent.Torrent) {
	s.addGate.Lock()
	defer s.addGate.Unlock()
	if s.endAddWait(t.InfoHash()) {
		s.dropOrphan(t)
	}
}

// beginAddWait records an Add waiting for h's metadata.
func (s *Streamer) beginAddWait(h metainfo.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addWaiters == nil {
		s.addWaiters = map[metainfo.Hash]int{}
	}
	s.addWaiters[h]++
}

// endAddWait ends one Add's wait on h and reports whether the handle is now
// orphaned: no other Add waits on it and it is not registered in s.active.
func (s *Streamer) endAddWait(h metainfo.Hash) (orphan bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addWaiters[h]--; s.addWaiters[h] <= 0 {
		delete(s.addWaiters, h)
	}
	_, live := s.active[h]
	return !live && s.addWaiters[h] == 0
}

func cleanSource(magnetOrURL string) string {
	src := strings.TrimSpace(magnetOrURL)
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	return src
}

// resolveSource adds src to the client. It also returns the .torrent src served,
// if that is what it did.
func (s *Streamer) resolveSource(ctx context.Context, src string, ds *DownloadStorageSpec) (*torrent.Torrent, *metainfo.MetaInfo, error) {
	lower := strings.ToLower(src[:min(16, len(src))])
	switch {
	case isMagnet(lower, src):
		t, err := s.resolveMagnet(src, ds)
		return t, nil, err
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		return s.addFromTorrentURL(ctx, src, ds)
	default:
		return nil, nil, fmt.Errorf("unsupported source — provide a magnet: or http(s):// URL")
	}
}

func isMagnet(lower, src string) bool {
	if strings.HasPrefix(lower, magnetPrefix) || strings.Contains(lower, magnetPrefix) {
		return true
	}
	return false
}

// magnetSource strips the same copy/paste artifacts for admission checks,
// metadata resolution and saved magnets.
func magnetSource(src string) string {
	src = cleanSource(src)
	if i := strings.Index(src, magnetPrefix); i >= 0 {
		return src[i:]
	}
	return src
}

func (s *Streamer) resolveMagnet(src string, ds *DownloadStorageSpec) (*torrent.Torrent, error) {
	src = magnetSource(src)
	if mi, err := metainfo.ParseMagnetUri(src); err == nil {
		if cached := s.loadCachedMetainfo(mi.InfoHash); cached != nil {
			return s.addCachedMetainfo(cached, mi.InfoHash, ds)
		}
	}
	return s.addMagnet(src, ds)
}

// addMagnet adds a magnet URI. With ds set (download-to-bulk) the per-torrent
// bulk storage is attached to the spec; otherwise the default cache storage.
func (s *Streamer) addMagnet(src string, ds *DownloadStorageSpec) (*torrent.Torrent, error) {
	if s.client == nil {
		return nil, errors.New("torrent client unavailable")
	}
	spec, err := torrent.TorrentSpecFromMagnetUri(src)
	if err != nil {
		return nil, fmt.Errorf("add magnet: %w", magnetParseCause(src, err))
	}
	if ds != nil {
		spec.Storage = s.downloadStorage(*ds)
	}
	t, _, err := s.addSpec(spec)
	if err != nil {
		return nil, fmt.Errorf("add magnet: %w", err)
	}
	return t, nil
}

// Since v1.66 the parser can reject a zero v1 hash before addSpec.
// Preserve the original reason for malformed magnets and those with a v2 hash.
func magnetParseCause(src string, cause error) error {
	m, err := metainfo.ParseMagnetV2Uri(src)
	if err == nil && m.InfoHash.Ok && m.InfoHash.Value.IsZero() && !m.V2InfoHash.Ok {
		return errZeroInfoHash
	}
	return MagnetError(cause)
}

// errZeroInfoHash rejects a spec that identifies no torrent at all.
var errZeroInfoHash = errors.New("invalid torrent: zero info hash")

// addSpec is the single door into the client's AddTorrentSpec. anacrolix
// PANICS (panicif in AddTorrentOpt) on a spec with an all-zero v1 info hash and
// no v2 hash, and that spec is reachable from user input — a magnet such as
// magnet:?xt=urn:btih:000…0, which the bare-magnet auto-add of the playlist/HLS
// routes builds straight from the URL. gin.Recovery() turned the panic into a
// 500 with an empty body; as an error the callers answer their normal 404.
// isNew is false when the client already held the torrent: the spec's storage
// was then ignored and the existing handle came back.
//
// A twin of the same torrent gives way: it reads files the caller does not own.
func (s *Streamer) addSpec(spec *torrent.TorrentSpec) (t *torrent.Torrent, isNew bool, err error) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.yieldTwinLocked(specHashes(spec))
	return s.openSpec(spec, func() error { return nil })
}

// openSpec is addSpec for a caller that holds twinMu. admit has the last word on
// the spec, while the seed-tracker settings cannot change.
func (s *Streamer) openSpec(spec *torrent.TorrentSpec, admit func() error) (t *torrent.Torrent, isNew bool, err error) {
	if spec.InfoHash.IsZero() && !spec.InfoHashV2.Ok {
		return nil, false, errZeroInfoHash
	}
	if protectedAnnounces(spec.Trackers) || privateInfoBytes(spec.InfoBytes) {
		spec.Trackers = withoutFallbacks(spec.Trackers)
	}
	s.addGate.RLock()
	defer s.addGate.RUnlock()
	s.refusals.watch(specHashes(spec)...)
	err = s.withTrackers(specHashes(spec), spec.Trackers, func() (aerr error) {
		if aerr = admit(); aerr != nil {
			return aerr
		}
		t, isNew, aerr = s.client.AddTorrentSpec(spec)
		return aerr
	})
	if err == nil {
		s.refusals.watch(t.InfoHash()) // again: a gc tick may have run before the add
		// Reserve before releasing addGate. Even an Add that has not entered
		// finishAdd yet owns this handle and must be visible to cleanup.
		s.beginAddWait(t.InfoHash())
		if isNew {
			s.watchWrites(t, spec.Storage)
		}
	}
	return t, isNew, err
}

// addCachedMetainfo adds a torrent from its cached .torrent file. When the
// download's files have been relocated out of DataDir (e.g. moved to bulk on
// completion), it attaches a per-torrent storage rooted at the real location so
// anacrolix verifies + SEEDS in place instead of re-downloading into the cache.
// Falls back to the default storage otherwise.
func (s *Streamer) addCachedMetainfo(cached *metainfo.MetaInfo, hash metainfo.Hash, ds *DownloadStorageSpec) (*torrent.Torrent, error) {
	spec := torrent.TorrentSpecFromMetaInfo(cached)
	switch {
	case ds != nil:
		spec.Storage = s.downloadStorage(*ds)
	default:
		if info, err := cached.UnmarshalInfo(); err == nil {
			if st := s.relocatedStorage(&info, hash); st != nil {
				spec.Storage = st
				if allowed := s.seedTiers(spec.Trackers); len(allowed) > 0 {
					spec.Trackers = allowed
				}
				log.Printf("streamer: seeding %s from relocated storage (file outside cache)", hash.HexString()[:8])
			}
		}
	}
	t, isNew, err := s.addSpec(spec)
	if err != nil {
		return nil, fmt.Errorf("add cached metainfo: %w", err)
	}
	if isNew {
		// An existing handle (a stream, a metainfo resolve) keeps the storage
		// it was opened with: only a new one says where it reads from.
		s.markRelocated(hash, t, layoutOf(spec.Storage))
		s.setSeedGate(hash, gateOf(spec.Storage))
	}
	return t, nil
}

// ErrMetadataTimeout: no peer sent the metadata in time. Trying later may work.
var ErrMetadataTimeout = errors.New("timeout waiting for torrent metadata")

func waitForMetadata(ctx context.Context, t *torrent.Torrent, timeout time.Duration) error {
	// Non-blocking first: a torrent that already has info answers immediately,
	// WITHOUT entering the select below. If GotInfo closed at the exact instant
	// a deadline fires, a select between two ready channels picks randomly —
	// making "already has info" deterministic means a concurrent re-Add of the
	// same magnet can never lose that race and Drop() a handle the other Add
	// just registered.
	select {
	case <-t.GotInfo():
		return nil
	default:
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-t.GotInfo():
		return nil
	case <-waitCtx.Done():
		// Metadata may have landed exactly as the deadline fired, and the
		// GotInfo channel cannot arbitrate then (Drop closes it with
		// errTorrentClosed) — trust the info itself. This keeps a failed Add
		// from Dropping a handle a concurrent Add of the same magnet just
		// registered.
		if t.Info() != nil {
			return nil
		}
		return fmt.Errorf("%w (%s)", ErrMetadataTimeout, timeout)
	}
}

func (s *Streamer) registerTorrent(t *torrent.Torrent) *TorrentInfo {
	return s.registerOpen(t, false)
}

func (s *Streamer) registerOpen(t *torrent.Torrent, preview bool) *TorrentInfo {
	now := time.Now()
	s.mu.Lock()
	e, ok := s.active[t.InfoHash()]
	// A second preview may share an untouched preview. Never reclaim an
	// entry after a real read, a foreground Add, or a replacement handle.
	owned := preview && (!ok || (e.t == t && !e.resolvedAt.IsZero() && e.lastAccess.Equal(e.resolvedAt)))
	if ok {
		// Already active — REUSE the entry. A re-Add of an active torrent
		// (prefetching another file of the SAME torrent, a health probe, VLC
		// resolving info) must NOT discard the live viewer lease / pause /
		// priority state. Overwriting it reset viewers→0, so the next
		// ReleaseViewer scheduled a drop while playback was still going.
		e.t = t
		e.lastAccess = now
		s.enforceLimitsLocked(e, now)
	} else {
		e = &entry{t: t, lastAccess: now, lastSampleAt: now}
		s.active[t.InfoHash()] = e
	}
	e.resolvedAt = time.Time{}
	if owned {
		e.resolvedAt = now
	}
	s.mu.Unlock()
	s.ApplyTorrentLimits(t.InfoHash())
	if !s.IsRelocated(t.InfoHash()) || s.loadCachedMetainfo(t.InfoHash()) == nil {
		s.persistMetainfo(t)
	}
	s.maybePersistSeed(t)
	info := s.buildInfo(e, true)
	if s.cache != nil {
		dbc, cancel := dbCtx()
		_ = s.cache.Set(dbc, info)
		cancel()
	}
	return info
}

func (s *Streamer) injectJackettAPIKey(torrentURL string) string {
	addr, apiKey := s.jackett()
	if addr == "" || apiKey == "" {
		return torrentURL
	}
	u, err := url.Parse(torrentURL)
	if err != nil {
		return torrentURL
	}
	if got, ok := jackettAddrFromParsed(u); !ok || got != addr {
		return torrentURL
	}
	if u.Query().Get("apikey") != "" {
		return torrentURL
	}
	q := u.Query()
	q.Set("apikey", apiKey)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Streamer) addFromCapturedMagnet(magnet string, ds *DownloadStorageSpec) (*torrent.Torrent, error) {
	t, err := s.addMagnet(magnet, ds)
	if err != nil {
		return nil, fmt.Errorf("add magnet from redirect: %w", err)
	}
	return t, nil
}

func (s *Streamer) addFromFetchedMetainfo(mi *metainfo.MetaInfo, host string, ds *DownloadStorageSpec) (*torrent.Torrent, *metainfo.MetaInfo, error) {
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return nil, nil, fmt.Errorf("%w from %s: metainfo spec: %w", ErrTorrentFetch, host, err)
	}
	if ds != nil {
		spec.Storage = s.downloadStorage(*ds)
	}
	t, _, err := s.addSpec(spec)
	return t, mi, err
}

// addFromTorrentURL handles a HTTP(S) URL that may either:
//   - Serve a .torrent file directly (binary bencoded body)
//   - Respond with a 301/302 redirect pointing to a magnet: URI
//
// The second case is what Jackett does for many providers (e.g., torrentdownload):
// the `/dl/...` endpoint redirects to `magnet:?xt=urn:btih:...`. The default Go
// http.Client follows the redirect and chokes on the magnet scheme.
//
// We detect the magnet redirect via CheckRedirect, capture the magnet URL, and
// add via AddMagnet instead of trying to fetch.
func (s *Streamer) addFromTorrentURL(ctx context.Context, torrentURL string, ds *DownloadStorageSpec) (*torrent.Torrent, *metainfo.MetaInfo, error) {
	got, err := s.fetchTorrentURL(ctx, torrentURL)
	if err != nil {
		return nil, nil, err
	}
	if got.magnet != "" {
		t, err := s.addFromCapturedMagnet(got.magnet, ds)
		return t, nil, err
	}
	return s.addFromFetchedMetainfo(got.mi, got.host, ds)
}

// fetchedTorrent is what an indexer link answered: a redirect to a magnet OR a
// parsed .torrent (host names the server that served it, for errors).
type fetchedTorrent struct {
	magnet string
	mi     *metainfo.MetaInfo
	host   string
}

// fetchTorrentURL GETs an indexer link through the SSRF guard (netguard) and
// returns the magnet it redirected to or the parsed .torrent. Errors are
// ErrTorrentFetch and name the host only.
func (s *Streamer) fetchTorrentURL(ctx context.Context, torrentURL string) (fetchedTorrent, error) {
	var capturedMagnet string
	link := torrentURL

	torrentURL = s.injectJackettAPIKey(torrentURL)
	httpClient := newSSRFGuardedClient(s.TrustedFetchAddrs(), &capturedMagnet)

	req, err := http.NewRequestWithContext(ctx, "GET", torrentURL, nil)
	if err != nil {
		return fetchedTorrent{}, torrentFetchErr(urlHost(torrentURL), httpretry.RedactURL(err))
	}
	// Retry transient failures AND 404: an indexer that just published a release
	// often 404s the .torrent link for a few seconds before it propagates — the
	// "torrent URL returned 404" the user hit on a fresh card.
	resp, err := httpretry.Do(ctx, httpClient, req, httpretry.Policy{
		RetryOn: httpretry.RetryOnStatuses(http.StatusNotFound),
	})
	if err != nil {
		return fetchedTorrent{}, torrentFetchErr(urlHost(torrentURL), err)
	}
	defer resp.Body.Close()

	if capturedMagnet != "" {
		s.links.put(link, capturedMagnet)
		return fetchedTorrent{magnet: capturedMagnet}, nil
	}
	host := responseHost(resp)
	if resp.StatusCode != http.StatusOK {
		return fetchedTorrent{}, fmt.Errorf("%w from %s: HTTP %d", ErrTorrentFetch, host, resp.StatusCode)
	}
	mi, err := torrentcap.Load(ctx, resp.Body)
	if err != nil {
		return fetchedTorrent{}, fmt.Errorf("%w from %s: parse: %w", ErrTorrentFetch, host, err)
	}
	got := fetchedTorrent{mi: mi, host: host}
	s.links.put(link, got.portable())
	return got, nil
}
