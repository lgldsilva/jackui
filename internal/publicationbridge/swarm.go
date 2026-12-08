package publicationbridge

import (
	"bytes"
	"context"
	"slices"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/netguard"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// cloneSwarm copies c so the caller cannot change a running stager's mode.
func cloneSwarm(c *publicationstream.SwarmConfig) *publicationstream.SwarmConfig {
	if c == nil {
		return nil
	}
	out := *c
	out.Trackers = slices.Clone(c.Trackers)
	return &out
}

// swarmFor is the swarm configuration of one body's Source: the stager's,
// announcing also to the admitted metainfo doc's trackers that swarm mode
// accepts AND TrackerAllowed passes — the Source announces to this list
// only, never to the metainfo's own (it may carry a magnet's tr= URLs on
// private addresses). The doc
// was already loaded by the admission, so a parse error cannot happen in
// practice and would only drop the metainfo's trackers. nil in loopback
// mode.
func (s *Stager) swarmFor(doc []byte) *publicationstream.SwarmConfig {
	out := cloneSwarm(s.cfg.Swarm)
	if out == nil {
		return nil
	}
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		return out
	}
	allowed := s.cfg.TrackerAllowed
	if allowed == nil {
		allowed = func(tr string) bool { return netguard.PublicURLHost(context.Background(), nil, tr) }
	}
	for _, tr := range mi.UpvertedAnnounceList().DistinctValues() {
		if publicationstream.ValidTracker(tr) == nil && !slices.Contains(out.Trackers, tr) && allowed(tr) {
			out.Trackers = append(out.Trackers, tr)
		}
	}
	return out
}
