package diskbudget

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fixedProbe answers a fixed available figure (settable by the test) and
// counts its calls; it never touches the filesystem.
type fixedProbe struct {
	avail atomic.Int64
	err   atomic.Pointer[error]
	calls atomic.Int64
}

func newFixedProbe(avail int64) *fixedProbe {
	p := &fixedProbe{}
	p.avail.Store(avail)
	return p
}

func (p *fixedProbe) probe(context.Context) (int64, error) {
	p.calls.Add(1)
	if e := p.err.Load(); e != nil {
		return 0, *e
	}
	return p.avail.Load(), nil
}

// failWith makes every call fail with err; clearError restores the figure.
func (p *fixedProbe) failWith(err error) { p.err.Store(&err) }
func (p *fixedProbe) clearError()        { p.err.Store(nil) }

func baseConfig(p *fixedProbe) Config {
	return Config{Domain: "test-domain", Probe: p.probe, Floor: 0, Margin: 0}
}

func mustReserve(tb testing.TB, c *Coordinator, ns string, n int64) *Reservation {
	tb.Helper()
	r, err := c.Reserve(context.Background(), ns, n)
	if err != nil {
		tb.Fatalf("Reserve(%s, %d) failed: %v", ns, n, err)
	}
	return r
}

func TestNewRejectsIncompleteConfiguration(t *testing.T) {
	cases := []struct {
		name string
		cfg  func(p *fixedProbe) Config
		want error
	}{
		{"empty domain", func(p *fixedProbe) Config { return Config{Probe: p.probe} }, ErrConfig},
		{"blank domain", func(p *fixedProbe) Config { return Config{Domain: "  ", Probe: p.probe} }, ErrConfig},
		{"nil probe", func(*fixedProbe) Config { return Config{Domain: "d"} }, ErrConfig},
		{"negative floor", func(p *fixedProbe) Config {
			return Config{Domain: "d", Probe: p.probe, Floor: -1}
		}, ErrConfig},
		{"negative margin", func(p *fixedProbe) Config {
			return Config{Domain: "d", Probe: p.probe, Margin: -1}
		}, ErrConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFixedProbe(1 << 20)
			c, err := New(tc.cfg(p))
			if !errors.Is(err, tc.want) {
				t.Fatalf("New error = %v, want %v", err, tc.want)
			}
			if c != nil {
				t.Fatalf("New returned a coordinator %v alongside the error", c)
			}
			if p.calls.Load() != 0 {
				t.Fatalf("a rejected configuration measured the domain %d time(s)", p.calls.Load())
			}
		})
	}
}

func TestNewAcceptsZeroFloorAndZeroMargin(t *testing.T) {
	c, err := New(Config{Domain: "d", Probe: newFixedProbe(10).probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.Domain() != "d" || c.Floor() != 0 || c.Margin() != 0 || c.InFlight() != 0 {
		t.Fatalf("unexpected coordinator state: %q floor=%d margin=%d inflight=%d",
			c.Domain(), c.Floor(), c.Margin(), c.InFlight())
	}
}

func TestReserveMeasuresThenChargesTheEstimatePlusMargin(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(Config{Domain: "d", Probe: p.probe, Margin: 100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := mustReserve(t, c, "ns", 400)
	if r.Namespace() != "ns" || r.Estimate() != 400 || r.Bytes() != 500 {
		t.Fatalf("reservation = ns %q estimate %d bytes %d; want ns 400 500", r.Namespace(), r.Estimate(), r.Bytes())
	}
	if c.InFlight() != 500 {
		t.Fatalf("in flight = %d, want 500 (estimate plus margin)", c.InFlight())
	}
	if got := c.InFlightByNamespace(); got["ns"] != 500 || len(got) != 1 {
		t.Fatalf("by namespace = %v, want map[ns:500]", got)
	}
	if p.calls.Load() != 1 {
		t.Fatalf("probe calls = %d, want exactly one per admission", p.calls.Load())
	}
	r.Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight after release = %d, want 0", c.InFlight())
	}
	if got := c.InFlightByNamespace(); len(got) != 0 {
		t.Fatalf("by namespace after release = %v, want empty", got)
	}
	if r.Released() != true {
		t.Fatal("Released() = false after Release")
	}
}

func TestFloorStopsAdmissionBeforeTheDomainIsFull(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(Config{Domain: "d", Probe: p.probe, Floor: 300, Margin: 100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// 1000 - (600+100) = 300 == floor: admitted.
	r := mustReserve(t, c, "ns", 600)
	// 1000 - 700 - (1+100) = 199 < floor: refused, nothing charged.
	_, err = c.Reserve(context.Background(), "ns", 1)
	if !errors.Is(err, ErrInsufficient) {
		t.Fatalf("Reserve under the floor error = %v, want ErrInsufficient", err)
	}
	if c.InFlight() != 700 {
		t.Fatalf("a refused reservation changed in flight to %d, want 700", c.InFlight())
	}
	if got := c.InFlightByNamespace(); len(got) != 1 || got["ns"] != 700 {
		t.Fatalf("by namespace after refusal = %v, want map[ns:700]", got)
	}
	// The error names the figures the decision used, for the operator.
	want := ErrInsufficient.Error() + fmt.Sprintf(": domain %q namespace %q: 1 bytes (+%d margin) do not fit: %d available, %d reserved in flight, floor %d",
		"d", "ns", 100, 1000, 700, 300)
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
	r.Release()
	mustReserve(t, c, "ns", 1).Release()
}

func TestProbeExactlyAtFloorIsRefusedAndExactlyAboveAdmitted(t *testing.T) {
	p := newFixedProbe(0)
	c, err := New(Config{Domain: "d", Probe: p.probe, Floor: 500})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.Reserve(context.Background(), "ns", 0)
	if !errors.Is(err, ErrInsufficient) {
		t.Fatalf("zero bytes with nothing above the floor error = %v, want ErrInsufficient", err)
	}
	p.avail.Store(500)
	mustReserve(t, c, "ns", 0).Release()
	p.avail.Store(499)
	_, err = c.Reserve(context.Background(), "ns", 0)
	if !errors.Is(err, ErrInsufficient) {
		t.Fatalf("499 available floor 500 error = %v, want ErrInsufficient", err)
	}
	p.avail.Store(600)
	_, err = c.Reserve(context.Background(), "ns", 101)
	if !errors.Is(err, ErrInsufficient) {
		t.Fatalf("600 available floor 500 reserve 101 error = %v, want ErrInsufficient", err)
	}
	// 600 - 100 = 500 == floor: the floor is a minimum, inclusive.
	mustReserve(t, c, "ns", 100).Release()
}

func TestReserveFailsClosedWhenMeasurementFails(t *testing.T) {
	p := newFixedProbe(1 << 40)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	measureErr := errors.New("statfs: input/output error")
	p.failWith(measureErr)
	r, err := c.Reserve(context.Background(), "ns", 1)
	if !errors.Is(err, ErrMeasure) || !errors.Is(err, measureErr) {
		t.Fatalf("Reserve error = %v, want ErrMeasure wrapping the probe error", err)
	}
	if r != nil {
		t.Fatal("a failed measurement still returned a reservation")
	}
	if c.InFlight() != 0 {
		t.Fatalf("a failed measurement charged %d bytes", c.InFlight())
	}
	// A probe that answers a negative figure is as unusable as an error.
	p.clearError()
	p.avail.Store(-1)
	if _, err := c.Reserve(context.Background(), "ns", 1); !errors.Is(err, ErrMeasure) {
		t.Fatalf("negative available error = %v, want ErrMeasure", err)
	}
	if c.InFlight() != 0 {
		t.Fatalf("a negative measurement charged %d bytes", c.InFlight())
	}
	// Recovery: once the probe answers again, admission resumes.
	p.avail.Store(100)
	mustReserve(t, c, "ns", 100).Release()
}

func TestReserveRefusesOverflowingEstimates(t *testing.T) {
	p := newFixedProbe(math.MaxInt64)
	c, err := New(Config{Domain: "d", Probe: p.probe, Margin: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cases := []struct {
		name     string
		estimate int64
	}{
		{"negative", -1},
		{"min int64", math.MinInt64},
		{"max int64 plus margin", math.MaxInt64},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := c.Reserve(context.Background(), "ns", tc.estimate)
			if !errors.Is(err, ErrOverflow) {
				t.Fatalf("Reserve(%d) error = %v, want ErrOverflow", tc.estimate, err)
			}
			if r != nil {
				t.Fatal("an overflowing estimate returned a reservation")
			}
			if c.InFlight() != 0 {
				t.Fatalf("an overflowing estimate charged %d bytes", c.InFlight())
			}
		})
	}
	// An estimate that fits the saturating figure exactly (with the margin)
	// is admitted rather than mistaken for an overflow.
	p.avail.Store(math.MaxInt64)
	mustReserve(t, c, "ns", math.MaxInt64-1).Release()
}

func TestNamespaceIsRequired(t *testing.T) {
	c, err := New(baseConfig(newFixedProbe(1 << 20)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, ns := range []string{"", "   "} {
		r, err := c.Reserve(context.Background(), ns, 1)
		if !errors.Is(err, ErrNamespace) {
			t.Fatalf("Reserve(%q) error = %v, want ErrNamespace", ns, err)
		}
		if r != nil || c.InFlight() != 0 {
			t.Fatalf("Reserve(%q) returned %v with %d in flight", ns, r, c.InFlight())
		}
	}
}

func TestReservationIsNotReleasedByCancellingItsContext(t *testing.T) {
	c, err := New(baseConfig(newFixedProbe(1000)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	// The reservation is admitted under ctx...
	r, err := c.Reserve(ctx, "ns", 500)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	cancel()
	// ...and cancelling it afterwards changes nothing: an interrupted write
	// may already hold bytes, so only Release gives them back.
	if c.InFlight() != 500 || r.Released() {
		t.Fatalf("cancellation changed the reservation: in flight %d released %v; want 500 false", c.InFlight(), r.Released())
	}
	r.Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight after release = %d", c.InFlight())
	}
}

// TestZeroValueCoordinatorFailsClosedImmediately proves a Coordinator that
// bypassed New (zero value, or assembled without a probe) refuses at once
// with ErrConfig instead of blocking on the nil gate: the context timeout is
// deliberately shorter than any legitimate admission wait, so a block would
// surface as ErrCancelled and fail this test. Nothing is charged.
func TestZeroValueCoordinatorFailsClosedImmediately(t *testing.T) {
	for name, c := range map[string]*Coordinator{
		"zero value":         {},
		"gate without probe": {gate: make(chan struct{}, 1)},
		"probe without gate": {probe: newFixedProbe(1 << 20).probe},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			r, err := c.Reserve(ctx, "ns", 1)
			if err == nil {
				r.Release()
				t.Fatal("a coordinator that bypassed New admitted a reservation")
			}
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("err = %v, want ErrConfig", err)
			}
			if errors.Is(err, ErrCancelled) {
				t.Fatalf("Reserve blocked on an unusable coordinator until the context ended: err = %v", err)
			}
			if r != nil {
				t.Fatal("a refused Reserve returned a non-nil reservation")
			}
			if got := c.InFlight(); got != 0 {
				t.Fatalf("InFlight = %d, want 0", got)
			}
		})
	}
}

func TestReserveHonoursCancellation(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Cancelled before the call: nothing is measured or charged.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := c.Reserve(ctx, "ns", 1)
	if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Reserve with a cancelled context error = %v, want ErrCancelled wrapping context.Canceled", err)
	}
	if r != nil || c.InFlight() != 0 || p.calls.Load() != 0 {
		t.Fatalf("a cancelled reservation returned %v, charged %d, measured %d times", r, c.InFlight(), p.calls.Load())
	}

	// Cancelled while the probe is in flight (a probe that ignores its
	// context, like statfs on a hung mount): still refused, nothing charged.
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := func(context.Context) (int64, error) {
		close(entered)
		<-release
		return 1000, nil
	}
	c2, err := New(Config{Domain: "slow", Probe: slow})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := c2.Reserve(ctx2, "ns", 1)
		errCh <- err
	}()
	<-entered
	cancel2()
	close(release)
	err = <-errCh
	if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Reserve cancelled during the probe error = %v, want ErrCancelled wrapping context.Canceled", err)
	}
	if c2.InFlight() != 0 {
		t.Fatalf("a reservation cancelled during the probe charged %d bytes", c2.InFlight())
	}

	// Any context error is reported as cancelled, not as a measurement
	// failure: the holder asked for the admission under an expired context.
	cctx, ccancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer ccancel()
	c3 := &fixedProbe{}
	c3.failWith(context.DeadlineExceeded)
	c, err = New(baseConfig(c3))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.Reserve(cctx, "ns", 1); !errors.Is(err, ErrCancelled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired context error = %v, want ErrCancelled wrapping context.DeadlineExceeded", err)
	}
}

func TestReleaseIsIdempotentAndConcurrentlySafe(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := mustReserve(t, c, "ns", 700)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); r.Release() }()
	}
	wg.Wait()
	r.Release()
	if c.InFlight() != 0 {
		t.Fatalf("16 concurrent releases plus one more left %d in flight, want 0 (never negative)", c.InFlight())
	}
	if !r.Released() {
		t.Fatal("Released() = false")
	}
	// The space is back exactly once, and no more: 1000 fits again (margin
	// 0), 1001 does not — a double release invented no credit.
	mustReserve(t, c, "ns", 1000).Release()
	if _, err := c.Reserve(context.Background(), "ns", 1001); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("after a double release Reserve(1001) error = %v, want ErrInsufficient (no credit invented)", err)
	}
}

func TestReleaseNeverCreditsSpaceTheProbeDoesNotReport(t *testing.T) {
	// Models an unlinked-but-still-open file or a failed removal: the
	// reservation ends, yet the bytes stay allocated on the domain.
	p := newFixedProbe(1000)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := mustReserve(t, c, "ns", 800)
	r.Release()
	p.avail.Store(150) // the domain still holds the 800 bytes
	if _, err := c.Reserve(context.Background(), "ns", 200); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("Reserve after a release that freed nothing error = %v, want ErrInsufficient", err)
	}
	mustReserve(t, c, "ns", 150).Release()
}

func TestNamespacesShareOneDomainFloor(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(Config{Domain: "d", Probe: p.probe, Floor: 100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := mustReserve(t, c, "source-a", 700)
	if _, err := c.Reserve(context.Background(), "source-b", 250); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("source-b over the shared floor error = %v, want ErrInsufficient", err)
	}
	if got := c.InFlightByNamespace(); got["source-a"] != 700 || got["source-b"] != 0 {
		t.Fatalf("by namespace = %v, want source-a 700 and source-b 0", got)
	}
	a.Release()
	b := mustReserve(t, c, "source-b", 250)
	b.Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight = %d, want 0", c.InFlight())
	}
}

func TestInFlightByNamespaceReturnsACopy(t *testing.T) {
	c, err := New(baseConfig(newFixedProbe(1000)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := mustReserve(t, c, "ns", 1)
	m := c.InFlightByNamespace()
	m["ns"] = 42
	m["other"] = 7
	r.Release()
	if got := c.InFlightByNamespace(); len(got) != 0 {
		t.Fatalf("mutating the returned map changed the coordinator: %v", got)
	}
}

// Deterministic race for the last room: the first admission is parked between
// the measurement and the charge while a second one arrives; only the first
// takes the room, and the second never gets a reservation.
func TestBarrierBetweenMeasureAndChargeAdmitsExactlyOne(t *testing.T) {
	p := newFixedProbe(1000)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	parked := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	c.beforeCharge = func() {
		once.Do(func() { close(parked); <-proceed })
	}
	first := make(chan *Reservation, 1)
	firstErr := make(chan error, 1)
	go func() {
		r, err := c.Reserve(context.Background(), "a", 600)
		firstErr <- err
		if r != nil {
			first <- r
		}
	}()
	<-parked
	secondErr := make(chan error, 1)
	go func() {
		_, err := c.Reserve(context.Background(), "b", 600)
		secondErr <- err
	}()
	// The second admission must not complete while the first holds the
	// decision: the probe and the charge are one serialized step.
	select {
	case err := <-secondErr:
		t.Fatalf("the second reservation completed while the first was between measure and charge: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(proceed)
	if err := <-firstErr; err != nil {
		t.Fatalf("first reservation: %v", err)
	}
	r := <-first
	if err := <-secondErr; !errors.Is(err, ErrInsufficient) {
		t.Fatalf("second reservation error = %v, want ErrInsufficient", err)
	}
	if c.InFlight() != 600 {
		t.Fatalf("in flight = %d, want 600 (exactly one admission)", c.InFlight())
	}
	r.Release()
}

func TestConcurrentReservationsTakeOnlyWhatFits(t *testing.T) {
	const (
		workers = 24
		avail   = 1000
		each    = 300
		want    = 3 // 900 <= 1000; a fourth needs 1200
	)
	p := newFixedProbe(avail)
	c, err := New(baseConfig(p))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var admitted atomic.Int64
	var refused atomic.Int64
	errs := make(chan error, workers)
	// Every admitted reservation is HELD until all workers have tried, so
	// the room is never recycled within the round: the sum admitted is what
	// the domain could take at once.
	var held sync.Map
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, err := c.Reserve(context.Background(), fmt.Sprintf("ns-%d", i%4), each)
			switch {
			case err == nil:
				admitted.Add(1)
				held.Store(i, r)
			case errors.Is(err, ErrInsufficient):
				refused.Add(1)
			default:
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("unexpected error: %v", err)
	}
	if admitted.Load() != want || refused.Load() != workers-want {
		t.Fatalf("admitted %d refused %d, want %d/%d", admitted.Load(), refused.Load(), want, workers-want)
	}
	if c.InFlight() != want*each {
		t.Fatalf("in flight while held = %d, want %d", c.InFlight(), want*each)
	}
	// Which three of the twenty-four win is not fixed; what is: every
	// namespace figure is a whole number of reservations and they sum to the
	// admitted total.
	sum := int64(0)
	for ns, n := range c.InFlightByNamespace() {
		if n%each != 0 {
			t.Fatalf("namespace %s holds %d, not a multiple of %d", ns, n, each)
		}
		sum += n
	}
	if sum != want*each {
		t.Fatalf("namespaces sum to %d, want %d", sum, want*each)
	}
	held.Range(func(_, v any) bool {
		v.(*Reservation).Release()
		return true
	})
	if c.InFlight() != 0 || len(c.InFlightByNamespace()) != 0 {
		t.Fatalf("in flight after every release = %d (%v), want 0", c.InFlight(), c.InFlightByNamespace())
	}
}

func TestRegistryGivesOneCoordinatorPerDomain(t *testing.T) {
	reg := NewRegistry()
	p := newFixedProbe(1000)
	a1, err := reg.Open(Config{Domain: "volume-a", Probe: p.probe, Floor: 0})
	if err != nil {
		t.Fatalf("Open volume-a: %v", err)
	}
	a2, err := reg.Open(Config{Domain: "volume-a", Probe: p.probe, Floor: 0})
	if err != nil {
		t.Fatalf("second Open volume-a: %v", err)
	}
	if a1 != a2 {
		t.Fatal("two opens of the same domain returned different coordinators")
	}
	// The two handles share one budget: a reservation through one is seen
	// by the other.
	mustReserve(t, a1, "ns", 800)
	if _, err := a2.Reserve(context.Background(), "ns", 300); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("second handle over the shared budget error = %v, want ErrInsufficient", err)
	}

	// A different domain is a different budget.
	b, err := reg.Open(Config{Domain: "volume-b", Probe: newFixedProbe(1000).probe})
	if err != nil {
		t.Fatalf("Open volume-b: %v", err)
	}
	if b == a1 {
		t.Fatal("different domains share a coordinator")
	}
	mustReserve(t, b, "ns", 300).Release()

	// Reopening with another floor/margin is a conflict, not a silent
	// reinterpretation of the live coordinator.
	for _, cfg := range []Config{
		{Domain: "volume-a", Probe: p.probe, Floor: 1},
		{Domain: "volume-a", Probe: p.probe, Margin: 1},
	} {
		if _, err := reg.Open(cfg); !errors.Is(err, ErrDomainConflict) {
			t.Fatalf("Open %v error = %v, want ErrDomainConflict", cfg, err)
		}
	}
	// An invalid configuration is rejected before any lookup.
	if _, err := reg.Open(Config{Domain: "volume-c"}); !errors.Is(err, ErrConfig) {
		t.Fatalf("Open invalid error = %v, want ErrConfig", err)
	}
	if _, ok := reg.byDomain["volume-c"]; ok {
		t.Fatal("an invalid configuration registered a domain")
	}
}

// A probe that hangs (statfs on a stale mount) must not take the whole
// coordinator hostage: a reservation that is over can still be released, and
// a waiter whose context ends leaves the queue instead of blocking on it.
func TestHungProbeDoesNotBlockReleaseOrACancelledWaiter(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var park atomic.Bool
	probe := func(context.Context) (int64, error) {
		if park.Load() {
			close(entered)
			<-release
		}
		return 1000, nil
	}
	c, err := New(Config{Domain: "d", Probe: probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := mustReserve(t, c, "done", 300)
	park.Store(true)
	// The blocked admission may or may not end up granted once the probe
	// returns: collect whatever it gets, release it, and always unblock the
	// probe and wait for the goroutine, whatever this test asserts.
	var granted *Reservation
	finished := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		<-finished
		if granted != nil {
			granted.Release()
		}
	})
	go func() {
		defer close(finished)
		granted, _ = c.Reserve(context.Background(), "hung", 1)
	}()
	<-entered

	released := make(chan struct{})
	go func() { done.Release(); close(released) }()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("Release of a finished reservation blocked behind a hung probe")
	}
	if c.InFlight() != 0 {
		t.Fatalf("in flight after release = %d, want 0", c.InFlight())
	}

	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan error, 1)
	go func() { _, err := c.Reserve(ctx, "waiter", 1); waiter <- err }()
	// The waiter is queued behind the hung decision; cancelling it must
	// return ErrCancelled without a reservation and without a probe call.
	cancel()
	select {
	case err := <-waiter:
		if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
			t.Fatalf("queued waiter error = %v, want ErrCancelled wrapping context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a cancelled waiter stayed queued behind a hung probe")
	}
	if c.InFlight() != 0 {
		t.Fatalf("a cancelled waiter charged %d bytes", c.InFlight())
	}
	// The cleanup unblocks the probe, waits for the goroutine and releases
	// the (single, harmless) reservation it may be granted.
}

// A release that lands while another admission is measuring must not make
// that admission more permissive than the figure it measured against: the
// in-flight snapshot is taken before the probe and is what the fit check uses.
func TestReleaseDuringProbeKeepsTheAdmissionConservative(t *testing.T) {
	avail := atomic.Int64{}
	avail.Store(1000)
	parked := make(chan struct{})
	resume := make(chan struct{})
	var calls atomic.Int64
	probe := func(context.Context) (int64, error) {
		if calls.Add(1) == 2 { // the first call is a's own admission
			close(parked)
			<-resume
		}
		return avail.Load(), nil
	}
	c, err := New(Config{Domain: "d", Probe: probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := mustReserve(t, c, "a", 700)
	type result struct {
		r   *Reservation
		err error
	}
	res := make(chan result, 2)
	// 1000 measured, 700 in flight at measurement: 400 cannot fit even
	// though a releases meanwhile.
	go func() { r, err := c.Reserve(context.Background(), "b", 400); res <- result{r, err} }()
	<-parked
	a.Release()
	close(resume)
	got := <-res
	if !errors.Is(got.err, ErrInsufficient) {
		t.Fatalf("Reserve(400) after a concurrent release error = %v, want ErrInsufficient", got.err)
	}
	// After the measurement completed, the released room is visible: 300
	// fits and is charged on top of the (now zero) in-flight figure.
	mustReserve(t, c, "b", 300).Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight = %d, want 0", c.InFlight())
	}
}

// A waiter queued behind a slow decision is admitted once it is its turn,
// against a fresh measurement of its own.
func TestQueuedWaiterIsMeasuredWhenItsTurnComes(t *testing.T) {
	avail := atomic.Int64{}
	avail.Store(1000)
	var calls atomic.Int64
	deciding := make(chan struct{}) // closed once the first decision holds the gate
	gate := make(chan struct{})
	probe := func(context.Context) (int64, error) {
		v := avail.Load() // measured before the domain may shrink
		if calls.Add(1) == 1 {
			close(deciding)
			<-gate
		}
		return v, nil
	}
	c, err := New(Config{Domain: "d", Probe: probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	first := make(chan *Reservation, 1)
	go func() { r, _ := c.Reserve(context.Background(), "first", 600); first <- r }()
	<-deciding // the first decision holds the gate, parked in its probe
	second := make(chan *Reservation, 1)
	go func() { r, _ := c.Reserve(context.Background(), "second", 600); second <- r }()
	avail.Store(200) // the domain shrank before the second was measured
	close(gate)
	if r := <-first; r != nil {
		r.Release()
	} else {
		t.Fatal("the first reservation failed")
	}
	r := <-second
	if r != nil {
		r.Release()
		t.Fatal("the second reservation was admitted against a measurement that predates its turn")
	}
	if calls.Load() != 2 {
		t.Fatalf("probe calls = %d, want one per decision", calls.Load())
	}
	if c.InFlight() != 0 {
		t.Fatalf("in flight = %d, want 0", c.InFlight())
	}
}

// Regression (review 🔴): the fit check must never underflow. A live
// reservation of MaxInt64, a domain now measuring 0 and a request of
// MaxInt64 used to compute a wrapped balance of 2 and admit the request,
// driving the counter to -2.
func TestFitCheckCannotUnderflowIntoAnAdmission(t *testing.T) {
	p := newFixedProbe(math.MaxInt64)
	c, err := New(Config{Domain: "d", Probe: p.probe})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	live := mustReserve(t, c, "live", math.MaxInt64)
	p.avail.Store(0)
	for _, ns := range []string{"a", "b"} {
		for _, estimate := range []int64{math.MaxInt64, 1, 0} {
			r, err := c.Reserve(context.Background(), ns, estimate)
			if !errors.Is(err, ErrInsufficient) {
				t.Fatalf("Reserve(%s, %d) over a full domain error = %v, want ErrInsufficient", ns, estimate, err)
			}
			if r != nil {
				t.Fatalf("Reserve(%s, %d) returned a reservation over a full domain", ns, estimate)
			}
			if c.InFlight() != math.MaxInt64 {
				t.Fatalf("a refused reservation changed in flight to %d, want %d", c.InFlight(), int64(math.MaxInt64))
			}
		}
	}
	live.Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight after release = %d, want 0", c.InFlight())
	}
	// The same shape with a smaller live figure: 700 in flight, 100
	// measured, 50 asked — 100-700-50 must not wrap into a positive balance.
	p.avail.Store(1000)
	hold := mustReserve(t, c, "hold", 700)
	p.avail.Store(100)
	if _, err := c.Reserve(context.Background(), "x", 50); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("Reserve(50) with 100 measured and 700 in flight error = %v, want ErrInsufficient", err)
	}
	hold.Release()
}

// Regression (review 🟡): cancellation is checked at the linearization point,
// under the counters' lock, right before the charge. Cancelling between the
// measurement and the charge refuses the reservation.
func TestCancellationAtTheChargePointRefuses(t *testing.T) {
	c, err := New(baseConfig(newFixedProbe(1000)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.beforeCharge = cancel // the context ends between the fit check and the charge
	r, err := c.Reserve(ctx, "ns", 1)
	if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Reserve cancelled at the charge point error = %v, want ErrCancelled wrapping context.Canceled", err)
	}
	if r != nil || c.InFlight() != 0 {
		t.Fatalf("a reservation cancelled at the charge point returned %v and charged %d", r, c.InFlight())
	}
	c.beforeCharge = nil
	mustReserve(t, c, "ns", 1).Release()
}

// Regression (review 🟡): a copy of a Reservation value shares the single
// release with the original; releasing both never abates the charge twice.
func TestReservationCopySharesTheSingleRelease(t *testing.T) {
	c, err := New(baseConfig(newFixedProbe(1000)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r := mustReserve(t, c, "ns", 700)
	cp := *r // a struct copy, as a caller returning Reservation by value would do
	if cp.Released() {
		t.Fatal("the copy reports released before any Release")
	}
	cp.Release()
	if !r.Released() || !cp.Released() {
		t.Fatal("releasing the copy did not mark the original released")
	}
	r.Release()
	if c.InFlight() != 0 {
		t.Fatalf("in flight after releasing original and copy = %d, want 0 (never negative)", c.InFlight())
	}
	if got := c.InFlightByNamespace(); len(got) != 0 {
		t.Fatalf("by namespace after both releases = %v, want empty", got)
	}
	mustReserve(t, c, "ns", 1000).Release()
}

func TestAvailableFromStatfsFailsClosedOnBadInput(t *testing.T) {
	cases := []struct {
		name         string
		unit, blocks int64
		want         int64
		wantErr      error
	}{
		{"bytes", 1, 7, 7, nil},
		{"4096-byte blocks", 4096, 10, 40960, nil},
		{"zero blocks", 4096, 0, 0, nil},
		{"negative signed count", 4096, -1, 0, ErrMeasure},
		{"zero unit", 0, 10, 0, ErrMeasure},
		{"negative unit", -4096, 10, 0, ErrMeasure},
		{"positive product that does not fit saturates", 1 << 40, 1 << 40, math.MaxInt64, nil},
		{"huge positive count saturates", 1 << 62, 8, math.MaxInt64, nil},
		{"exact fit at MaxInt64", 1, math.MaxInt64, math.MaxInt64, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := availableFromStatfs(tc.unit, tc.blocks)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("availableFromStatfs(%d, %d) error = %v, want %v", tc.unit, tc.blocks, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("availableFromStatfs(%d, %d) = %d, want %d", tc.unit, tc.blocks, got, tc.want)
			}
		})
	}
}

// Signed and unsigned Bavail conversions are separate functions so a
// negative count can never be mistaken for an unsigned one that saturates.
// These run on every platform; the adapters that feed them are exercised by
// the platform-tagged tests (statfs_*_test.go).
func TestBavailConversionsBySignedness(t *testing.T) {
	if n, err := blocksFromSignedBavail(-1); !errors.Is(err, ErrMeasure) || n != 0 {
		t.Fatalf("signed Bavail -1 = (%d, %v), want (0, ErrMeasure): the kernel reports more reserved than free", n, err)
	}
	if n, err := blocksFromSignedBavail(math.MinInt64); !errors.Is(err, ErrMeasure) || n != 0 {
		t.Fatalf("signed Bavail MinInt64 = (%d, %v), want (0, ErrMeasure)", n, err)
	}
	if n, err := blocksFromSignedBavail(0); err != nil || n != 0 {
		t.Fatalf("signed Bavail 0 = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := blocksFromSignedBavail(4096); err != nil || n != 4096 {
		t.Fatalf("signed Bavail 4096 = (%d, %v), want (4096, nil)", n, err)
	}
	if n, err := blocksFromUnsignedBavail(math.MaxInt64); err != nil || n != math.MaxInt64 {
		t.Fatalf("unsigned Bavail MaxInt64 = (%d, %v), want (MaxInt64, nil)", n, err)
	}
	// An unsigned count beyond int64 is a positive count with no int64
	// representation: it saturates (unlike a signed negative count).
	if n, err := blocksFromUnsignedBavail(uint64(math.MaxInt64) + 1); err != nil || n != math.MaxInt64 {
		t.Fatalf("unsigned Bavail above MaxInt64 = (%d, %v), want (MaxInt64, nil)", n, err)
	}
	for _, u := range []uint64{0, uint64(math.MaxInt64) + 1, math.MaxUint64} {
		if n, err := unitFromBsize(u); !errors.Is(err, ErrMeasure) || n != 0 {
			t.Fatalf("unitFromBsize(%d) = (%d, %v), want (0, ErrMeasure)", u, n, err)
		}
	}
	for _, u := range []uint64{1, 4096, math.MaxInt64} {
		if n, err := unitFromBsize(u); err != nil || n != int64(u) {
			t.Fatalf("unitFromBsize(%d) = (%d, %v), want (%d, nil)", u, n, err, u)
		}
	}
}
