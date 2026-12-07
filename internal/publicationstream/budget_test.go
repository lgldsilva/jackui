package publicationstream

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/diskbudget"
)

// ---- fixture: a diskbudget coordinator whose probe is fully scripted ----

// budgetProbe returns a Probe reporting available. err, when non-nil, is
// reported by every call. The probe runs synchronously inside Reserve, in the
// caller's goroutine, so New returning proves it ran.
func budgetProbe(available int64, err error) diskbudget.Probe {
	return func(context.Context) (int64, error) {
		if err != nil {
			return 0, err
		}
		return available, nil
	}
}

// mustCoord opens a coordinator that always measures `available` free bytes
// with the given floor and margin, or fails the test.
func mustCoord(t *testing.T, available, floor, margin int64) *diskbudget.Coordinator {
	t.Helper()
	c, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: budgetProbe(available, nil), Floor: floor, Margin: margin})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// budgetConfig is a Config over a private cache directory and a dead loopback
// peer (New must succeed without ever exchanging a byte), plus mutate.
func budgetConfig(t *testing.T, fx *fixture, mutate func(*Config)) (Config, string) {
	t.Helper()
	cacheDir := filepath.Join(realTempDir(t), "cache")
	dead := deadLoopbackAddr(t)
	cfg := Config{Metainfo: fx.Metainfo, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{dead}}
	if mutate != nil {
		mutate(&cfg)
	}
	return cfg, cacheDir
}

// TestBudgetReleaseFollowsClientTeardown proves the ORDER inside Close: the
// client teardown (cl.Close) runs FIRST and the admission reservation is
// released only AFTER it, so no in-flight piece can still be written while a
// concurrent New on the same coordinator is already admitted. The observable
// is the torrent's own closed channel (set synchronously at the top of
// Client.Close → Torrent.close, before Client.Close returns), sampled in the
// releaseHook that fires at the exact release moment — no sleep, no polling.
func TestBudgetReleaseFollowsClientTeardown(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-release-order", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, _ := budgetConfig(t, fx, nil)
	coord := mustCoord(t, 1<<40, 0, 0)
	cfg.Budget = coord
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Same-package access: capture the live torrent before Close nils the
	// field, and observe its closed state at the release moment.
	tTorrent := s.torrent
	if tTorrent == nil {
		t.Fatal("no torrent handle after New")
	}
	var torrentOpenAtRelease, chargeHeldAtRelease bool
	s.releaseHook = func() {
		select {
		case <-tTorrent.Closed():
		default:
			torrentOpenAtRelease = true
		}
		chargeHeldAtRelease = coord.InFlight() > 0
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if torrentOpenAtRelease {
		t.Fatal("the reservation was released while the torrent client was still open: teardown must run first")
	}
	if !chargeHeldAtRelease {
		t.Fatal("the charge must still be held at the moment Release runs")
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("after Close: InFlight = %d, want 0", got)
	}
}

// TestBudgetReservationCoversNewAndIsReleasedByClose proves the opt-in
// admission end to end: the reserve runs before the cache directory exists,
// the charge stays held for the Source's whole life, and Close gives it back
// exactly once (double Close included).
func TestBudgetReservationCoversNewAndIsReleasedByClose(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-fixture", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cacheDir := filepath.Join(tmp, "cache")
	dead := deadLoopbackAddr(t)

	const margin = 1 << 20
	// The probe must observe a world WITHOUT the cache directory: the
	// reservation is taken before New's first filesystem side effect, and it
	// runs in the caller's goroutine, so the flag it leaves is directly
	// readable once New returns.
	var dirAtProbe string
	recording := func(context.Context) (int64, error) {
		if _, lerr := os.Lstat(cacheDir); lerr == nil {
			dirAtProbe = "present"
		} else {
			dirAtProbe = "absent"
		}
		return cacheCap + margin, nil
	}
	coord, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: recording, Floor: 0, Margin: margin})
	if err != nil {
		t.Fatal(err)
	}

	s, err := New(context.Background(), Config{
		Metainfo: fx.Metainfo, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{dead},
		Budget: coord,
	})
	if err != nil {
		t.Fatalf("New with budget: %v", err)
	}
	if dirAtProbe != "absent" {
		t.Fatalf("probe ran after the cache directory came into existence: %s", dirAtProbe)
	}
	if got := coord.InFlight(); got != cacheCap+margin {
		t.Fatalf("after New: InFlight = %d, want %d (estimate + margin)", got, cacheCap+margin)
	}
	ns := coord.InFlightByNamespace()
	if got := ns[budgetNamespace]; got != cacheCap+margin || len(ns) != 1 {
		t.Fatalf("after New: InFlightByNamespace = %v, want {%s:%d}", ns, budgetNamespace, cacheCap+margin)
	}
	if _, err := os.Lstat(cacheDir); err != nil {
		t.Fatalf("cache dir was not created by an admitted New: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("after Close: InFlight = %d, want 0", got)
	}
	// Idempotent: a second Close must not panic or charge again.
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("after second Close: InFlight = %d, want 0", got)
	}
}

// TestBudgetRefusalCreatesNothing proves a refused reservation is a refusal
// of the whole New: no cache directory, no client, nothing charged.
func TestBudgetRefusalCreatesNothing(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-refused", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, func(c *Config) {
		c.Budget = mustCoord(t, cacheCap-1, 0, 0) // one byte short of the estimate
	})
	s, err := New(context.Background(), cfg)
	if err == nil {
		_ = s.Close()
		t.Fatal("New admitted a config the budget refused")
	}
	if !errors.Is(err, ErrAdmission) || !errors.Is(err, diskbudget.ErrInsufficient) {
		t.Fatalf("err = %v, want ErrAdmission wrapping ErrInsufficient", err)
	}
	if _, serr := os.Lstat(cacheDir); !os.IsNotExist(serr) {
		t.Fatalf("refused New left %s behind: %v", cacheDir, serr)
	}
}

// TestBudgetProbeFailureRefusesClosed proves a failing probe closes admission
// (never "zero available") without any side effect.
func TestBudgetProbeFailureRefusesClosed(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-probe-fail", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	boom := errors.New("statfs exploded")
	cfg, cacheDir := budgetConfig(t, fx, func(c *Config) {
		coord, cerr := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: budgetProbe(0, boom), Floor: 0, Margin: 0})
		if cerr != nil {
			t.Fatal(cerr)
		}
		c.Budget = coord
	})
	s, err := New(context.Background(), cfg)
	if err == nil {
		_ = s.Close()
		t.Fatal("New admitted with a failing probe")
	}
	if !errors.Is(err, ErrAdmission) || !errors.Is(err, diskbudget.ErrMeasure) {
		t.Fatalf("err = %v, want ErrAdmission wrapping ErrMeasure", err)
	}
	if _, serr := os.Lstat(cacheDir); !os.IsNotExist(serr) {
		t.Fatalf("refused New left %s behind: %v", cacheDir, serr)
	}
}

// TestBudgetReleasedOnEveryNewErrorPath walks the failure stages of New and
// proves the honest contract after the reorder (static checks → read-only
// inspection → Reserve → MkdirAll/filecache/client): a stage BEFORE the
// reserve (symlink, non-directory) refuses WITHOUT EVER RESERVING — asserted
// by a probe that must never run — and a stage AFTER it (pre-existing cache
// above capacity, client start) releases the charge. The cancelled-context
// case is refused by Reserve itself before its probe, so it too never
// reserves.
func TestBudgetReleasedOnEveryNewErrorPath(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-error-paths", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	dead := deadLoopbackAddr(t)

	// countingCoord builds a coordinator whose probe counts its calls in the
	// caller's goroutine (Reserve probes synchronously), so a count of 0
	// proves the coordinator was never consulted: nothing was reserved.
	countingCoord := func(t *testing.T, available int64) (*diskbudget.Coordinator, *int) {
		t.Helper()
		calls := 0
		c, err := diskbudget.New(diskbudget.Config{
			Domain: "test-domain",
			Probe: func(context.Context) (int64, error) {
				calls++
				return available, nil
			},
			Floor: 0, Margin: 0,
		})
		if err != nil {
			t.Fatal(err)
		}
		return c, &calls
	}

	t.Run("symlinked cache dir never reserves", func(t *testing.T) {
		coord, probeCalls := countingCoord(t, 1<<40)
		target := filepath.Join(tmp, "target")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(tmp, "cache-link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		s, err := New(context.Background(), Config{Metainfo: fx.Metainfo, CacheDir: link, Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
		if err == nil {
			_ = s.Close()
			t.Fatal("New admitted a symlinked cache dir")
		}
		if !errors.Is(err, ErrAdmission) {
			t.Fatalf("err = %v, want ErrAdmission", err)
		}
		if *probeCalls != 0 {
			t.Fatalf("the coordinator was consulted %d time(s) for an invalid CacheDir: the lexical refusal must precede the reserve", *probeCalls)
		}
		if got := coord.InFlight(); got != 0 {
			t.Fatalf("InFlight = %d after the refusal, want 0", got)
		}
	})

	t.Run("cache dir under a regular file never reserves", func(t *testing.T) {
		coord, probeCalls := countingCoord(t, 1<<40)
		blocker := filepath.Join(tmp, "blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := New(context.Background(), Config{Metainfo: fx.Metainfo, CacheDir: filepath.Join(blocker, "cache"), Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
		if err == nil {
			_ = s.Close()
			t.Fatal("New admitted a cache dir under a regular file")
		}
		if *probeCalls != 0 {
			t.Fatalf("the coordinator was consulted %d time(s) for an invalid CacheDir: the lexical refusal must precede the reserve", *probeCalls)
		}
		if got := coord.InFlight(); got != 0 {
			t.Fatalf("InFlight = %d after the refusal, want 0", got)
		}
	})

	t.Run("pre-existing cache above capacity reserves and releases", func(t *testing.T) {
		// This refusal happens AFTER the reserve (the CacheDir is lexically
		// valid, so inspection passes): the charge is taken and released, and
		// the latest error stage before the client starts.
		coord, probeCalls := countingCoord(t, 1<<40)
		cacheDir := filepath.Join(tmp, "overfull-cache")
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			t.Fatal(err)
		}
		big := filepath.Join(cacheDir, "preexisting.bin")
		if err := os.WriteFile(big, make([]byte, cacheCap+1), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := New(context.Background(), Config{Metainfo: fx.Metainfo, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
		if err == nil {
			_ = s.Close()
			t.Fatal("New admitted a cache dir above capacity")
		}
		if !errors.Is(err, ErrAdmission) {
			t.Fatalf("err = %v, want ErrAdmission", err)
		}
		if *probeCalls != 1 {
			t.Fatalf("the probe ran %d time(s), want exactly 1 (reserved, then released)", *probeCalls)
		}
		if got := coord.InFlight(); got != 0 {
			t.Fatalf("InFlight = %d after the refusal, want 0", got)
		}
		if _, serr := os.Lstat(big); serr != nil {
			t.Fatalf("refusal disturbed the pre-existing cache: %v", serr)
		}
	})

	t.Run("cancelled context charges nothing", func(t *testing.T) {
		// Reserve checks the context before consulting the probe: a cancelled
		// attempt never reserves, and the cache directory is never created.
		coord, probeCalls := countingCoord(t, 1<<40)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cacheDir := filepath.Join(tmp, "cancelled-cache")
		s, err := New(ctx, Config{Metainfo: fx.Metainfo, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
		if err == nil {
			_ = s.Close()
			t.Fatal("New admitted a cancelled context")
		}
		if !errors.Is(err, ErrAdmission) || !errors.Is(err, diskbudget.ErrCancelled) {
			t.Fatalf("err = %v, want ErrAdmission wrapping ErrCancelled", err)
		}
		if *probeCalls != 0 {
			t.Fatalf("the probe ran %d time(s) under a cancelled context, want 0", *probeCalls)
		}
		if got := coord.InFlight(); got != 0 {
			t.Fatalf("InFlight = %d, want 0", got)
		}
		if _, serr := os.Lstat(cacheDir); !os.IsNotExist(serr) {
			t.Fatalf("refused New left %s behind: %v", cacheDir, serr)
		}
	})

	// Coverage note (review finding, text only): the LATEST error stage —
	// startClient failing after the reserve — has no deterministic test here,
	// because no seam can fail torrent.NewClient/AddTorrent from outside New.
	// It is structurally covered by the admitted guard in New, which releases
	// the reservation on every return after the reserve.
}

// TestBudgetSerializesAdmissionOfTwoSources proves what one shared
// coordinator means for two sequential admissions: both Sources receive the
// SAME *diskbudget.Coordinator pointer, and the recording probe proves the
// second admission's measurement saw the first's reservation in flight
// (InFlight = cacheCap at probe time) — the refusal follows from that
// sharing, not from two independent budgets. The two New calls here are
// SEQUENTIAL by design: this test proves account sharing, not concurrency.
// The gate-level serialization of concurrent admissions (the measure-charge
// barrier, at most one decision at a time) is proven in diskbudget itself —
// see diskbudget.TestBarrierBetweenMeasureAndChargeAdmitsExactlyOne and
// diskbudget.TestConcurrentReservationsTakeOnlyWhatFits. The probe runs
// synchronously inside Reserve, in the caller's goroutine, so the snapshots
// need no synchronization and no sleep.
func TestBudgetSerializesAdmissionOfTwoSources(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-serialize", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	dead := deadLoopbackAddr(t)

	// The probe records what the coordinator held in flight at the moment of
	// each measurement: 0 for the first admission, the first Source's charge
	// for the second.
	var coord *diskbudget.Coordinator
	var inflightAtProbe []int64
	probe := func(context.Context) (int64, error) {
		inflightAtProbe = append(inflightAtProbe, coord.InFlight())
		return cacheCap, nil // room for exactly one estimate
	}
	c, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: probe, Floor: 0, Margin: 0})
	if err != nil {
		t.Fatal(err)
	}
	coord = c // same pointer handed to BOTH Sources below

	firstDir := filepath.Join(tmp, "cache-first")
	winner, err := New(context.Background(), Config{Metainfo: fx.Metainfo, CacheDir: firstDir, Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	if got := coord.InFlight(); got != cacheCap {
		t.Fatalf("first Source holds %d, want %d", got, cacheCap)
	}
	loserDir := filepath.Join(tmp, "cache-second")
	loser, err := New(context.Background(), Config{Metainfo: fx.Metainfo, CacheDir: loserDir, Capacity: cacheCap, Peers: []string{dead}, Budget: coord})
	if err == nil {
		_ = loser.Close()
		_ = winner.Close()
		t.Fatal("the second Source was admitted over a domain already fully reserved")
	}
	if !errors.Is(err, diskbudget.ErrInsufficient) {
		t.Fatalf("second Source err = %v, want ErrInsufficient", err)
	}
	// The sharing proof: exactly two measurements went through the one
	// coordinator, and the loser's measurement saw the winner's reservation
	// in flight. Two independent coordinators would record 0 here.
	if len(inflightAtProbe) != 2 {
		t.Fatalf("probe ran %d time(s), want exactly 2 (one per admission)", len(inflightAtProbe))
	}
	if inflightAtProbe[0] != 0 {
		t.Fatalf("winner's measurement saw InFlight = %d, want 0", inflightAtProbe[0])
	}
	if inflightAtProbe[1] != cacheCap {
		t.Fatalf("second admission's measurement saw InFlight = %d, want %d (the first Source's reservation in flight)", inflightAtProbe[1], cacheCap)
	}
	if _, serr := os.Lstat(loserDir); !os.IsNotExist(serr) {
		t.Fatalf("the loser created %s before being refused: %v", loserDir, serr)
	}
	if got := coord.InFlight(); got != cacheCap {
		t.Fatalf("winner's charge disturbed: %d, want %d", got, cacheCap)
	}
	if err := winner.Close(); err != nil {
		t.Fatalf("winner Close: %v", err)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("after winner Close: InFlight = %d, want 0", got)
	}
}

// TestNilBudgetKeepsCurrentBehavior pins the opt-in: without Budget, New
// behaves exactly as before and succeeds with no coordinator anywhere.
func TestNilBudgetKeepsCurrentBehavior(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-nil", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, _ := budgetConfig(t, fx, nil)
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New without budget: %v", err)
	}
	if s.budget != nil {
		t.Fatal("a nil Budget produced a reservation")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
