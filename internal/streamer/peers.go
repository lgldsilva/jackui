package streamer

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// Peer snapshots for the downloads inspector. Split from streamer_stats.go so
// the raw-connection policy (masking, validation, ephemeral ids) lives in one
// auditable place. Security contract:
//
//   - Addr is the masked prefix (24-bit IPv4 / 48-bit IPv6) and is the only
//     address form every requester gets.
//   - IP/Port are the VALIDATED raw remote address (literal IPv4/IPv6 only —
//     see parsePeerAddr). The downloads handler exposes them only to
//     authenticated interactive admins; the streamer itself never serializes
//     them: IP/Port/ConnID are tagged json:"-" so no accidental json.Marshal
//     of this struct can leak them.
//   - ConnID is a stable ephemeral connection identifier (see peerConnID):
//     unique per connection, transport-aware, torrent-scoped.
//   - No encryption claim: anacrolix only exposes PeerPrefersEncryption, a
//     protocol PREFERENCE signaled in the extension handshake — never
//     negotiated encryption state — so nothing here reports encryption.
//   - No direction: the UI derives it from downloaded/uploaded total deltas
//     between polls (rates and lifetime totals both misreport idle
//     connections), so the snapshot only carries the counters.

// PeerSnapshot is the internal peer view handed to handlers. It carries the
// masked view PLUS raw connection data; the handler decides per requester
// which fields reach the wire (its per-requester view is the only wire shape).
type PeerSnapshot struct {
	Addr         string // masked prefix, safe for everyone
	Client       string
	Network      string // "tcp" | "utp" | ...
	Availability float64
	DownRate     int64
	UpRate       int64
	Downloaded   int64 // total data bytes received from this peer (this attach)
	Uploaded     int64 // total data bytes sent to this peer (this attach)
	IsSeeder     bool
	IP           string `json:"-"` // validated raw IPv4/IPv6; "" when the address didn't parse
	Port         int    `json:"-"` // raw remote port; 0 when the address didn't parse
	ConnID       string `json:"-"` // stable ephemeral connection identifier, always set
}

// peerConnData is the raw per-connection read surface. A narrow adapter so
// buildPeerSnapshots stays pure and unit-testable: anacrolix's PeerConn.Stats
// dereferences the owning client/torrent and panics on hand-built values, so
// tests exercise the logic through this struct instead of live connections.
// connKey is the per-connection ephemeral identity (see peerConnKey).
type peerConnData struct {
	network    string
	remoteAddr string
	connKey    string
	client     string
	downRate   int64
	upRate     int64
	downloaded int64
	uploaded   int64
	pieceCount int
}

// peerConnKey is the per-connection ephemeral component of the identifier:
// each live *PeerConn object is unique, so a reconnect (new object) or a
// parallel TCP+uTP connection to the same address yields a different key. The
// pointer is ONLY ever a hash input of peerConnID — it is never exposed,
// serialized or logged.
func peerConnKey(pc *torrent.PeerConn) string {
	return fmt.Sprintf("%p", pc)
}

// connDataOf reads one live connection. Field copies only — all policy lives
// in buildPeerSnapshots so it can be tested. PeerPrefersEncryption is
// deliberately NOT read: it is an unsynchronized protocol preference, not
// negotiated encryption state.
func connDataOf(pc *torrent.PeerConn) peerConnData {
	st := pc.Stats() // takes the client read lock internally
	d := peerConnData{
		network:    pc.Network,
		connKey:    peerConnKey(pc),
		downRate:   int64(st.DownloadRate),
		upRate:     int64(st.LastWriteUploadRate),
		downloaded: st.BytesReadData.Int64(),
		uploaded:   st.BytesWrittenData.Int64(),
		pieceCount: st.RemotePieceCount,
	}
	if pc.RemoteAddr != nil {
		d.remoteAddr = pc.RemoteAddr.String()
	}
	if name, _ := pc.PeerClientName.Load().(string); name != "" {
		d.client = name
	}
	return d
}

// PeerSnapshots returns the per-connection snapshot list of an active torrent,
// masked Addr for everyone plus the raw/validated fields the handler gates.
// Errors when the torrent isn't active (dropped or never added) — same
// contract as Peers().
func (s *Streamer) PeerSnapshots(hash metainfo.Hash) ([]PeerSnapshot, error) {
	s.mu.Lock()
	override := s.peerSnapshotsOverride
	var t *torrent.Torrent
	if override == nil {
		e, ok := s.active[hash]
		if !ok {
			s.mu.Unlock()
			return nil, errTorrentGone
		}
		// Copy the torrent pointer while STILL holding s.mu: reading e.t
		// after unlocking would race with entries being mutated or dropped.
		t = e.t
	}
	s.mu.Unlock()
	if override != nil {
		return override(hash)
	}
	numPieces := t.NumPieces()
	conns := t.PeerConns()
	datas := make([]peerConnData, 0, len(conns))
	for _, pc := range conns {
		datas = append(datas, connDataOf(pc))
	}
	return buildPeerSnapshots(hash, datas, numPieces), nil
}

// SetPeerSnapshotsForTesting replaces the whole snapshot read (bypassing the
// active-torrent lookup) so handler tests can serve deterministic peers —
// live swarm connections can't be built in-process. Production never sets it.
// Returns a func restoring the previous behavior.
func (s *Streamer) SetPeerSnapshotsForTesting(fn func(metainfo.Hash) ([]PeerSnapshot, error)) func() {
	s.mu.Lock()
	prev := s.peerSnapshotsOverride
	s.peerSnapshotsOverride = fn
	s.mu.Unlock()
	return func() { _ = s.SetPeerSnapshotsForTesting(prev) }
}

// buildPeerSnapshots turns raw connection reads into the policy-carrying
// snapshot list: masked Addr, validated IP/Port, per-connection ConnID. Pure —
// no streamer or anacrolix state.
func buildPeerSnapshots(hash metainfo.Hash, conns []peerConnData, numPieces int) []PeerSnapshot {
	out := make([]PeerSnapshot, 0, len(conns))
	for _, pc := range conns {
		snap := PeerSnapshot{
			Network:    pc.network,
			Client:     pc.client,
			DownRate:   pc.downRate,
			UpRate:     pc.upRate,
			Downloaded: pc.downloaded,
			Uploaded:   pc.uploaded,
		}
		snap.Addr = peerNetwork(pc.remoteAddr)
		if ip, port, ok := parsePeerAddr(pc.remoteAddr); ok {
			snap.IP, snap.Port = ip, port
		}
		snap.ConnID = peerConnID(hash, pc.remoteAddr, pc.network, pc.connKey)
		if numPieces > 0 {
			snap.Availability = float64(pc.pieceCount) / float64(numPieces)
			snap.IsSeeder = pc.pieceCount >= numPieces
		}
		out = append(out, snap)
	}
	return out
}

// parsePeerAddr validates a raw remote address as literal IP:port (IPv4 or
// IPv6; IPv4-mapped IPv6 is unmapped to plain IPv4). Hostnames, missing ports
// and out-of-range ports are rejected — a raw address only ever leaves the
// streamer after passing this gate.
func parsePeerAddr(raw string) (string, int, bool) {
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return "", 0, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, false
	}
	return ip.Unmap().String(), port, true
}

// peerIDSalt randomizes connection identifiers per process: conn IDs must be
// stable within a process but ephemeral across restarts and not comparable
// between instances. Fixed fallback if the system entropy source is broken
// (the process is unrecoverable then anyway).
var peerIDSalt = func() []byte {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return []byte("jackui-peer-id-fallback")
	}
	return b
}()

// peerConnID derives the stable ephemeral identifier for ONE connection of
// ONE torrent. Inputs, in order: the process salt, the torrent info-hash, the
// full remote address, the transport (tcp/utp/...) and the per-connection
// ephemeral key (the live PeerConn's identity — hashed, never exposed raw).
// Properties:
//
//   - stable across polls for the same live connection;
//   - unique per connection: a reconnect to the same address (new connection
//     object) or a parallel TCP+uTP connection to it gets a distinct id;
//   - duplicate masked prefixes within a torrent get distinct ids;
//   - scoped per torrent: the same remote peer under a different torrent (or
//     for a different user) yields a different id, so it cannot serve as a
//     cross-torrent/cross-user tracking identifier;
//   - ephemeral across restarts and irreversible without the process salt.
func peerConnID(hash metainfo.Hash, raw, network, connKey string) string {
	h := sha256.New()
	_, _ = h.Write(peerIDSalt)
	_, _ = h.Write(hash[:])
	_, _ = h.Write([]byte(raw))
	_, _ = h.Write([]byte(network))
	_, _ = h.Write([]byte(connKey))
	return hex.EncodeToString(h.Sum(nil)[:8])
}
