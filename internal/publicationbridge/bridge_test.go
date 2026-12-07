package publicationbridge

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/lgldsilva/jackui/internal/diskbudget"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationsource"
)

// The whole path a pieces intent takes: the tuple binds to its journaled
// origin, the node's cached .torrent is admitted, and the file is read from
// the node's own client over loopback. The observed digest is the file's
// independent SHA-256, and closing the body leaves nothing behind.
func TestObservePassReadsTheFileFromTheNodesLoopbackClient(t *testing.T) {
	fx := buildFixture(t, 1)
	mem := publicationpiecesstream.NewMemoryBudget(0)
	s := fx.stager(t, func(c *Config) { c.Memory = mem })
	pass, err := publicationintent.ObservePass(withTimeout(t), s, fx.request(1), nil)
	if err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	if pass.SHA256() != fx.sha(1) || pass.Size() != int64(len(fx.files[1])) {
		t.Fatalf("observed %s (%d bytes), want %s (%d bytes)", pass.SHA256(), pass.Size(), fx.sha(1), len(fx.files[1]))
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 {
		t.Fatalf("cache root after the pass holds %v, want nothing", left)
	}
	if mem.InUse() != 0 {
		t.Fatalf("memory budget in use after the pass: %d", mem.InUse())
	}
	if fx.seederConns() == 0 {
		t.Fatal("the pass never reached the seeder through the counted path")
	}
}

// Every refusal of the binding, the metainfo or the policies happens before
// the torrent's slot is taken — no cache directory, Source, client or peer
// connection — and binds nothing the journal does not. Each refusal keeps
// the class the intent's fate depends on.
func TestOpenRefusesBeforeAnyIO(t *testing.T) {
	fx := buildFixture(t, 2)
	other := buildFixture(t, 3)
	wrongOffset := fx.origin(1)
	wrongOffset.Offset++
	wrongLength := fx.origin(1)
	wrongLength.Length--
	otherTorrent := other.origin(1)
	otherTorrent.InfoHash = other.hash.HexString()
	ambiguous := publicationintent.SourceRef{NodeID: node, Path: ref.Path, AssetID: "asset-ambiguous", AssetVersion: "v1"}
	upperHash := fx.origin(1)
	upperHash.InfoHash = strings.ToUpper(upperHash.InfoHash)
	for _, tc := range []struct {
		name   string
		origin *publicationintent.OriginIdentity
		ref    publicationintent.SourceRef
		prep   func(t *testing.T)
		want   error
		also   error
	}{
		{name: "another node", ref: publicationintent.SourceRef{NodeID: "node-other", Path: ref.Path, AssetID: ref.AssetID, AssetVersion: ref.AssetVersion}, want: publicationsource.ErrBinding},
		{name: "a tuple the journal binds to two origins", ref: ambiguous, want: publicationintent.ErrSourceMismatch},
		{name: "a tuple the journal does not bind", ref: publicationintent.SourceRef{NodeID: node, Path: ref.Path, AssetID: "asset-unknown", AssetVersion: "v1"}, want: publicationintent.ErrSourceMismatch},
		{name: "an origin at another offset", origin: &wrongOffset, ref: ref, want: publicationintent.ErrSourceMismatch},
		{name: "an origin of another length", origin: &wrongLength, ref: ref, want: publicationintent.ErrSourceMismatch, also: publicationsource.ErrPiecesPolicy},
		{name: "an origin in a torrent the node has no metainfo for", origin: &otherTorrent, ref: ref, want: ErrNoMetainfo},
		{name: "a non-canonical infohash", origin: &upperHash, ref: ref, want: publicationintent.ErrSourceMismatch},
		{name: "a metainfo file that is a FIFO", ref: ref, want: ErrNoMetainfo, prep: func(t *testing.T) {
			p := filepath.Join(fx.metaDir, fx.hash.HexString()+".torrent")
			if err := os.Rename(p, p+".real"); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(p); _ = os.Rename(p+".real", p) })
		}},
		{name: "a metainfo file that is a symlink", ref: ref, want: ErrNoMetainfo, prep: func(t *testing.T) {
			p := filepath.Join(fx.metaDir, fx.hash.HexString()+".torrent")
			if err := os.Rename(p, p+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p+".real", p); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(p); _ = os.Rename(p+".real", p) })
		}},
		{name: "a metainfo file of another torrent", ref: ref, want: ErrNoMetainfo, also: publicationsource.ErrAdmission, prep: func(t *testing.T) {
			p := filepath.Join(fx.metaDir, fx.hash.HexString()+".torrent")
			if err := os.Rename(p, p+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, other.doc, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(p); _ = os.Rename(p+".real", p) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.prep != nil {
				tc.prep(t)
			}
			origin := fx.origin(1)
			if tc.origin != nil {
				origin = *tc.origin
			}
			s := fx.stager(t, func(c *Config) {
				c.Origins = &mapOrigins{table: map[publicationintent.SourceRef]publicationintent.OriginIdentity{ref: origin},
					fail: map[publicationintent.SourceRef]error{ambiguous: publicationintent.ErrSourceMismatch}}
			})
			opens := countOpens(s)
			body, err := open(withTimeout(t), s, tc.ref)
			if !errors.Is(err, tc.want) || body != nil {
				t.Fatalf("OpenProvenBody body=%v err=%v, want %v", body, err, tc.want)
			}
			if tc.also != nil && !errors.Is(err, tc.also) {
				t.Fatalf("err=%v, want it to keep %v too", err, tc.also)
			}
			if n := opens(); n != 0 {
				t.Fatalf("a refused open took the torrent's slot %d time(s)", n)
			}
			if conns := fx.seederConns(); conns != 0 {
				t.Fatalf("a refused open connected to the seeder (%d connection(s))", conns)
			}
			if left := entries(t, fx.cacheRoot); len(left) != 0 {
				t.Fatalf("a refused open left %v under the cache root", left)
			}
		})
	}
}

// The node check runs before the journal is even asked.
func TestAnotherNodeIsRefusedBeforeTheJournalIsAsked(t *testing.T) {
	fx := buildFixture(t, 4)
	origins := &mapOrigins{table: map[publicationintent.SourceRef]publicationintent.OriginIdentity{ref: fx.origin(1)}}
	s := fx.stager(t, func(c *Config) { c.Origins = origins })
	if _, err := s.OpenProvenBody(withTimeout(t), "node-other", ref.Path, ref.AssetID, ref.AssetVersion); !errors.Is(err, publicationsource.ErrBinding) || errors.Is(err, publicationintent.ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrBinding (not the terminal ErrSourceMismatch)", err)
	}
	if origins.calls != 0 {
		t.Fatalf("the journal was asked %d time(s) for another node's tuple", origins.calls)
	}
}

// One Source per body: a second body for the same torrent while one is open
// is busy, and is admitted again once the first closes.
func TestASecondBodyForTheSameTorrentIsBusyUntilTheFirstCloses(t *testing.T) {
	fx := buildFixture(t, 5)
	s := fx.stager(t, nil)
	ctx := withTimeout(t)
	first, err := open(ctx, s, ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(ctx, s, ref); !errors.Is(err, publicationsource.ErrBusy) {
		t.Fatalf("second open err=%v, want ErrBusy", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := open(ctx, s, ref)
	if err != nil {
		t.Fatalf("open after the first closed: %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}

// Close ends an open body and refuses new ones; the body still releases
// everything when it is closed.
func TestCloseEndsOpenBodiesAndRefusesNewOnes(t *testing.T) {
	fx := buildFixture(t, 6)
	s := fx.stager(t, nil)
	ctx := withTimeout(t)
	body, err := open(ctx, s, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(body); !errors.Is(err, publicationsource.ErrClosed) {
		t.Fatalf("read after Close err=%v, want ErrClosed", err)
	}
	_ = body.Close()
	if _, err := open(ctx, s, ref); !errors.Is(err, ErrClosed) {
		t.Fatalf("open after Close err=%v, want ErrClosed", err)
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 {
		t.Fatalf("cache root after Close holds %v", left)
	}
}

// The body's Source holds its disk reservation exactly while the body is
// open.
func TestTheDiskReservationLivesWithTheBody(t *testing.T) {
	fx := buildFixture(t, 7)
	coord, err := diskbudget.New(diskbudget.Config{Domain: "bridge-test",
		Probe: func(context.Context) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		t.Fatal(err)
	}
	s := fx.stager(t, func(c *Config) { c.DiskBudget = coord })
	body, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatal(err)
	}
	if coord.InFlight() < cacheCap {
		t.Fatalf("in flight with a body open: %d, want ≥ %d", coord.InFlight(), cacheCap)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if coord.InFlight() != 0 {
		t.Fatalf("in flight after the body closed: %d", coord.InFlight())
	}
}

// A refused disk admission leaves nothing behind and keeps its class.
func TestARefusedDiskAdmissionLeavesNothing(t *testing.T) {
	fx := buildFixture(t, 8)
	coord, err := diskbudget.New(diskbudget.Config{Domain: "bridge-full",
		Probe: func(context.Context) (int64, error) { return 1, nil }})
	if err != nil {
		t.Fatal(err)
	}
	s := fx.stager(t, func(c *Config) { c.DiskBudget = coord })
	if _, err := open(withTimeout(t), s, ref); !errors.Is(err, publicationsource.ErrAdmission) {
		t.Fatalf("err=%v, want ErrAdmission", err)
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 {
		t.Fatalf("a refused admission left %v", left)
	}
	if _, err := open(withTimeout(t), s, ref); !errors.Is(err, publicationsource.ErrAdmission) {
		t.Fatalf("the refused open must not leave the torrent busy: err=%v", err)
	}
}

func TestNewValidatesTheConfig(t *testing.T) {
	fx := buildFixture(t, 9)
	link := filepath.Join(filepath.Dir(fx.cacheRoot), "cache-link")
	if err := os.Symlink(fx.cacheRoot, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(fx.cacheRoot, "below"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(fx.cacheRoot), "plain-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Config){
		"bad node":            func(c *Config) { c.NodeID = "Node X" },
		"no origins":          func(c *Config) { c.Origins = nil },
		"no metainfo":         func(c *Config) { c.Metainfo = nil },
		"no peers":            func(c *Config) { c.Peers = nil },
		"no memory budget":    func(c *Config) { c.Memory = nil },
		"no capacity":         func(c *Config) { c.Capacity = 0 },
		"relative cache root": func(c *Config) { c.CacheRoot = "cache" },
		"missing cache root":  func(c *Config) { c.CacheRoot = filepath.Join(fx.cacheRoot, "absent") },
		"symlinked root":      func(c *Config) { c.CacheRoot = link },
		"root is a file":      func(c *Config) { c.CacheRoot = file },
		"root below a link":   func(c *Config) { c.CacheRoot = filepath.Join(link, "below") },
	} {
		cfg := fx.config(&mapOrigins{})
		mutate(&cfg)
		if _, err := New(cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: New err=%v, want ErrInvalid", name, err)
		}
	}
	var nilStager *Stager
	if _, err := open(context.Background(), nilStager, ref); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil stager err=%v, want ErrInvalid", err)
	}
}
