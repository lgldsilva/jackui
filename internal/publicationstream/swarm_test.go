package publicationstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// hostIPv4 is the host's first non-loopback IPv4 address: a peer on it is a
// real, non-loopback peer of the swarm-mode client.
func hostIPv4(t *testing.T) net.IP {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Skipf("no interfaces: %v", err)
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
				return ipn.IP.To4()
			}
		}
	}
	t.Skip("the host has no non-loopback IPv4 address")
	return nil
}

// startHostSeeder seeds the fixture from a client listening on ip (not
// loopback) and returns its torrent, so the test can point it at the
// swarm-mode client.
func startHostSeeder(t *testing.T, fx *fixture, ip net.IP) *torrent.Torrent {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	cfg := loopbackClientConfig()
	cfg.SetListenAddr(net.JoinHostPort(ip.String(), "0"))
	cfg.Seed = true
	cfg.DefaultStorage = storage.NewFileWithCompletion(filepath.Dir(fx.Root), storage.NewMapPieceCompletion())
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = errors.Join(cl.Close()...) })
	tr, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	<-tr.GotInfo()
	if err := tr.VerifyData(); err != nil || tr.BytesCompleted() != tr.Length() {
		t.Fatalf("seeder verified %d of %d bytes: %v", tr.BytesCompleted(), tr.Length(), err)
	}
	return tr
}

// listenPort is the TCP port the swarm-mode client accepts peers on.
func listenPort(t *testing.T, s *Source) int {
	t.Helper()
	for _, a := range s.ListenAddrs() {
		if ta, ok := a.(*net.TCPAddr); ok {
			return ta.Port
		}
	}
	t.Fatal("the swarm-mode source has no TCP listen address")
	return 0
}

// swarmSource opens a swarm-mode Source with no static peer over a cache much
// smaller than the file.
func swarmSource(t *testing.T, h *harness, capacity int64, mutate func(*Config)) *Source {
	t.Helper()
	cfg := Config{Metainfo: h.fx.Metainfo, CacheDir: filepath.Join(h.tmp, "cache"), Capacity: capacity,
		Swarm: &SwarmConfig{StallTimeout: 30 * time.Second}}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// A swarm-mode Source with NO static peer listens beyond loopback, admits a
// non-loopback peer that reaches it (the stand-in for a tracker/DHT/PEX
// discovery) and reads the whole file through a cache a quarter of its size.
func TestSwarmModeReadsFromANonLoopbackPeerThroughTheBoundedCache(t *testing.T) {
	ip := hostIPv4(t)
	const swarmPiece = 64 << 10
	const capacity = 8 * swarmPiece
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "swarm-fixture", swarmPiece, []fixtureSpec{{Path: "big.bin", Length: 5 * capacity}})
	h := &harness{fx: fx, tmp: tmp}
	if fx.Total < 4*capacity {
		t.Fatalf("fixture %d bytes does not prove the bound (capacity %d)", fx.Total, capacity)
	}
	s := swarmSource(t, h, capacity, nil)
	seed := startHostSeeder(t, fx, ip)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, err := s.File(context.Background(), 0, fx.Files[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	body, err := f.OpenContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, digest, pk := copyFromSwarm(t, s, body, func() {
		addr := &net.TCPAddr{IP: ip, Port: listenPort(t, s)}
		seed.AddPeers([]torrent.PeerInfo{{Addr: addr, Source: "I"}})
	})
	if n != fx.Files[0].Length {
		t.Fatalf("read %d of %d bytes", n, fx.Files[0].Length)
	}
	if digest != fx.Files[0].SHA256 {
		t.Fatalf("digest %s, want %s", digest, fx.Files[0].SHA256)
	}
	if pk.filled > capacity {
		t.Fatalf("cache accounting peaked at %d, above capacity %d", pk.filled, capacity)
	}
	if st := s.Stats(); st.PeerBytesRead < fx.Total/2 {
		t.Fatalf("only %d bytes came from the peer", st.PeerBytesRead)
	}
}

// copyFromSwarm waits for the reader to request data before the seeder's
// only dial. A non-seeding client can reject incoming peers while idle.
func copyFromSwarm(t *testing.T, s *Source, body *Body, dial func()) (int64, string, cachePeaks) {
	t.Helper()
	stop := make(chan struct{})
	peaks := sampleCache(s, stop)
	dst := sha256.New()
	var n int64
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(stop)
		n, err = io.Copy(dst, body)
	}()
	defer func() {
		_ = body.Close()
		<-done
	}()
	waitFor(t, "demand for piece 0", 10*time.Second, func() bool {
		tr, ok := s.torrentHandle()
		return ok && tr.PieceState(0).Priority != torrent.PiecePriorityNone
	})
	dial()
	<-done
	if err != nil {
		t.Fatalf("swarm read failed after %d bytes: %v", n, err)
	}
	return n, hex.EncodeToString(dst.Sum(nil)), <-peaks
}

// With BlockPrivatePeers the same non-loopback (private) peer is refused by
// the client's IP blocklist: nothing is read from it.
func TestSwarmModeBlocksPrivatePeers(t *testing.T) {
	ip := hostIPv4(t)
	if !isPrivateTestAddr(ip) {
		t.Skipf("host address %s is public; the blocklist would admit it", ip)
	}
	h := newHarness(t, smallSpecs)
	s := swarmSource(t, h, cacheCap, func(c *Config) {
		c.Swarm.BlockPrivatePeers = true
		c.Swarm.StallTimeout = 2 * time.Second
	})
	seed := startHostSeeder(t, h.fx, ip)
	seed.AddPeers([]torrent.PeerInfo{{Addr: &net.TCPAddr{IP: ip, Port: listenPort(t, s)}, Source: "I"}})
	// A reader in progress makes the client want connections.
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	if err := pr.ReadPiece(context.Background(), 0, make([]byte, pr.PieceLen(0))); !errors.Is(err, ErrStalled) {
		t.Fatalf("ReadPiece: %v, want ErrStalled (the private peer must be refused)", err)
	}
	if st := s.Stats(); st.PeerBytesRead != 0 {
		t.Fatalf("a private peer got through: %+v", st)
	}
}

func isPrivateTestAddr(ip net.IP) bool {
	_, blocked := (peerBlocklist{}).Lookup(ip)
	return blocked
}

func TestPeerBlocklistRanges(t *testing.T) {
	bl := newPeerBlocklist(nil)
	for _, s := range []string{"10.1.2.3", "192.168.0.100", "172.16.0.1", "127.0.0.1", "100.64.0.1", "169.254.1.1",
		"0.0.0.0", "224.0.0.1", "fe80::1", "fc00::1", "fd12::1", "::1", "::", "ff02::1", "::ffff:10.0.0.1"} {
		if _, blocked := bl.Lookup(net.ParseIP(s)); !blocked {
			t.Errorf("%s is not blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if _, blocked := bl.Lookup(net.ParseIP(s)); blocked {
			t.Errorf("public %s is blocked", s)
		}
	}
	if bl.NumRanges() == 0 {
		t.Error("the blocklist reports no ranges")
	}
}

// A static peer the operator configured is exempt from the private-peer
// blocklist: it was admitted explicitly, by IP literal.
func TestPeerBlocklistExemptsStaticPeers(t *testing.T) {
	peers, err := parsePeers([]string{"127.0.0.1:6881"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	bl := newPeerBlocklist(peers)
	if _, blocked := bl.Lookup(net.ParseIP("127.0.0.1")); blocked {
		t.Fatal("the static loopback peer is blocked")
	}
	if _, blocked := bl.Lookup(net.ParseIP("127.0.0.2")); !blocked {
		t.Fatal("another loopback address is not blocked")
	}
}

func TestListenAddrPolicy(t *testing.T) {
	public := []net.Addr{&net.TCPAddr{IP: net.IPv4zero, Port: 6881}}
	loop := []net.Addr{&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 6881}}
	if err := checkListenAddrs(public, false); !errors.Is(err, ErrAdmission) {
		t.Fatalf("loopback mode accepted a non-loopback listener: %v", err)
	}
	if err := checkListenAddrs(loop, false); err != nil {
		t.Fatalf("loopback mode refused a loopback listener: %v", err)
	}
	if err := checkListenAddrs(public, true); err != nil {
		t.Fatalf("swarm mode refused a non-loopback listener: %v", err)
	}
}

// Swarm mode admits an empty peer list and listens beyond loopback; loopback
// mode still requires peers.
func TestSwarmModeAdmission(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := swarmSource(t, h, cacheCap, nil)
	for _, a := range s.ListenAddrs() {
		if isLoopbackAddr(a) {
			t.Fatalf("swarm mode listens on loopback %s", a)
		}
	}
	_, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: filepath.Join(h.tmp, "c2"), Capacity: cacheCap})
	if !errors.Is(err, ErrAdmission) {
		t.Fatalf("loopback mode without peers: %v", err)
	}
	for name, sw := range map[string]SwarmConfig{
		"negative port":        {ListenPort: -1},
		"port out of range":    {ListenPort: 70000},
		"negative upload":      {UploadRateLimit: -1},
		"negative stall":       {StallTimeout: -time.Second},
		"tracker without host": {Trackers: []string{"udp://"}},
		"tracker of file":      {Trackers: []string{"file:///etc/passwd"}},
	} {
		_, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: filepath.Join(h.tmp, "c3"), Capacity: cacheCap, Swarm: &sw})
		if !errors.Is(err, ErrAdmission) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSwarmConfigDefaults(t *testing.T) {
	d := DefaultSwarmConfig()
	if !d.BlockPrivatePeers || !d.UseDHT || d.StallTimeout != defaultSwarmStallTimeout {
		t.Fatalf("defaults: %+v", d)
	}
	n, err := normalizeSwarm(&SwarmConfig{Trackers: []string{"udp://t.example:1337/announce", "udp://t.example:1337/announce", " "}})
	if err != nil {
		t.Fatal(err)
	}
	if n.StallTimeout != defaultSwarmStallTimeout || len(n.Trackers) != 1 {
		t.Fatalf("normalized: %+v", n)
	}
}

// In swarm mode a stall with no peer waits for discovery instead of failing,
// until the swarm StallTimeout has passed without data.
func TestSwarmStallDecisionWaitsThenFails(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := swarmSource(t, h, cacheCap, func(c *Config) { c.Swarm.StallTimeout = time.Hour })
	for i := 0; i < 5; i++ {
		if action, reason := s.stallDecision(); action != stallWait {
			t.Fatalf("stall %d: action %v (%s), want wait", i, action, reason)
		}
	}
	s.mu.Lock()
	s.stallSince = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()
	action, reason := s.stallDecision()
	if action != stallFail || !strings.Contains(reason, "swarm") {
		t.Fatalf("after the swarm timeout: %v (%s), want fail", action, reason)
	}
	s.progress()
	if action, _ := s.stallDecision(); action != stallWait {
		t.Fatalf("progress did not reset the swarm stall clock: %v", action)
	}
}

// A swarm-mode piece read waits for the swarm StallTimeout, not the loopback
// StallTimeout, and then fails with ErrStalled.
func TestSwarmPieceReaderUsesTheSwarmStallTimeout(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := swarmSource(t, h, cacheCap, func(c *Config) {
		c.StallTimeout = 50 * time.Millisecond
		c.Swarm.StallTimeout = 600 * time.Millisecond
	})
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	start := time.Now()
	err = pr.ReadPiece(context.Background(), 0, make([]byte, pr.PieceLen(0)))
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("ReadPiece: %v, want ErrStalled", err)
	}
	if el := time.Since(start); el < 500*time.Millisecond {
		t.Fatalf("stalled after %s, before the swarm timeout", el)
	}
}

// A swarm-mode body with no peer keeps waiting past the loopback stall
// timeout (several watchdog stalls) and fails only once the swarm timeout
// is spent.
func TestSwarmBodyWaitsForTheSwarmStallTimeout(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := swarmSource(t, h, cacheCap, func(c *Config) {
		c.StallTimeout = 100 * time.Millisecond
		c.Swarm.StallTimeout = 700 * time.Millisecond
	})
	f, err := s.File(context.Background(), 0, h.fx.Files[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	body, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	start := time.Now()
	_, err = body.Read(make([]byte, 1024))
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("Read: %v, want ErrStalled", err)
	}
	if el := time.Since(start); el < 600*time.Millisecond {
		t.Fatalf("failed after %s, before the swarm timeout", el)
	}
	if st := s.Stats(); st.Stalls < 3 {
		t.Fatalf("only %d stall decisions before failing", st.Stalls)
	}
}

func TestWithoutTrackersKeepsTheInfoAndDropsTheAnnounceList(t *testing.T) {
	mi := &metainfo.MetaInfo{InfoBytes: []byte("d4:name1:xe"), Announce: "http://192.168.0.1/announce?passkey=secret",
		AnnounceList: [][]string{{"udp://10.0.0.1:1"}}}
	out := withoutTrackers(mi)
	if out.Announce != "" || out.AnnounceList != nil || out.HashInfoBytes() != mi.HashInfoBytes() {
		t.Fatalf("out=%+v", out)
	}
	if mi.Announce == "" {
		t.Fatal("the caller's metainfo was changed")
	}
}
