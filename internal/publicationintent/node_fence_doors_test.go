package publicationintent

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// doorFixture drives an intent to the state a door needs, under a claim by
// the source node's current lease, and returns the door to call.
type doorFixture struct {
	name    string
	torrent bool
	stage   func(t *testing.T, s *doorSetup) func() error
}

type doorSetup struct {
	db      *sql.DB
	store   *Store
	journal *ObservedDigestStore
	in      Intent
	lease   Lease
}

func (s *doorSetup) advance(t *testing.T, step func(Lease) (Intent, error)) {
	t.Helper()
	next, err := step(s.lease)
	if err != nil {
		t.Fatal(err)
	}
	// Transitions return the row without its origin; Get hydrates it.
	full, err := s.store.Get(context.Background(), next.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.in, s.lease = full, leaseFor(t, next)
}

func (s *doorSetup) toRemoteCreated(t *testing.T) RemoteObject {
	t.Helper()
	ctx := context.Background()
	s.advance(t, func(l Lease) (Intent, error) { return s.store.StartPublishing(ctx, l) })
	remote := RemoteObject{AccountID: s.in.TargetAccountID, ObjectID: "object-" + s.in.ID, Version: "generation-" + s.in.ID}
	s.advance(t, func(l Lease) (Intent, error) { return s.store.RecordRemoteCreated(ctx, l, remote) })
	return remote
}

var leasedDoors = []doorFixture{
	{"Renew", false, func(t *testing.T, s *doorSetup) func() error {
		return func() error { _, err := s.store.Renew(context.Background(), s.lease, time.Minute); return err }
	}},
	{"StartPublishing", false, func(t *testing.T, s *doorSetup) func() error {
		return func() error { _, err := s.store.StartPublishing(context.Background(), s.lease); return err }
	}},
	{"RecordRemoteCreated", false, func(t *testing.T, s *doorSetup) func() error {
		s.advance(t, func(l Lease) (Intent, error) { return s.store.StartPublishing(context.Background(), l) })
		remote := RemoteObject{AccountID: "provider-account", ObjectID: "object", Version: "generation"}
		return func() error { _, err := s.store.RecordRemoteCreated(context.Background(), s.lease, remote); return err }
	}},
	{"RecordVerification", false, func(t *testing.T, s *doorSetup) func() error {
		s.toRemoteCreated(t)
		ev := Verification{Method: EvidenceExactVersionFullRead, Algorithm: s.in.DigestAlgorithm, Digest: s.in.ContentDigest}
		return func() error { _, err := s.store.RecordVerification(context.Background(), s.lease, ev); return err }
	}},
	{"Fail", false, func(t *testing.T, s *doorSetup) func() error {
		return func() error { _, err := s.store.Fail(context.Background(), s.lease, "node fence fixture"); return err }
	}},
	{"ObservedDigestStore.Record", true, func(t *testing.T, s *doorSetup) func() error {
		remote := s.toRemoteCreated(t)
		seedObservedVerificationDriveRow(t, s.db, s.in, remote.ObjectID, remote.Version)
		req := ObservedRequest{OwnerID: s.in.OwnerID, IntentID: s.in.ID, Origin: *s.in.Origin,
			AccountID: s.in.TargetAccountID, DestinationID: s.in.DestinationID, Key: providerOperationKey(s.in)}
		pass := newPass(req, s.in.Origin.Length, sha256Hex([]byte("node fence pass")), 1)
		return func() error { _, _, err := s.journal.Record(context.Background(), s.lease, pass, remote); return err }
	}},
	{"RecordObservedVerification", true, func(t *testing.T, s *doorSetup) func() error {
		remote := s.toRemoteCreated(t)
		seedObservedVerificationDriveRow(t, s.db, s.in, remote.ObjectID, remote.Version)
		next, digest := journalObservedPass(t, s.journal, s.in, s.lease, remote, 1)
		s.lease = next
		rb := publicationverify.Result{AccountID: s.in.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
			Size: s.in.Origin.Length, SHA256: digest}
		return func() error {
			_, err := s.store.RecordObservedVerification(context.Background(), s.lease, rb)
			return err
		}
	}},
}

func newDoorSetup(t *testing.T, torrent bool) *doorSetup {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	fixture := stagedFixture()
	if torrent {
		fixture = torrentFixture("intent-node-fence-door")
	}
	ctx := context.Background()
	in, err := store.Create(ctx, fixture)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-node-fence", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	full, err := store.Get(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &doorSetup{db: db, store: store, journal: journal, in: full, lease: leaseFor(t, claimed)}
}

func observedRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM publication_observed_digests`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Every door that keeps an intent lease is refused once the claiming node
// instance was taken over, although the INTENT lease (owner, fencing token,
// revision, expiry) is still exactly the one the stale worker holds.
func TestPostgresLeasedDoorsRefuseAfterNodeTakeover(t *testing.T) {
	for _, door := range leasedDoors {
		t.Run(door.name, func(t *testing.T) {
			s := newDoorSetup(t, door.torrent)
			call := door.stage(t, s)
			takeOverNode(t, s.db, nodeLeaseOf(t, s.db, s.in.SourceNodeID))
			rev, token := intentRevision(t, s.store, s.in.ID)
			rows := observedRows(t, s.db)
			if err := call(); !isNodeLeaseLost(err) {
				t.Fatalf("%s after node takeover err=%v, want ErrLeaseLost wrapping nodelease.ErrLeaseLost", door.name, err)
			}
			if r, tok := intentRevision(t, s.store, s.in.ID); r != rev || tok != token {
				t.Fatalf("fenced door wrote: revision %d→%d token %d→%d", rev, r, token, tok)
			}
			if got := observedRows(t, s.db); got != rows {
				t.Fatalf("fenced door journaled: rows %d→%d", rows, got)
			}
		})
	}
}

// The same doors still work for the live node instance (the fence is not a
// blanket refusal).
func TestPostgresLeasedDoorsPassForTheLiveNode(t *testing.T) {
	for _, door := range leasedDoors {
		t.Run(door.name, func(t *testing.T) {
			s := newDoorSetup(t, door.torrent)
			if err := door.stage(t, s)(); err != nil {
				t.Fatalf("%s for the live node: %v", door.name, err)
			}
		})
	}
}

// Release only frees the intent lease, so a worker whose node was taken over
// may still give its intent back (it writes no lease, nothing to fence).
func TestPostgresIntentReleaseAfterNodeTakeoverStillFrees(t *testing.T) {
	s := newDoorSetup(t, false)
	takeOverNode(t, s.db, nodeLeaseOf(t, s.db, s.in.SourceNodeID))
	if err := s.store.Release(context.Background(), s.lease); err != nil {
		t.Fatalf("Release after node takeover: %v", err)
	}
	after, err := s.store.Get(context.Background(), s.in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Lease != nil {
		t.Fatalf("lease=%+v, want freed", after.Lease)
	}
}
