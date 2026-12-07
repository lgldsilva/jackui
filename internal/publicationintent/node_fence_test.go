package publicationintent

// Node ownership of publication intents (migration 0019): only a live
// instance of the intent's SOURCE node may claim it, the claim records that
// node lease (instance + epoch) on the row, and every write that keeps an
// intent lease is fenced by the database on that node lease still being live
// — a node takeover fences the old instance's commits even while its intent
// lease still looks valid.

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
)

func nodeStore(t *testing.T, db *sql.DB) *nodelease.Store {
	t.Helper()
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

// takeOverNode ends the current holder's lease and hands the node identity to
// a NEW instance (epoch+1), the way a restarted or duplicated process would.
func takeOverNode(t *testing.T, db *sql.DB, old nodelease.Lease) nodelease.Lease {
	t.Helper()
	nodes := nodeStore(t, db)
	if err := nodes.Release(context.Background(), old); err != nil {
		t.Fatalf("release old node lease: %v", err)
	}
	next, err := nodes.Acquire(context.Background(), old.NodeID, time.Minute)
	if err != nil {
		t.Fatalf("takeover: %v", err)
	}
	if next.Epoch != old.Epoch+1 || next.InstanceID == old.InstanceID {
		t.Fatalf("takeover lease=%+v after %+v, want a new instance at epoch+1", next, old)
	}
	return next
}

func intentRevision(t *testing.T, store *Store, id string) (int64, int64) {
	t.Helper()
	in, err := store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return in.Revision, in.FencingToken
}

func isNodeLeaseLost(err error) bool {
	return errors.Is(err, ErrLeaseLost) && errors.Is(err, nodelease.ErrLeaseLost)
}

func TestPostgresClaimRecordsTheSourceNodeLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	node := nodeLeaseOf(t, db, in.SourceNodeID)
	if _, err := store.Claim(ctx, in.ID, node, "worker-records-node", time.Minute); err != nil {
		t.Fatal(err)
	}
	var instance string
	var epoch int64
	if err := db.QueryRowContext(ctx, `SELECT lease_node_instance, lease_node_epoch FROM publication_intents WHERE id=$1`, in.ID).Scan(&instance, &epoch); err != nil {
		t.Fatal(err)
	}
	if instance != node.InstanceID || epoch != node.Epoch {
		t.Fatalf("recorded node lease=%s/%d, want %s/%d", instance, epoch, node.InstanceID, node.Epoch)
	}
}

func TestPostgresClaimRefusesAnotherNodesIntent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	rev, token := intentRevision(t, store, in.ID)
	other := nodeLeaseOf(t, db, "node-other")
	if _, err := store.Claim(ctx, in.ID, other, "worker-other-node", time.Minute); !errors.Is(err, ErrNodeMismatch) {
		t.Fatalf("Claim from another node err=%v, want ErrNodeMismatch", err)
	}
	after, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Lease != nil || after.Revision != rev || after.FencingToken != token {
		t.Fatalf("refused claim mutated the intent: %+v", after)
	}
}

func TestPostgresClaimRefusesMalformedNodeLeaseBeforeAnyWrite(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	good := nodeLeaseOf(t, db, in.SourceNodeID)
	rev, token := intentRevision(t, store, in.ID)
	for name, l := range map[string]nodelease.Lease{
		"zero":        {},
		"no instance": {NodeID: good.NodeID, Epoch: good.Epoch},
		"zero epoch":  {NodeID: good.NodeID, InstanceID: good.InstanceID},
		"bad node id": {NodeID: "Node Stager", InstanceID: good.InstanceID, Epoch: good.Epoch},
	} {
		if _, err := store.Claim(ctx, in.ID, l, "worker-malformed", time.Minute); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: Claim err=%v, want ErrInvalid", name, err)
		}
	}
	if r, tok := intentRevision(t, store, in.ID); r != rev || tok != token {
		t.Fatalf("malformed claims wrote: revision %d→%d token %d→%d", rev, r, token, tok)
	}
}

func TestPostgresClaimRefusesALostNodeLease(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(t *testing.T, db *sql.DB, l nodelease.Lease)
	}{
		{"released", func(t *testing.T, db *sql.DB, l nodelease.Lease) {
			if err := nodeStore(t, db).Release(context.Background(), l); err != nil {
				t.Fatal(err)
			}
		}},
		{"taken over", func(t *testing.T, db *sql.DB, l nodelease.Lease) { takeOverNode(t, db, l) }},
		{"forged instance", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := dbtest.NewIsolatedDB(t)
			store, err := NewPostgresStore(db)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			in, err := store.Create(ctx, stagedFixture())
			if err != nil {
				t.Fatal(err)
			}
			node := nodeLeaseOf(t, db, in.SourceNodeID)
			if tc.lose != nil {
				tc.lose(t, db, node)
			} else {
				node.InstanceID = "forged-instance-never-acquired"
			}
			rev, token := intentRevision(t, store, in.ID)
			if _, err := store.Claim(ctx, in.ID, node, "worker-lost-node", time.Minute); !isNodeLeaseLost(err) {
				t.Fatalf("Claim err=%v, want ErrLeaseLost wrapping nodelease.ErrLeaseLost", err)
			}
			if r, tok := intentRevision(t, store, in.ID); r != rev || tok != token {
				t.Fatalf("refused claim wrote: revision %d→%d token %d→%d", rev, r, token, tok)
			}
		})
	}
}

func TestExecutorRefusesAnotherNodesIntentWithoutIO(t *testing.T) {
	for _, tc := range []struct {
		name    string
		nodeFor func(t *testing.T, db *sql.DB) nodelease.Lease
		want    error
	}{
		{"another node", func(t *testing.T, db *sql.DB) nodelease.Lease { return nodeLeaseOf(t, db, "node-other") }, ErrNodeMismatch},
		{"no node", func(*testing.T, *sql.DB) nodelease.Lease { return nodelease.Lease{} }, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("executor refuses a foreign node")
			store, executor, provider, stager, _, created := executorFixture(t, content)
			executor.Node = tc.nodeFor(t, store.db)
			caps := &capsCounter{UploadProvider: provider}
			executor.Provider = caps
			rev, token := intentRevision(t, store, created.ID)
			if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-foreign-node"); !errors.Is(err, tc.want) {
				t.Fatalf("Execute err=%v, want %v", err, tc.want)
			}
			if r, tok := intentRevision(t, store, created.ID); r != rev || tok != token {
				t.Fatalf("refused execution wrote: revision %d→%d token %d→%d", rev, r, token, tok)
			}
			if caps.calls.Load() != 0 {
				t.Fatalf("refused execution asked the provider for capabilities %d time(s)", caps.calls.Load())
			}
			if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 0 || reads != 0 || stager.count() != 0 {
				t.Fatalf("refused execution did I/O: uploads=%d keyLookups=%d reads=%d stagerOpens=%d", uploads, keyLookups, reads, stager.count())
			}
		})
	}
}

// capsCounter counts Capabilities calls: the cheapest provider call, and the
// first one Execute makes, so zero proves the refusal came before any.
type capsCounter struct {
	UploadProvider
	calls atomic.Int64
}

func (c *capsCounter) Capabilities(ctx context.Context, account string) (Capabilities, error) {
	c.calls.Add(1)
	return c.UploadProvider.Capabilities(ctx, account)
}

// Authorization comes first: a principal the Authorizer denies gets
// Intent{} and ErrUnauthorized even from an executor on the wrong node,
// never the persisted intent behind a node error.
func TestExecutorDeniedPrincipalOnAnotherNodeGetsNothing(t *testing.T) {
	store, executor, provider, _, authz, created := executorFixture(t, []byte("denied principal, foreign node"))
	executor.Node = nodeLeaseOf(t, store.db, "node-other")
	authz.setDenied(true)
	got, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-denied-foreign")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Execute err=%v, want ErrUnauthorized", err)
	}
	if got.ID != "" || got.Remote != nil || got.Lease != nil {
		t.Fatalf("denied execution returned the intent: %+v", got)
	}
	if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 0 || reads != 0 {
		t.Fatalf("denied execution did provider I/O: uploads=%d keyLookups=%d reads=%d", uploads, keyLookups, reads)
	}
}
