package publicationbridge

import (
	"bytes"
	"context"
	"slices"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/netguard"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// swarmPortRange bounds how many consecutive listen ports the stager hands
// out from a configured base port: a fixed JACKUI_PUBLICATION_SWARM_PORT is
// a firewall-friendly range base (base..base+255), not a single port only
// one swarm Source could ever hold (#350).
const swarmPortRange = 256

// allocateSwarmPort picks the listen port for one swarm Source: 0 (the
// caller's ephemeral choice) for loopback mode or a zero base, else the
// first free port in [base, base+swarmPortRange), marked in use until
// releaseSwarmPort. An exhausted range falls back to 0 (ephemeral) rather
// than failing the publication.
func (s *Stager) allocateSwarmPort(c *publicationstream.SwarmConfig) int {
	if c == nil || c.ListenPort == 0 {
		return 0
	}
	s.portsMu.Lock()
	defer s.portsMu.Unlock()
	if s.portsInUse == nil {
		s.portsInUse = map[int]bool{}
	}
	for port := c.ListenPort; port < c.ListenPort+swarmPortRange && port <= 65535; port++ {
		if !s.portsInUse[port] {
			s.portsInUse[port] = true
			return port
		}
	}
	return 0
}

func (s *Stager) releaseSwarmPort(port int) {
	if port == 0 {
		return
	}
	s.portsMu.Lock()
	delete(s.portsInUse, port)
	s.portsMu.Unlock()
}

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
func (s *Stager) swarmFor(ctx context.Context, doc []byte) *publicationstream.SwarmConfig {
	out := cloneSwarm(s.cfg.Swarm)
	if out == nil {
		return nil
	}
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		return out
	}
	var candidates []string
	for _, tr := range mi.UpvertedAnnounceList().DistinctValues() {
		if publicationstream.ValidTracker(tr) == nil && !slices.Contains(out.Trackers, tr) {
			candidates = append(candidates, tr)
		}
	}
	out.Trackers = append(out.Trackers, netguard.PublicURLs(ctx, candidates, s.cfg.TrackerAllowed)...)
	return out
}
