// Package diskbudget is a self-contained admission coordinator for the free space
// of one explicit local storage domain.
//
// # Wiring
//
// The single, OPT-IN wiring point is publicationstream.Config.Budget: a nil
// coordinator means the caller never consults this package, exactly the
// pre-wiring behavior; a set one makes New reserve before its first side
// effect and release on every error path and on Close. publicationbridge only
// forwards its Config.DiskBudget there. Nothing in cmd/ constructs a
// coordinator, and the server, the workers, the storage wrappers and the
// promotion paths do not import it; broader wiring remains gated on a separately proven
// quota/volume and on coverage those slices do not have.
//
// # What it does
//
// One Coordinator per domain serializes the decision "is there room for this
// mutation" and the charge that follows it. Reserve measures the bytes
// available (through an injected, reliable Probe), subtracts what is already
// reserved in flight, adds the caller's margin to its estimate, and refuses
// the reservation when the remainder would fall under the configured floor.
// The charge is held until Release, so two callers racing for the last room
// admit exactly one, and the loser starts no I/O.
//
// What it does NOT do, and must not be read as doing
//
//   - It is not a physical ceiling. The estimate is the caller's; an
//     underestimated mutation can still fill the domain. Only the filesystem
//     (a bounded volume or a verified block quota covering the whole root)
//     imposes a hard cap.
//   - It is not a guaranteed floor. On a shared filesystem other writers
//     consume the same space between the measurement and the write; the floor
//     is an admission CONDITION, never a promise. A guaranteed floor needs a
//     dedicated domain with headroom secured outside this package.
//   - Release gives back exactly what was charged, once. It never credits
//     space: an unlink that failed, or a file still open, leaves the bytes
//     allocated and the next measurement says so.
//   - Cancelling the context of a reservation does not release it: an
//     interrupted write may already have allocated bytes, so only the holder
//     decides when the operation is over.
//   - It deletes nothing, touches no mount and no operating-system setting.
//
// Fail closed throughout: an unavailable or negative measurement, an
// overflowing estimate, a missing namespace and a cancelled context all
// refuse the reservation without charging anything.
package diskbudget

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	// ErrConfig: the configuration names no domain, has no probe, or carries
	// a negative floor or margin. No coordinator exists for it.
	ErrConfig = errors.New("diskbudget: invalid configuration")
	// ErrNamespace: a reservation must name the namespace (source, job,
	// promotion) it is for, so in-flight space can be attributed.
	ErrNamespace = errors.New("diskbudget: a namespace is required")
	// ErrOverflow: the estimate is negative, or estimate plus margin has no
	// int64 representation.
	ErrOverflow = errors.New("diskbudget: reservation size overflows")
	// ErrMeasure: the probe failed or answered a negative figure. Admission
	// is closed until it measures again; "zero available" is never assumed.
	ErrMeasure = errors.New("diskbudget: available space could not be measured")
	// ErrInsufficient: available minus in-flight minus the request would
	// fall under the floor. The mutation must not start.
	ErrInsufficient = errors.New("diskbudget: insufficient space above the floor")
	// ErrCancelled: the context was already done, or ended before the charge
	// landed. Nothing was charged.
	ErrCancelled = errors.New("diskbudget: reservation cancelled")
	// ErrDomainConflict: a Registry already holds this domain with another
	// floor or margin.
	ErrDomainConflict = errors.New("diskbudget: domain opened with another configuration")
)

// Probe reports the bytes available to this process on the domain's root.
// It must be reliable: a failure is an error, never a zero. statfs on the
// anchored root is the reference implementation (StatfsProbe); a best-effort
// helper that swallows errors is not an admission primitive.
type Probe func(ctx context.Context) (available int64, err error)

// Config describes one storage domain. Domain is its explicit identity (the
// anchored root, a volume or quota name) and is required: there is no
// default domain and no fallback. Floor is the number of bytes that must
// remain free, after every in-flight reservation, for a new one to be
// admitted. Margin is added to every estimate to cover rounding and
// metadata. Floor and Margin are never negative.
type Config struct {
	Domain string
	Probe  Probe
	Floor  int64
	Margin int64
}

// Coordinator is the admission coordinator of one domain. Safe for concurrent
// use. Decisions (measure, then charge) are serialized through a gate, so a
// measurement is always paired with the in-flight figure it was decided
// against; the counters have their own short lock, so Release never waits on
// a probe that hangs, and a waiter whose context ends leaves the gate queue.
type Coordinator struct {
	domain string
	probe  Probe
	floor  int64
	margin int64

	// gate holds at most one decision at a time; acquiring it is
	// cancellable through the reserving context.
	gate chan struct{}

	// mu guards inflight and byNS only; it is never held across the probe.
	mu       sync.Mutex
	inflight int64
	byNS     map[string]int64

	// beforeCharge is a test seam, nil in production: called under the lock
	// after the measurement and the fit check, right before the charge, so a
	// test can park one admission exactly between the two steps.
	beforeCharge func()
}

// New validates cfg and returns the domain's coordinator. The probe is not
// called here: a coordinator may exist for a domain that is temporarily
// unmeasurable; every Reserve fails closed until it measures again.
func New(cfg Config) (*Coordinator, error) {
	domain := strings.TrimSpace(cfg.Domain)
	switch {
	case domain == "":
		return nil, fmt.Errorf("%w: a domain is required", ErrConfig)
	case cfg.Probe == nil:
		return nil, fmt.Errorf("%w: domain %q has no probe", ErrConfig, domain)
	case cfg.Floor < 0:
		return nil, fmt.Errorf("%w: domain %q has a negative floor %d", ErrConfig, domain, cfg.Floor)
	case cfg.Margin < 0:
		return nil, fmt.Errorf("%w: domain %q has a negative margin %d", ErrConfig, domain, cfg.Margin)
	}
	return &Coordinator{
		domain: domain,
		probe:  cfg.Probe,
		floor:  cfg.Floor,
		margin: cfg.Margin,
		byNS:   make(map[string]int64),
		gate:   make(chan struct{}, 1),
	}, nil
}

// Domain is the identity this coordinator was opened for.
func (c *Coordinator) Domain() string { return c.domain }

// Floor is the bytes that must stay free above every in-flight reservation.
func (c *Coordinator) Floor() int64 { return c.floor }

// Margin is the bytes added to every estimate.
func (c *Coordinator) Margin() int64 { return c.margin }

// InFlight is the sum of the bytes held by live reservations (estimates
// plus margins). It is what this coordinator charged, not what the domain
// holds.
func (c *Coordinator) InFlight() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight
}

// InFlightByNamespace returns a copy of the bytes held per namespace; live
// namespaces only.
func (c *Coordinator) InFlightByNamespace() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(c.byNS))
	for ns, n := range c.byNS {
		out[ns] = n
	}
	return out
}

// Reserve decides whether a mutation estimated at estimate bytes may start
// in namespace, and charges estimate plus the domain margin until the
// returned Reservation is released. Call it BEFORE the mutation, with an
// estimate that covers everything the mutation allocates at its peak (for a
// promotion that copies while the chunks still exist, that is both copies).
//
// It fails closed with ErrCancelled, ErrNamespace, ErrOverflow, ErrMeasure
// or ErrInsufficient, charging nothing in any of those cases, and returns a
// nil Reservation alongside the error. Admissions are serialized; a caller
// waiting for its turn is released from the wait when its context ends.
// Cancellation is honoured up to the charge: the context is checked again
// under the lock, immediately before the charge, so a context that ended
// before that point never yields a reservation; one that ends afterwards
// does not undo it. The context governs the admission only: once a
// reservation exists it is the holder's to release.
func (c *Coordinator) Reserve(ctx context.Context, namespace string, estimate int64) (*Reservation, error) {
	// Fail closed on a coordinator that bypassed New: a zero value (or one
	// assembled without a probe) has a nil gate, and waiting on a nil channel
	// would block until the context ends, reporting a cancellation that is
	// really a misconfiguration. ErrConfig names the cause at once.
	if c.gate == nil || c.probe == nil {
		return nil, fmt.Errorf("%w: coordinator was not built by New", ErrConfig)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCancelled, err)
	}
	namespace, need, err := c.admissionNeed(namespace, estimate)
	if err != nil {
		return nil, err
	}

	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: domain %q namespace %q: %w", ErrCancelled, c.domain, namespace, ctx.Err())
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: domain %q namespace %q: %w", ErrCancelled, c.domain, namespace, err)
	}

	// The in-flight figure the measurement is decided against is the one
	// read BEFORE the probe. Releases may land while probing (they do not
	// take the gate) and only lower it, so using the earlier, higher figure
	// is at least as strict as if the release had come after the charge.
	c.mu.Lock()
	inflightAtMeasure := c.inflight
	c.mu.Unlock()

	available, err := c.measure(ctx, namespace)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	// The fit check is made of comparisons, never of subtractions that could
	// wrap: a live reservation of MaxInt64 over a domain now measuring 0
	// would otherwise turn the balance positive and admit anything. Each
	// subtraction below is reached only after proving its operands ordered,
	// so it is exact.
	if inflightAtMeasure > available || need > available-inflightAtMeasure || available-inflightAtMeasure-need < c.floor {
		return nil, fmt.Errorf("%w: domain %q namespace %q: %d bytes (+%d margin) do not fit: %d available, %d reserved in flight, floor %d",
			ErrInsufficient, c.domain, namespace, estimate, c.margin, available, inflightAtMeasure, c.floor)
	}
	if c.beforeCharge != nil {
		c.beforeCharge()
	}
	// The linearization point of cancellation: checked here, under the
	// counters' lock, immediately before the charge. A context that ends
	// after this check no longer undoes the admission — the holder releases
	// it — and one that ended before it is refused, whatever the probe did.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: domain %q namespace %q: ended before the charge: %w", ErrCancelled, c.domain, namespace, err)
	}
	// inflight <= inflightAtMeasure <= available and inflight+need <=
	// inflightAtMeasure+need <= available: the charge cannot overflow.
	c.inflight += need
	c.byNS[namespace] += need
	return &Reservation{state: &reservationState{c: c, namespace: namespace, estimate: estimate, held: need}}, nil
}

// admissionNeed validates the request before any wait: it returns the
// trimmed namespace and the bytes to charge (estimate plus the margin),
// refusing an empty namespace, a negative estimate or a sum that wraps.
func (c *Coordinator) admissionNeed(namespace string, estimate int64) (string, int64, error) {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		return "", 0, fmt.Errorf("%w: domain %q", ErrNamespace, c.domain)
	}
	if estimate < 0 {
		return "", 0, fmt.Errorf("%w: domain %q namespace %q: a negative estimate %d", ErrOverflow, c.domain, namespace, estimate)
	}
	need := estimate + c.margin
	if need < 0 { // estimate and margin are non-negative: a negative sum is the wrap
		return "", 0, fmt.Errorf("%w: domain %q namespace %q: %d bytes plus a margin of %d", ErrOverflow, c.domain, namespace, estimate, c.margin)
	}
	return namespace, need, nil
}

// measure runs the probe and classifies its outcome: a context that ended
// (or a probe error caused by it) is ErrCancelled, any other probe failure
// or a negative figure is ErrMeasure.
func (c *Coordinator) measure(ctx context.Context, namespace string) (int64, error) {
	available, err := c.probe(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil || (err != nil && errors.Is(err, ctx.Err())) {
		return 0, fmt.Errorf("%w: domain %q namespace %q: %w", ErrCancelled, c.domain, namespace, ctx.Err())
	}
	if err != nil {
		return 0, fmt.Errorf("%w: domain %q namespace %q: %w", ErrMeasure, c.domain, namespace, err)
	}
	if available < 0 {
		return 0, fmt.Errorf("%w: domain %q namespace %q: the probe reported %d available bytes", ErrMeasure, c.domain, namespace, available)
	}
	return available, nil
}

// Reservation is one charged admission. Release it exactly once, when the
// mutation it gated has ended — successfully or not. Safe for concurrent use.
//
// The release state lives behind a pointer shared by every copy of the
// value, so a caller that returns or stores Reservation by value cannot turn
// one charge into two releases: the original and its copies abate it once.
type Reservation struct {
	state *reservationState
}

// reservationState is what copies of a Reservation share.
type reservationState struct {
	c         *Coordinator
	namespace string
	estimate  int64
	held      int64
	once      sync.Once
	released  atomic.Bool
}

// Namespace is the namespace the reservation was taken in.
func (r *Reservation) Namespace() string { return r.state.namespace }

// Estimate is the estimate the holder passed to Reserve.
func (r *Reservation) Estimate() int64 { return r.state.estimate }

// Bytes is what the reservation holds: estimate plus the domain margin.
func (r *Reservation) Bytes() int64 { return r.state.held }

// Released reports whether Release has run, on this value or on any copy.
func (r *Reservation) Released() bool { return r.state.released.Load() }

// Release returns Bytes to the coordinator exactly once across the original
// and every copy, and is harmless afterwards. It never waits on an admission
// in progress, whatever its probe is doing. It gives back only what was
// charged: it never adds to the measured available space, so a removal that
// failed or a file still open keeps its bytes on the domain as far as the
// next measurement is concerned.
func (r *Reservation) Release() {
	st := r.state
	st.once.Do(func() {
		c := st.c
		c.mu.Lock()
		c.inflight -= st.held
		if c.byNS[st.namespace] -= st.held; c.byNS[st.namespace] <= 0 {
			delete(c.byNS, st.namespace)
		}
		c.mu.Unlock()
		st.released.Store(true)
	})
}

// Registry hands out one Coordinator per domain inside this process, so two
// openers of the same namespace (a rebuild opening a second client over the
// same root, two Sources over one cache) charge the same budget instead of
// each believing it owns the space. It is an in-process convenience and
// nothing more: it is not a lock across processes and not a proof of
// confinement or of a quota, which only the volume or the block quota gives.
// The zero Registry is ready to use.
type Registry struct {
	mu       sync.Mutex
	byDomain map[string]*Coordinator
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{byDomain: make(map[string]*Coordinator)}
}

// Open returns the coordinator of cfg.Domain, creating it with cfg on first
// use. Reopening the domain with the same floor and margin returns the live
// coordinator (its probe, the first opener's, is kept: probes are functions
// and cannot be compared); with another floor or margin it fails with
// ErrDomainConflict instead of reinterpreting the live budget. An invalid
// configuration fails with ErrConfig and registers nothing.
func (reg *Registry) Open(cfg Config) (*Coordinator, error) {
	c, err := New(cfg)
	if err != nil {
		return nil, err
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if reg.byDomain == nil {
		reg.byDomain = make(map[string]*Coordinator)
	}
	live, ok := reg.byDomain[c.domain]
	if !ok {
		reg.byDomain[c.domain] = c
		return c, nil
	}
	if live.floor != c.floor || live.margin != c.margin {
		return nil, fmt.Errorf("%w: domain %q is open with floor %d and margin %d, reopened with floor %d and margin %d",
			ErrDomainConflict, c.domain, live.floor, live.margin, c.floor, c.margin)
	}
	return live, nil
}

// StatfsProbe returns a Probe over root that reports the bytes available to
// unprivileged users (Bavail — what is actually usable, not Bfree) on the
// platform's own block unit (Frsize where the system reports one). A product
// that does not fit int64 saturates; a negative available count, a missing
// unit or a failing statfs — including a root that does not exist — is an
// error (ErrMeasure), so the coordinator closes admission instead of reading
// a wrapped or fabricated figure. statfs cannot be interrupted; the context
// is honoured by the coordinator once the call returns. Read-only: nothing
// is created under root.
func StatfsProbe(root string) Probe {
	return func(context.Context) (int64, error) {
		unit, blocks, err := statfsAvailableBlocks(root)
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrMeasure, err)
		}
		return availableFromStatfs(unit, blocks)
	}
}

// availableFromStatfs converts a block unit and a block count into bytes.
// A non-positive unit or a negative count is ErrMeasure (nothing is
// measured); only a positive product that does not fit int64 saturates.
func availableFromStatfs(unit, blocks int64) (int64, error) {
	if unit <= 0 {
		return 0, fmt.Errorf("%w: a block unit of %d", ErrMeasure, unit)
	}
	if blocks < 0 {
		return 0, fmt.Errorf("%w: %d available blocks", ErrMeasure, blocks)
	}
	if blocks == 0 {
		return 0, nil
	}
	if unit > math.MaxInt64/blocks {
		return math.MaxInt64, nil
	}
	return unit * blocks, nil
}
