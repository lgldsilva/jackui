package streamer

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// ─── parsePeerAddr: raw remote address validation ───────────────────────────
// Raw addresses are only ever exposed after passing this gate: IP:port with a
// literal IPv4/IPv6 address. Hostnames, garbage and out-of-range ports are
// rejected.

func TestParsePeerAddr_IPv4(t *testing.T) {
	ip, port, ok := parsePeerAddr("203.0.113.7:51469")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if ip != "203.0.113.7" {
		t.Errorf("ip = %q, want 203.0.113.7", ip)
	}
	if port != 51469 {
		t.Errorf("port = %d, want 51469", port)
	}
}

func TestParsePeerAddr_IPv6(t *testing.T) {
	ip, port, ok := parsePeerAddr("[2001:db8::1]:51469")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if ip != "2001:db8::1" {
		t.Errorf("ip = %q, want 2001:db8::1", ip)
	}
	if port != 51469 {
		t.Errorf("port = %d, want 51469", port)
	}
}

func TestParsePeerAddr_IPv4MappedIPv6Unmaps(t *testing.T) {
	ip, _, ok := parsePeerAddr("[::ffff:203.0.113.7]:51")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if ip != "203.0.113.7" {
		t.Errorf("ip = %q, want unmapped 203.0.113.7", ip)
	}
}

func TestParsePeerAddr_HostnameRejected(t *testing.T) {
	if _, _, ok := parsePeerAddr("tracker.example.com:80"); ok {
		t.Error("ok = true for hostname, want rejected")
	}
}

func TestParsePeerAddr_MissingPortRejected(t *testing.T) {
	if _, _, ok := parsePeerAddr("203.0.113.7"); ok {
		t.Error("ok = true without port, want rejected")
	}
}

func TestParsePeerAddr_BadPortRejected(t *testing.T) {
	for _, raw := range []string{"203.0.113.7:0", "203.0.113.7:70000", "203.0.113.7:x"} {
		if _, _, ok := parsePeerAddr(raw); ok {
			t.Errorf("ok = true for %q, want rejected", raw)
		}
	}
}

func TestParsePeerAddr_EmptyRejected(t *testing.T) {
	if _, _, ok := parsePeerAddr(""); ok {
		t.Error("ok = true for empty, want rejected")
	}
}

// ─── buildPeerSnapshots: masking + admin-only raw fields ─────────────────────

var peersTestHash = metainfo.Hash{0x1, 0x2, 0x3}

func TestBuildPeerSnapshots_AddrMaskedAlways(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{
		{network: "tcp", remoteAddr: "203.0.113.7:51469"},
		{network: "tcp", remoteAddr: "[2001:db8:abcd:12:34:56:78:9abc]:1234"},
	}, 0)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2", len(out))
	}
	if out[0].Addr != "203.0.113.0/24" {
		t.Errorf("addr = %q, want masked 203.0.113.0/24", out[0].Addr)
	}
	if out[1].Addr != "2001:db8:abcd::/48" {
		t.Errorf("addr = %q, want masked 2001:db8:abcd::/48", out[1].Addr)
	}
}

func TestBuildPeerSnapshots_IPPortTotalsClientNetwork(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{{
		network:    "tcp",
		remoteAddr: "203.0.113.7:51469",
		client:     "qBittorrent 4.6",
		uploaded:   4096,
	}, {
		network:    "utp",
		remoteAddr: "[2001:db8::1]:9999",
		downloaded: 8192,
	}}, 10)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2", len(out))
	}
	if out[0].IP != "203.0.113.7" || out[0].Port != 51469 {
		t.Errorf("ip/port = %q/%d, want 203.0.113.7/51469", out[0].IP, out[0].Port)
	}
	if out[1].IP != "2001:db8::1" || out[1].Port != 9999 {
		t.Errorf("ip/port = %q/%d, want 2001:db8::1/9999", out[1].IP, out[1].Port)
	}
	if out[0].Client != "qBittorrent 4.6" || out[0].Network != "tcp" || out[1].Network != "utp" {
		t.Errorf("client/network not carried: %q/%q/%q", out[0].Client, out[0].Network, out[1].Network)
	}
	// Totals feed the UI's direction-from-delta computation (direction is NOT
	// shipped by the backend) — they must be carried verbatim.
	if out[0].Uploaded != 4096 || out[1].Downloaded != 8192 {
		t.Errorf("totals not carried: uploaded=%d downloaded=%d", out[0].Uploaded, out[1].Downloaded)
	}
}

func TestBuildPeerSnapshots_InvalidAddrNoIPPortButConnID(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{{remoteAddr: "tracker.example.com:80"}}, 0)
	if len(out) != 1 {
		t.Fatalf("len = %d, want 1", len(out))
	}
	if out[0].IP != "" || out[0].Port != 0 {
		t.Errorf("ip/port = %q/%d, want empty/0 for unparsable addr", out[0].IP, out[0].Port)
	}
	if out[0].ConnID == "" {
		t.Error("connID empty, want a fallback identifier even without ip:port")
	}
	if out[0].Addr != "" {
		t.Errorf("addr = %q, want empty (mask of a hostname is empty)", out[0].Addr)
	}
}

func TestBuildPeerSnapshots_AvailabilityAndSeeder(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{{
		remoteAddr: "203.0.113.7:51469", pieceCount: 5,
	}, {
		remoteAddr: "203.0.113.8:51469", pieceCount: 10,
	}}, 10)
	if out[0].Availability != 0.5 || out[0].IsSeeder {
		t.Errorf("availability/isSeeder = %v/%v, want 0.5/false", out[0].Availability, out[0].IsSeeder)
	}
	if out[1].Availability != 1 || !out[1].IsSeeder {
		t.Errorf("availability/isSeeder = %v/%v, want 1/true", out[1].Availability, out[1].IsSeeder)
	}
}

// ─── conn identifiers: stable, ephemeral, distinguish duplicate prefixes ────

func TestPeerConnID_StableAndDistinctForDuplicatePrefixes(t *testing.T) {
	a1 := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-7")
	a1b := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-7")
	a2 := peerConnID(peersTestHash, "198.51.100.11:1234", "tcp", "conn-8") // same /24 mask, different peer
	if a1 != a1b {
		t.Error("connID not stable for the same connection")
	}
	if a1 == a2 {
		t.Error("connID collides for peers sharing the masked prefix")
	}
	if len(a1) < 8 {
		t.Errorf("connID %q too short to be collision-resistant", a1)
	}
}

// A reconnect re-uses the same address and transport: only the per-connection
// ephemeral component tells the two connections apart, so the UI can tell a
// reconnect from a still-live connection.
func TestPeerConnID_UniquePerConnection(t *testing.T) {
	first := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-1")
	reconnect := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-2")
	if first == reconnect {
		t.Error("connID identical for two connections on the same address — reconnects are indistinguishable")
	}
}

// TCP and uTP connections to the same address must not share an id even when
// everything else matches.
func TestPeerConnID_DistinguishesTransports(t *testing.T) {
	tcp := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-1")
	utp := peerConnID(peersTestHash, "198.51.100.10:1234", "utp", "conn-1")
	if tcp == utp {
		t.Error("connID identical for TCP and uTP connections to the same address")
	}
}

func TestBuildPeerSnapshots_DuplicateMaskedPrefixDistinctConnIDs(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{
		{remoteAddr: "198.51.100.10:1234"},
		{remoteAddr: "198.51.100.11:1234"},
	}, 0)
	if out[0].Addr != out[1].Addr {
		t.Fatalf("fixture: addrs %q/%q should share the mask", out[0].Addr, out[1].Addr)
	}
	if out[0].ConnID == out[1].ConnID {
		t.Error("duplicate masked prefix must still get distinct connIds")
	}
}

// ConnID is scoped per torrent AND connection: the same remote peer seen under
// two torrents (or by two users) must not share an identifier that could be
// used to track that peer across contexts.
func TestPeerConnID_ScopedPerTorrent(t *testing.T) {
	other := metainfo.Hash{0x9, 0x9, 0x9}
	sameTorrent := peerConnID(peersTestHash, "198.51.100.10:1234", "tcp", "conn-1")
	otherTorrent := peerConnID(other, "198.51.100.10:1234", "tcp", "conn-1")
	if sameTorrent == otherTorrent {
		t.Error("connID identical across torrents — usable as a cross-torrent tracking identifier")
	}
	if again := peerConnID(other, "198.51.100.10:1234", "tcp", "conn-1"); again != otherTorrent {
		t.Error("connID not stable for the same torrent+connection")
	}
}

// buildPeerSnapshots-level reconnect: same masked addr, same transport, same
// raw address — the per-connection component must still split the rows.
func TestBuildPeerSnapshots_ReconnectSameAddressDistinctConnID(t *testing.T) {
	out := buildPeerSnapshots(peersTestHash, []peerConnData{
		{remoteAddr: "198.51.100.10:1234", network: "tcp", connKey: "conn-1"},
		{remoteAddr: "198.51.100.10:1234", network: "tcp", connKey: "conn-2"},
	}, 0)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2", len(out))
	}
	if out[0].Addr != out[1].Addr {
		t.Fatalf("fixture: addrs %q/%q should share the mask", out[0].Addr, out[1].Addr)
	}
	if out[0].ConnID == out[1].ConnID {
		t.Error("two connections on the same address must get distinct connIds (reconnect)")
	}
}

// The internal snapshot must never leak a raw address through an accidental
// json.Marshal — IP/Port/ConnID are tagged json:"-".
func TestPeerSnapshot_MarshalNeverExposesRawFields(t *testing.T) {
	b, err := json.Marshal(PeerSnapshot{
		Addr: "203.0.113.0/24", IP: "203.0.113.7", Port: 51469, ConnID: "secret-id",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, leaked := range []string{"203.0.113.7", "51469", "secret-id", "\"IP\":", "\"Port\":", "\"ConnID\":", "\"Encrypted\":", "\"Receiving\":", "\"Sending\":"} {
		if strings.Contains(s, leaked) {
			t.Errorf("marshaled PeerSnapshot leaks %q: %s", leaked, s)
		}
	}
}

// The legacy masked view must NEVER claim encryption: anacrolix only exposes
// PeerPrefersEncryption (a protocol PREFERENCE signaled in the extension
// handshake, not negotiated encryption state), so no serialization of either
// view may emit an encryption claim.
func TestPeerInfo_MarshalNeverClaimsEncryption(t *testing.T) {
	b, err := json.Marshal(PeerInfo{Addr: "203.0.113.0/24", Network: "tcp"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "ncrypt") {
		t.Errorf("marshaled PeerInfo claims encryption: %s", b)
	}
}

// ─── PeerSnapshots on the Streamer ──────────────────────────────────────────

func TestPeerSnapshots_InactiveTorrentErrors(t *testing.T) {
	s := NewForTesting()
	if _, err := s.PeerSnapshots(metainfo.Hash{}); err == nil {
		t.Fatal("err = nil, want error for inactive torrent")
	}
}

func TestPeerSnapshots_ActiveWithoutConnsEmpty(t *testing.T) {
	s := NewForTesting()
	h, cleanup := s.SeedActiveForTesting("peers-snapshots", time.Now())
	defer cleanup()
	snaps, err := s.PeerSnapshots(h)
	if err != nil {
		t.Fatalf("err = %v, want nil for active torrent", err)
	}
	if len(snaps) != 0 {
		t.Errorf("snaps = %v, want empty (no connections)", snaps)
	}
}

func TestPeerSnapshots_OverrideSeam(t *testing.T) {
	s := NewForTesting()
	restore := s.SetPeerSnapshotsForTesting(func(metainfo.Hash) ([]PeerSnapshot, error) {
		return []PeerSnapshot{{Addr: "203.0.113.0/24", IP: "203.0.113.9", Port: 1, ConnID: "abc"}}, nil
	})
	defer restore()
	snaps, err := s.PeerSnapshots(metainfo.Hash{})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if len(snaps) != 1 || snaps[0].IP != "203.0.113.9" {
		t.Fatalf("snaps = %+v, want the injected peer", snaps)
	}
	// The override must also serve the legacy Peers() read so handlers keep one
	// source of truth.
	legacy, err := s.Peers(metainfo.Hash{})
	if err != nil || len(legacy) != 1 || legacy[0].Addr != "203.0.113.0/24" {
		t.Fatalf("legacy Peers() = %v, %v — want the same masked view", legacy, err)
	}
}

func TestPeerSnapshots_OverrideErrorPropagates(t *testing.T) {
	s := NewForTesting()
	restore := s.SetPeerSnapshotsForTesting(func(metainfo.Hash) ([]PeerSnapshot, error) {
		return nil, errors.New("boom")
	})
	defer restore()
	if _, err := s.PeerSnapshots(metainfo.Hash{}); err == nil {
		t.Fatal("err = nil, want the override error")
	}
}

func TestPeerSnapshots_OverrideRestore(t *testing.T) {
	s := NewForTesting()
	restore := s.SetPeerSnapshotsForTesting(func(metainfo.Hash) ([]PeerSnapshot, error) {
		return nil, nil
	})
	restore()
	if _, err := s.PeerSnapshots(metainfo.Hash{}); err == nil {
		t.Fatal("err = nil after restore, want the inactive-torrent error")
	}
}
