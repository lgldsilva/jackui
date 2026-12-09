package publicationbridge

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// #350: with a fixed JACKUI_PUBLICATION_SWARM_PORT configured (for a
// firewall rule), simultaneous swarm Sources must not collide on the one
// port — the stager allocates from the base port's range instead, and an
// exhausted range falls back to an ephemeral port rather than failing.
func TestSwarmPortAllocationSharesRange(t *testing.T) {
	s := &Stager{portsInUse: map[int]bool{}}
	cfg := &publicationstream.SwarmConfig{ListenPort: 42070}

	first := s.allocateSwarmPort(cfg)
	if first != 42070 {
		t.Fatalf("first allocation = %d, want the configured base 42070", first)
	}
	second := s.allocateSwarmPort(cfg)
	if second != 42071 {
		t.Fatalf("second allocation = %d, want next in range 42071", second)
	}
	s.releaseSwarmPort(first)
	if got := s.allocateSwarmPort(cfg); got != 42070 {
		t.Fatalf("allocation after release = %d, want reused 42070", got)
	}
}

func TestSwarmPortAllocationZeroBaseStaysEphemeral(t *testing.T) {
	s := &Stager{portsInUse: map[int]bool{}}
	if got := s.allocateSwarmPort(&publicationstream.SwarmConfig{ListenPort: 0}); got != 0 {
		t.Fatalf("zero base allocation = %d, want 0 (ephemeral)", got)
	}
	if got := s.allocateSwarmPort(nil); got != 0 {
		t.Fatalf("nil swarm allocation = %d, want 0", got)
	}
}

func TestSwarmPortAllocationExhaustedRangeFallsBackToEphemeral(t *testing.T) {
	s := &Stager{portsInUse: map[int]bool{}}
	for p := 42070; p < 42070+swarmPortRange; p++ {
		s.portsInUse[p] = true
	}
	if got := s.allocateSwarmPort(&publicationstream.SwarmConfig{ListenPort: 42070}); got != 0 {
		t.Fatalf("exhausted range allocation = %d, want 0 (ephemeral fallback)", got)
	}
}
