package streamer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/tracker/udp"
)

// refusalsToReport: a tracker that turns a torrent down this many times in a
// row, with a reason of its own, does not know it (any more).
const refusalsToReport = 3

// What the torrent library calls its announce log record and the attributes
// of the logger it makes for each announce. Its API does not expose the outcome
// of an announce; TestTrackerRefusalOfARealClient runs a real client, so a rename there fails.
const (
	announcedMessage = "announced"
	announceHashAttr = "short infohash"
	announceURLAttr  = "url"
	announceErrAttr  = "err"
	refusedError     = "tracker gave failure reason"
	udpConnectError  = "write error: "
)

// refusalKinds classifies a tracker's words by the subject they name. The words
// themselves are never kept: a tracker may repeat the passkey in them.
var refusalKinds = []struct {
	kind     string
	subjects []string
}{
	{"unknown passkey", []string{"passkey", "pass key", "authkey"}},
	{"unregistered torrent", []string{"torrent", "infohash", "info_hash", "info hash"}},
	{"client not allowed", []string{"client"}},
	{"account blocked", []string{"account", "conta ", "user", "usuário"}},
}

var (
	// rejections: what makes a subject's mention a refusal.
	rejections = []string{"not ", "não ", "nao ", "invalid", "inválid", "unknown", "unregistered", "disabled", "banned", "banid", "desativad"}
	// passing: an answer that asks to come back is no refusal, whatever it names.
	passing = []string{"too many", "try again", "tente novamente", "later", "mais tarde", "busy", "temporar", "rate limit", "unavailable", "overload"}
)

func refusalKind(words string) string {
	words = strings.ToLower(words)
	says := func(any []string) bool {
		return slices.ContainsFunc(any, func(w string) bool { return strings.Contains(words, w) })
	}
	if says(passing) || !says(rejections) {
		return ""
	}
	for _, k := range refusalKinds {
		if says(k.subjects) {
			return k.kind
		}
	}
	return ""
}

// refusalOf is why the tracker turned the torrent down, "" when it did not say
// so: a network, protocol or HTTP failure, a UDP tracker refusing the
// connection (the library reports it as failing to write the announce), or an
// answer about something else (busy, too many requests).
func refusalOf(err error) string {
	var answer udp.ErrorResponse
	switch text := err.Error(); {
	case strings.HasPrefix(text, refusedError):
		return refusalKind(strings.TrimPrefix(text, refusedError))
	case errors.As(err, &answer) && !strings.Contains(text, udpConnectError):
		return refusalKind(answer.Message)
	}
	return ""
}

// endpoint is one tracker URL: its host, to tell the seed-trackers, and a
// digest of the whole of it (two trackers may share a host). The URL itself,
// the host too, may carry the passkey: neither is ever logged.
type endpoint struct {
	host string
	id   [8]byte
}

func endpointOf(raw string) endpoint {
	u, err := url.Parse(raw)
	if err != nil {
		return endpoint{}
	}
	sum := sha256.Sum256([]byte(u.String())) // as the client writes it
	return endpoint{host: strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), id: [8]byte(sum[:8])}
}

// announcersOf lists the endpoints the client announces a tracker of the
// torrent to: a udp:// one twice, over IPv4 and IPv6, each with its own outcome.
func announcersOf(raw string) []endpoint {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "udp" {
		return []endpoint{endpointOf(raw)}
	}
	var out []endpoint
	for _, family := range []string{"udp4", "udp6"} {
		u.Scheme = family
		out = append(out, endpointOf(u.String()))
	}
	return out
}

// standing is what one tracker answered about one torrent.
type standing struct {
	inARow  int
	refuses bool // from refusalsToReport in a row until it accepts
}

// watched is a running torrent. Only trackers that answered are in it.
type watched struct {
	trackers map[endpoint]standing
	added    int // times watch saw it, so that forgetExcept notices a new add
}

// trackerRefusals counts, per torrent and tracker, the announces refused in a
// row.
type trackerRefusals struct {
	mu       sync.Mutex
	torrents map[metainfo.Hash]*watched
}

// watch starts counting for a torrent about to be added; one already watched
// keeps its counts. Only watched torrents are recorded: the client announces a
// dropped one once more ("stopped").
func (r *trackerRefusals) watch(hashes ...metainfo.Hash) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.torrents == nil {
		r.torrents = map[metainfo.Hash]*watched{}
	}
	for _, h := range hashes {
		if r.torrents[h] == nil {
			r.torrents[h] = &watched{trackers: map[endpoint]standing{}}
		}
		r.torrents[h].added++
	}
}

// forget is nil-safe, like watch: a Streamer built without a client has none.
func (r *trackerRefusals) forget(h metainfo.Hash) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.torrents, h)
	r.mu.Unlock()
}

// forgetExcept forgets the torrents that never became active (an add that
// failed): nothing drops those. One added meanwhile stays.
func (r *trackerRefusals) forgetExcept(running func(metainfo.Hash) bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	seen := make(map[metainfo.Hash]int, len(r.torrents))
	for h, w := range r.torrents {
		seen[h] = w.added
	}
	r.mu.Unlock()
	for h, added := range seen {
		if running(h) { // takes the client's lock: never under r.mu
			continue
		}
		r.mu.Lock()
		if w := r.torrents[h]; w != nil && w.added == added {
			delete(r.torrents, h)
		}
		r.mu.Unlock()
	}
}

// record notes the outcome of one announce. A failure that is no refusal ends
// the row, not a refusal already established.
func (r *trackerRefusals) record(h metainfo.Hash, tracker endpoint, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.torrents[h]
	if w == nil {
		return
	}
	now, answered := w.trackers[tracker]
	if err == nil {
		if now.refuses {
			slog.Info("a tracker accepts the torrent again", "torrent", h.HexString()[:8])
		}
		w.trackers[tracker] = standing{}
		return
	}
	reason := refusalOf(err)
	if reason == "" {
		if answered {
			now.inARow = 0
			w.trackers[tracker] = now
		}
		return
	}
	now.inARow++
	if now.inARow >= refusalsToReport && !now.refuses {
		now.refuses = true
		slog.Warn("a tracker refuses the torrent", "torrent", h.HexString()[:8], "reason", reason)
	}
	w.trackers[tracker] = now
}

// any: some tracker refuses the torrent.
func (r *trackerRefusals) any(h metainfo.Hash) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.torrents[h]; w != nil {
		for _, now := range w.trackers {
			if now.refuses {
				return true
			}
		}
	}
	return false
}

// refused: some of these trackers answered, and every one that did refuses. A
// UDP tracker accepting over one of IPv4 and IPv6 accepts; a family without an
// answer (no route) says nothing.
func (r *trackerRefusals) refused(h metainfo.Hash, among []endpoint) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, found := r.torrents[h], false
	if w == nil {
		return false
	}
	for _, tracker := range among {
		now, answered := w.trackers[tracker]
		if answered && !now.refuses {
			return false
		}
		found = found || answered
	}
	return found
}

// TrackerRefused reports whether the seed-trackers a torrent has now (they may
// have been replaced) turn it down: it runs, but seeds nothing they count.
// An owner whose replacement .torrent runs is told about that one: it announces
// to the tracker that turned the seed's own down.
func (s *Streamer) TrackerRefused(hash metainfo.Hash, owner int64) bool {
	if tw := s.twinOf(hash); tw != nil && tw.from.owner == owner {
		hash = tw.t.InfoHash()
	}
	if !s.refusals.any(hash) {
		return false
	}
	t, ok := s.client.Torrent(hash)
	if !ok {
		return false
	}
	s.mu.Lock()
	allowed := s.seedTrackers
	s.mu.Unlock()
	var among []endpoint
	mi := t.Metainfo()
	for _, tier := range mi.AnnounceList {
		for _, raw := range tier {
			if e := announcersOf(raw); seedHostAllowed(e[0].host, allowed) {
				among = append(among, e...)
			}
		}
	}
	return s.refusals.refused(hash, among)
}

// announceHandler is the torrent client's slog handler. It takes the outcome of
// each announce and writes nothing at all: the client is meant to be silent, and
// its records hold tracker URLs, requests and answers, any of which may carry
// the passkey.
type announceHandler struct {
	refusals *trackerRefusals
	hash     metainfo.Hash
	tracker  endpoint
}

func (h announceHandler) Enabled(context.Context, slog.Level) bool {
	return h.tracker.host != "" && !h.hash.IsZero()
}

func (h announceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	for _, a := range attrs {
		switch a.Key {
		case announceHashAttr:
			b, err := hex.DecodeString(fmt.Sprint(a.Value.Resolve()))
			if err == nil && len(b) == len(h.hash) {
				copy(h.hash[:], b)
			}
		case announceURLAttr:
			h.tracker = endpointOf(fmt.Sprint(a.Value.Resolve()))
		}
	}
	return h
}

func (h announceHandler) WithGroup(string) slog.Handler { return h }

func (h announceHandler) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Message != announcedMessage || !h.Enabled(ctx, rec.Level) {
		return nil
	}
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key != announceErrAttr {
			return true
		}
		err, _ := a.Value.Any().(error)
		h.refusals.record(h.hash, h.tracker, err)
		return false
	})
	return nil
}
