package publicationbridge

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// Swarm mode needs no static peer; loopback mode still does.
func TestNewAcceptsEmptyPeersOnlyInSwarmMode(t *testing.T) {
	fx := buildFixture(t, 11)
	cfg := fx.config(&mapOrigins{})
	cfg.Peers = nil
	if _, err := New(cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("loopback mode without peers: %v, want ErrInvalid", err)
	}
	sw := publicationstream.DefaultSwarmConfig()
	cfg.Swarm = &sw
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("swarm mode without peers: %v", err)
	}
	_ = s.Close()
	sw.Trackers = []string{"udp://mutated.example:1/announce"}
	if len(s.cfg.Swarm.Trackers) != 0 {
		t.Fatal("the stager kept the caller's SwarmConfig instead of a copy")
	}
}

// A swarm-mode stager reads through the same pass; the node's own loopback
// client, given as a static peer, stays reachable under the private-peer
// blocklist because static peers are exempt from it.
func TestSwarmStagerReadsWithPrivatePeersBlocked(t *testing.T) {
	fx := buildFixture(t, 12)
	sw := publicationstream.DefaultSwarmConfig()
	sw.UseDHT = false
	sw.StallTimeout = 30 * time.Second
	s := fx.stager(t, func(c *Config) {
		c.Swarm = &sw
		c.TrackerAllowed = func(_ context.Context, tr string) bool { return !strings.Contains(tr, "lan.example") }
	})
	pass, err := publicationintent.ObservePass(withTimeout(t), s, fx.request(1), nil)
	if err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	if pass.SHA256() != fx.sha(1) {
		t.Fatalf("observed %s, want %s", pass.SHA256(), fx.sha(1))
	}
	if fx.seederConns() == 0 {
		t.Fatal("the pass never reached the static peer")
	}
}

// Each body's Source announces to the configured trackers plus the ones the
// admitted metainfo carries, deduplicated; one swarm mode refuses is dropped.
func TestSwarmForMergesTheMetainfoTrackers(t *testing.T) {
	fx := buildFixture(t, 13)
	mi, err := metainfo.Load(bytes.NewReader(fx.doc))
	if err != nil {
		t.Fatal(err)
	}
	mi.Announce = "udp://a.example:1/announce"
	mi.AnnounceList = [][]string{{"udp://a.example:1/announce", "http://b.example/announce"}, {"https://c.example/announce", "wss://d.example/announce", "http://lan.example/announce"}}
	var doc bytes.Buffer
	if err := mi.Write(&doc); err != nil {
		t.Fatal(err)
	}
	sw := publicationstream.DefaultSwarmConfig()
	sw.Trackers = []string{"http://b.example/announce", "udp://own.example:2/announce"}
	s := fx.stager(t, func(c *Config) {
		c.Swarm = &sw
		c.TrackerAllowed = func(_ context.Context, tr string) bool { return !strings.Contains(tr, "lan.example") }
	})
	got := s.swarmFor(context.Background(), doc.Bytes())
	want := []string{"http://b.example/announce", "udp://own.example:2/announce", "udp://a.example:1/announce", "https://c.example/announce"}
	if !slices.Equal(got.Trackers, want) {
		t.Fatalf("trackers %v, want %v", got.Trackers, want)
	}
	if !got.BlockPrivatePeers || got == s.cfg.Swarm {
		t.Fatalf("swarmFor must return a copy of the stager's config: %+v", got)
	}
	if loop := fx.stager(t, nil); loop.swarmFor(context.Background(), doc.Bytes()) != nil {
		t.Fatal("loopback mode got a swarm config")
	}
}

// By default a tracker on a private address is never announced to.
func TestSwarmForDropsPrivateTrackersByDefault(t *testing.T) {
	fx := buildFixture(t, 13)
	mi, err := metainfo.Load(bytes.NewReader(fx.doc))
	if err != nil {
		t.Fatal(err)
	}
	mi.AnnounceList = [][]string{{"http://192.168.0.100:8989/api", "udp://127.0.0.1:6969", "http://93.184.216.34/announce"}}
	var doc bytes.Buffer
	if err := mi.Write(&doc); err != nil {
		t.Fatal(err)
	}
	sw := publicationstream.DefaultSwarmConfig()
	s := fx.stager(t, func(c *Config) { c.Swarm = &sw })
	if got := s.swarmFor(context.Background(), doc.Bytes()).Trackers; !slices.Equal(got, []string{"http://93.184.216.34/announce"}) {
		t.Fatalf("trackers %v, want only the public one", got)
	}
}
