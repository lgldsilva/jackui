package streamer

import (
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestSetPeerLimit(t *testing.T) {
	s := ctlStreamer(t, Config{MaxConnsPerTorrent: 120})
	tor := ctlAdd(t, s, "limited")
	hash := tor.InfoHash()
	if got := s.PeerLimit(hash); got != 120 {
		t.Errorf("default limit = %d, want 120", got)
	}
	if s.SetPeerLimit(hash, 0) == nil || s.SetPeerLimit(metainfo.Hash{}, 5) == nil {
		t.Error("accepted a zero limit or an unknown torrent")
	}
	if err := s.SetPeerLimit(hash, 1<<30); err != nil || s.PeerLimit(hash) != MaxPeerLimit {
		t.Errorf("huge limit = %d (%v), want it bounded", s.PeerLimit(hash), err)
	}
	if err := s.SetPeerLimit(hash, 40); err != nil {
		t.Fatal(err)
	}
	// SetMaxEstablishedConns returns the limit it replaces.
	if got := tor.SetMaxEstablishedConns(1); got != 40 {
		t.Errorf("running torrent has %d conns, want 40", got)
	}
	s.PauseAll()
	if err := s.SetPeerLimit(hash, 60); err != nil {
		t.Fatal(err)
	}
	if got := tor.SetMaxEstablishedConns(0); got != 0 {
		t.Errorf("paused torrent resumed with %d conns", got)
	}
	s.ResumeAll()
	if got := tor.SetMaxEstablishedConns(1); got != 60 {
		t.Errorf("resumed with %d conns, want 60", got)
	}
}
