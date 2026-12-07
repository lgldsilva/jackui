package publicationworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// memProvider is an in-memory provider honouring the UploadProvider
// contract: create deduplicated by key, exact-version reads. gate, when set,
// holds every Upload until it is closed or the call's context ends.
type memProvider struct {
	mu      sync.Mutex
	byKey   map[string]publicationintent.RemoteObject
	data    map[string][]byte
	uploads int
	gate    chan struct{}
	entered chan struct{}
}

func newMemProvider() *memProvider {
	return &memProvider{byKey: map[string]publicationintent.RemoteObject{}, data: map[string][]byte{}}
}

func (p *memProvider) Capabilities(context.Context, string) (publicationintent.Capabilities, error) {
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}

func (p *memProvider) LookupByIdempotencyKey(_ context.Context, account, dest, key string) (publicationintent.RemoteObject, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.byKey[account+"/"+dest+"/"+key]
	return r, ok, nil
}

func (p *memProvider) Upload(ctx context.Context, account, dest, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	p.mu.Lock()
	gate, entered := p.gate, p.entered
	p.entered = nil
	p.mu.Unlock()
	if entered != nil {
		close(entered)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return publicationintent.RemoteObject{}, ctx.Err()
		}
	}
	data, err := io.ReadAll(io.LimitReader(body, size))
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	k := account + "/" + dest + "/" + key
	if r, ok := p.byKey[k]; ok {
		return r, nil
	}
	p.uploads++
	r := publicationintent.RemoteObject{AccountID: account, ObjectID: fmt.Sprintf("obj-%d", p.uploads), Version: "v1"}
	p.byKey[k] = r
	p.data[r.ObjectID] = data
	return r, nil
}

func (p *memProvider) Lookup(_ context.Context, account, object string) (publicationverify.Metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.data[object]
	if !ok {
		return publicationverify.Metadata{}, publicationverify.ErrIdentityMismatch
	}
	return publicationverify.Metadata{AccountID: account, ObjectID: object, Version: "v1", Size: int64(len(d))}, nil
}

func (p *memProvider) OpenVersion(_ context.Context, _, object, version string) (io.ReadCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.data[object]
	if !ok || version != "v1" {
		return nil, publicationverify.ErrVersionMismatch
	}
	return io.NopCloser(bytes.NewReader(d)), nil
}

func (p *memProvider) count() int { p.mu.Lock(); defer p.mu.Unlock(); return p.uploads }

// fileStager serves the staged path of an intent of its node as is.
type fileStager struct{ node string }

func (s fileStager) Open(_ context.Context, node, path, _, _ string) (io.ReadCloser, error) {
	if node != s.node {
		return nil, publicationintent.ErrSourceMismatch
	}
	return os.Open(path)
}

type allowAll struct{}

func (allowAll) Authorize(context.Context, publicationintent.Authorization) error { return nil }

type chain struct {
	db       *sql.DB
	authz    publicationintent.Authorizer
	nodes    *nodelease.Store
	intents  *publicationintent.Store
	provider *memProvider
	dir      string
}

func newChain(t *testing.T) *chain {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	intents, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	return &chain{db: db, authz: allowAll{}, nodes: nodes, intents: intents, provider: newMemProvider(), dir: t.TempDir()}
}

// stage writes a source file and creates its intent.
func (c *chain) stage(t *testing.T, id, node string, owner int64) {
	t.Helper()
	content := []byte("integration content of " + id)
	path := filepath.Join(c.dir, id+".bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	_, err := c.intents.Create(context.Background(), publicationintent.Intent{
		ID: id, IdempotencyKey: "key-" + id, OwnerID: owner, SourceNodeID: node, SourcePath: path,
		AssetID: "asset-" + id, AssetVersion: "v-" + id, DestinationID: "dest-int", TargetAccountID: "account-int",
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (c *chain) config(node nodelease.Lease) Config {
	exec := &publicationintent.Executor{Store: c.intents, Provider: c.provider, Stager: fileStager{node: node.NodeID},
		Authorizer: c.authz, LeaseTTL: 2 * time.Second, Node: node, SnapshotDir: c.dir}
	return Config{Node: node, NodeTTL: 3 * time.Second, Leases: c.nodes, Intents: c.intents, Executor: exec,
		WorkerID: "worker-int", Poll: 20 * time.Millisecond, RetryBase: 50 * time.Millisecond, RetryMax: 200 * time.Millisecond}
}

func (c *chain) state(t *testing.T, id string) publicationintent.State {
	t.Helper()
	in, err := c.intents.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return in.State
}

// start runs the worker in the background; the returned func cancels it and
// returns Run's error.
func start(cfg Config) (wait func() error, done <-chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- Run(ctx, cfg) }()
	return func() error { cancel(); return <-ch }, ch
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not reached within 15s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The worker, over the real node lease and intent stores and the real
// Executor, publishes and verifies every intent of its node exactly once —
// and nothing of another node's.
func TestRunPublishesTheNodesIntentsOverTheRealStores(t *testing.T) {
	c := newChain(t)
	lease, err := c.nodes.Acquire(context.Background(), "node-int", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"int-1", "int-2", "int-3"} {
		c.stage(t, id, "node-int", 5)
	}
	c.stage(t, "int-other", "node-other", 5)

	stop, _ := start(c.config(lease))
	eventually(t, "all three verified", func() bool {
		for _, id := range []string{"int-1", "int-2", "int-3"} {
			if c.state(t, id) != publicationintent.RemoteVerified {
				return false
			}
		}
		return true
	})
	if err := stop(); err != nil {
		t.Fatalf("Run after cancel err=%v, want nil", err)
	}
	if n := c.provider.count(); n != 3 {
		t.Fatalf("uploads=%d, want exactly 3", n)
	}
	if st := c.state(t, "int-other"); st != publicationintent.Staged {
		t.Fatalf("another node's intent is %s, want untouched (Staged)", st)
	}
	// The worker never releases the node lease: its caller owns it.
	if _, err := c.nodes.Renew(context.Background(), lease, 3*time.Second); err != nil {
		t.Fatalf("the node lease was not left live: %v", err)
	}
}

// A takeover of the node mid-upload stops the worker with ErrNodeLost and
// leaves the intent unfinished; the new holder's worker then finishes it.
// The old worker's upload ends on its cancelled context without reading the
// body, so this does not exercise the database fencing of a stale commit
// (publicationintent's node fence tests do) nor the key dedupe.
func TestATakeoverMidUploadStopsTheWorkerAndTheNewHolderFinishes(t *testing.T) {
	c := newChain(t)
	ctx := context.Background()
	old, err := c.nodes.Acquire(ctx, "node-int", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.stage(t, "int-takeover", "node-int", 7)
	c.provider.gate, c.provider.entered = make(chan struct{}), make(chan struct{})
	entered := c.provider.entered

	_, done := start(c.config(old))
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the worker stopped before uploading: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no upload started within 10s")
	}
	if err := c.nodes.Release(ctx, old); err != nil {
		t.Fatal(err)
	}
	next, err := c.nodes.Acquire(ctx, "node-int", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrNodeLost) {
			t.Fatalf("old worker err=%v, want ErrNodeLost", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the old worker did not stop after the takeover")
	}
	if st := c.state(t, "int-takeover"); st == publicationintent.RemoteVerified {
		t.Fatal("the fenced worker finished the intent")
	}

	c.provider.mu.Lock()
	close(c.provider.gate)
	c.provider.gate = nil
	c.provider.mu.Unlock()
	stop, _ := start(c.config(next))
	eventually(t, "new holder verifies", func() bool { return c.state(t, "int-takeover") == publicationintent.RemoteVerified })
	if err := stop(); err != nil {
		t.Fatalf("new worker err=%v", err)
	}
	if n := c.provider.count(); n != 1 {
		t.Fatalf("uploads=%d, want exactly 1", n)
	}
}

// With the production SQLAuthorizer (no cache): an owner without a grant
// publishes nothing, a granted owner publishes, and revoking the grant
// while the upload waits keeps any object from being created.
func TestRunHonoursTheSQLAuthorizer(t *testing.T) {
	c := newChain(t)
	ctx := context.Background()
	authz, err := publicationdrive.NewSQLAuthorizer(c.db, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.authz = authz
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := c.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id) VALUES ('account-int', 'dest-int', 'folder-int')`)
	var granted, stranger int64
	for name, id := range map[string]*int64{"granted": &granted, "stranger": &stranger} {
		if err := c.db.QueryRowContext(ctx, `INSERT INTO users (username, password_hash, role, status) VALUES ($1, 'x', 'user', 'active') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1, 'account-int', 'dest-int')`, granted)
	lease, err := c.nodes.Acquire(ctx, "node-int", 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.stage(t, "int-granted", "node-int", granted)
	c.stage(t, "int-stranger", "node-int", stranger)
	c.stage(t, "int-revoked", "node-int", granted)

	// Hold every upload until the grant of int-revoked's owner is gone.
	c.provider.gate, c.provider.entered = make(chan struct{}), make(chan struct{})
	entered := c.provider.entered
	stop, done := start(c.config(lease))
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the worker stopped before uploading: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no upload started within 10s")
	}
	exec(`DELETE FROM publication_drive_grants WHERE user_id = $1`, granted)
	c.provider.mu.Lock()
	close(c.provider.gate)
	c.provider.gate = nil
	c.provider.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	if n := c.provider.count(); n != 0 {
		t.Fatalf("uploads=%d after the revocation, want none", n)
	}
	exec(`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1, 'account-int', 'dest-int')`, granted)
	eventually(t, "granted intents verified", func() bool {
		return c.state(t, "int-granted") == publicationintent.RemoteVerified && c.state(t, "int-revoked") == publicationintent.RemoteVerified
	})
	if err := stop(); err != nil {
		t.Fatalf("Run err=%v", err)
	}
	if st := c.state(t, "int-stranger"); st == publicationintent.RemoteVerified {
		t.Fatal("an owner without a grant published")
	}
	if n := c.provider.count(); n != 2 {
		t.Fatalf("uploads=%d, want the two granted intents only", n)
	}
}
