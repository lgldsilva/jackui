package streamer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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
	announceErrAttr  = "err"
	refusedError     = "tracker gave failure reason"
)

// refusalKinds classifies a tracker's words by what they contain. The words
// themselves are never kept: a tracker may repeat the passkey in them.
var refusalKinds = []struct {
	kind  string
	words []string
}{
	{"unknown passkey", []string{"passkey", "pass key", "authkey"}},
	{"unregistered torrent", []string{"unregistered", "not registered", "não registrado", "nao registrado", "not found", "não encontrado", "unknown torrent", "infohash"}},
	{"client not allowed", []string{"client", "cliente"}},
}

func refusalKind(reason string) string {
	reason = strings.ToLower(reason)
	for _, k := range refusalKinds {
		for _, w := range k.words {
			if strings.Contains(reason, w) {
				return k.kind
			}
		}
	}
	return "other"
}

// refusalOf is what the tracker itself said when it turned the announce down.
// A network, protocol or HTTP failure is not a refusal, nor is a UDP tracker
// asking for a new connection.
func refusalOf(err error) (reason string, refused bool) {
	if err == nil {
		return "", false
	}
	var answer udp.ErrorResponse
	if errors.As(err, &answer) {
		return answer.Message, !strings.HasPrefix(strings.ToLower(answer.Message), "connection id")
	}
	reason = err.Error()
	return reason, strings.HasPrefix(reason, refusedError)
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
	// active: the torrent runs. The client still announces that a torrent
	// stopped after it was dropped, which says nothing of a later activation.
	active func(metainfo.Hash) bool

	mu     sync.Mutex
	counts map[metainfo.Hash]map[endpoint]int
}

// record notes the outcome of one announce.
func (r *trackerRefusals) record(h metainfo.Hash, tracker endpoint, err error) {
	reason, refused := refusalOf(err)
	if (err != nil && !refused) || !r.active(h) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.counts == nil {
		r.counts = map[metainfo.Hash]map[endpoint]int{}
	}
	trackers := r.counts[h]
	if trackers == nil {
		trackers = map[endpoint]int{}
		r.counts[h] = trackers
	}
	before := trackers[tracker]
	if !refused {
		trackers[tracker] = 0
		if before >= refusalsToReport {
			slog.Info("a tracker accepts the torrent again", "torrent", h.HexString()[:8])
		}
		return
	}
	trackers[tracker] = min(before+1, refusalsToReport)
	if before == refusalsToReport-1 {
		slog.Warn("a tracker refuses the torrent", "torrent", h.HexString()[:8], "reason", refusalKind(reason))
	}
}

// forget is nil-safe: a Streamer built without a client has no refusals.
func (r *trackerRefusals) forget(h metainfo.Hash) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.counts, h)
	r.mu.Unlock()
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

func (s *Streamer) isActive(hash metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[hash]
	return ok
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

func (h announceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(attrs)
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

func (h announceHandler) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

func (h announceHandler) Handle(ctx context.Context, rec slog.Record) error {
	if h.announce() && rec.Message == announcedMessage {
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key != announceErrAttr {
				return true
			}
			err, _ := a.Value.Any().(error)
			h.refusals.record(h.hash, h.tracker, err)
			return false
		})
	}
	if !h.Handler.Enabled(ctx, rec.Level) {
		return nil
	}
	return h.Handler.Handle(ctx, rec)
}
