package streamer

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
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

// trackerRefusals counts, per torrent and tracker host, the announces refused
// in a row. Only trackers that answered are here.
type trackerRefusals struct {
	mu     sync.Mutex
	counts map[metainfo.Hash]map[string]int
}

// record notes one announce outcome. A network or HTTP failure says nothing
// about the torrent and changes nothing.
func (r *trackerRefusals) record(h metainfo.Hash, host string, err error) {
	refused := err != nil && strings.HasPrefix(err.Error(), refusedError)
	if err != nil && !refused {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	hosts := r.counts[h]
	before := hosts[host]
	if hosts == nil {
		hosts = map[string]int{}
		if r.counts == nil {
			r.counts = map[metainfo.Hash]map[string]int{}
		}
		r.counts[h] = hosts
	}
	if !refused {
		hosts[host] = 0
		if before >= refusalsToReport {
			slog.Info("tracker accepts the torrent again", "torrent", h.HexString()[:8], "tracker", host)
		}
		return
	}
	hosts[host] = min(before+1, refusalsToReport)
	if before == refusalsToReport-1 {
		slog.Warn("tracker refuses the torrent", "torrent", h.HexString()[:8], "tracker", host, "reason", refusalKind(err.Error()))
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
	for host, n := range r.counts[h] {
		if !wanted(host) {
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
	_, active := s.active[hash]
	s.mu.Unlock()
	if !active {
		s.refusals.forget(hash) // a last announce may have come in after the drop
		return false
	}
	return s.refusals.refused(hash, func(host string) bool { return seedHostAllowed(host, trackers) })
}

// announceHandler is the torrent client's slog handler: silent like the
// client's Logger (nothing below Critical), except that the logger the client
// derives for one announce also hands its outcome to the refusals.
type announceHandler struct {
	slog.Handler
	refusals *trackerRefusals
	hash     metainfo.Hash
	host     string
}

func (h announceHandler) announce() bool { return h.host != "" && !h.hash.IsZero() }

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
			if u, err := url.Parse(fmt.Sprint(a.Value.Resolve())); err == nil {
				h.host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			}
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
			h.refusals.record(h.hash, h.host, err)
			return false
		})
	}
	if !h.Handler.Enabled(ctx, rec.Level) {
		return nil
	}
	return h.Handler.Handle(ctx, rec)
}
