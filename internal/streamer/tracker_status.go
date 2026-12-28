package streamer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
// of an announce; TestTrackerRefusal runs a real client, so a rename there fails.
const (
	announcedMessage = "announced"
	announceHashAttr = "short infohash"
	announceURLAttr  = "url"
	trackerURLAttr   = "trackerUrl"
	announceErrAttr  = "err"
	refusedError     = "tracker gave failure reason"
	udpConnectError  = "write error: "
)

// refusalKinds classifies a tracker's words by what they contain. The words
// themselves are never kept: a tracker may repeat the passkey in them.
var refusalKinds = []struct {
	kind  string
	words []string
}{
	{"unknown passkey", []string{"passkey", "pass key", "authkey"}},
	{"unregistered torrent", []string{"unregistered", "not registered", "não registrado", "nao registrado", "torrent not found", "torrent não encontrado", "unknown torrent", "infohash", "info_hash", "info hash"}},
	{"client not allowed", []string{"client is not", "client not", "banned client", "client banned", "cliente não", "cliente nao"}},
	{"account blocked", []string{"disabled", "banned", "banido", "account", "conta "}},
}

func refusalKind(words string) string {
	words = strings.ToLower(words)
	for _, k := range refusalKinds {
		for _, w := range k.words {
			if strings.Contains(words, w) {
				return k.kind
			}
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
	sum := sha256.Sum256([]byte(raw))
	return endpoint{host: strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), id: [8]byte(sum[:8])}
}

// trackerRefusals counts, per torrent and tracker, the announces refused in a
// row. Only trackers that answered are here.
type trackerRefusals struct {
	mu     sync.Mutex
	counts map[metainfo.Hash]map[endpoint]int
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
	if r.counts == nil {
		r.counts = map[metainfo.Hash]map[endpoint]int{}
	}
	for _, h := range hashes {
		if r.counts[h] == nil {
			r.counts[h] = map[endpoint]int{}
		}
	}
}

// forget is nil-safe, like watch: a Streamer built without a client has none.
func (r *trackerRefusals) forget(h metainfo.Hash) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.counts, h)
	r.mu.Unlock()
}

// forgetExcept forgets the torrents that never became active (an add that
// failed): nothing drops those.
func (r *trackerRefusals) forgetExcept(running func(metainfo.Hash) bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	watched := slices.Collect(maps.Keys(r.counts))
	r.mu.Unlock()
	for _, h := range watched {
		if !running(h) { // takes the client's lock: never under r.mu
			r.forget(h)
		}
	}
}

// record notes the outcome of one announce.
func (r *trackerRefusals) record(h metainfo.Hash, tracker endpoint, err error) {
	reason := ""
	if err != nil {
		if reason = refusalOf(err); reason == "" {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	trackers := r.counts[h]
	if trackers == nil {
		return
	}
	before := trackers[tracker]
	if err == nil {
		trackers[tracker] = 0
		if before >= refusalsToReport {
			slog.Info("a tracker accepts the torrent again", "torrent", h.HexString()[:8])
		}
		return
	}
	trackers[tracker] = min(before+1, refusalsToReport)
	if before == refusalsToReport-1 {
		slog.Warn("a tracker refuses the torrent", "torrent", h.HexString()[:8], "reason", reason)
	}
}

// refused: some wanted tracker answered, and every one that did refuses.
func (r *trackerRefusals) refused(h metainfo.Hash, wanted func(host string) bool) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for tracker, n := range r.counts[h] {
		if !wanted(tracker.host) {
			continue
		}
		if n < refusalsToReport {
			return false
		}
		found = true
	}
	return found
}

// TrackerRefused reports whether the seed-trackers of an active torrent turn it
// down: it runs, but seeds nothing they count.
func (s *Streamer) TrackerRefused(hash metainfo.Hash) bool {
	s.mu.Lock()
	trackers := s.seedTrackers
	s.mu.Unlock()
	return s.refusals.refused(hash, func(host string) bool { return seedHostAllowed(host, trackers) })
}

// announceHandler is the torrent client's slog handler: silent like the
// client's Logger (nothing below Critical), except that the logger the client
// derives for one announce also hands its outcome to the refusals.
type announceHandler struct {
	slog.Handler
	refusals *trackerRefusals
	hash     metainfo.Hash
	tracker  endpoint
}

func (h announceHandler) announce() bool { return h.tracker.host != "" && !h.hash.IsZero() }

func (h announceHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.announce() || h.Handler.Enabled(ctx, l)
}

// WithAttrs keeps the tracker's URL from the logger underneath: it may carry
// the passkey, and the library's own GO_LOG setting can turn that logger on.
func (h announceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	pass := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		switch a.Key {
		case announceHashAttr:
			b, err := hex.DecodeString(fmt.Sprint(a.Value.Resolve()))
			if err == nil && len(b) == len(h.hash) {
				copy(h.hash[:], b)
			}
		case announceURLAttr, trackerURLAttr:
			h.tracker = endpointOf(fmt.Sprint(a.Value.Resolve()))
			continue
		}
		pass = append(pass, a)
	}
	h.Handler = h.Handler.WithAttrs(pass)
	return h
}

func (h announceHandler) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

// Handle takes the outcome from an announce's records and passes none of them
// on: they hold the request, the tracker's words and the URL.
func (h announceHandler) Handle(ctx context.Context, rec slog.Record) error {
	if !h.announce() {
		if !h.Handler.Enabled(ctx, rec.Level) {
			return nil
		}
		return h.Handler.Handle(ctx, rec)
	}
	if rec.Message == announcedMessage {
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key != announceErrAttr {
				return true
			}
			err, _ := a.Value.Any().(error)
			h.refusals.record(h.hash, h.tracker, err)
			return false
		})
	}
	return nil
}
