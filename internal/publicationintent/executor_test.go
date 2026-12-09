package publicationintent

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

var errSimulatedLostResponse = errors.New("simulated lost create response")

type fixturePublisher struct {
	mu               sync.Mutex
	caps             Capabilities
	byKey            map[string]RemoteObject
	byObject         map[string]fixtureRemote
	uploadCalls      int
	keyLookups       int
	readCalls        int
	loseNextResponse bool
	// accountMismatch makes Upload fail before reading the body with the
	// terminal account classification (the Drive adapter's checkAccount).
	accountMismatch bool
	afterUpload     func()
	// beforeRead runs after the provider accepted the call but before it reads
	// the body; it models a mutation of the staging file during the upload.
	beforeRead func()
	// restartFirstUpload makes the first Upload consume a few body bytes and
	// then fail with a RestartRequired error (an expired resumable session).
	restartFirstUpload bool
	restarts           int
	// uploadGate, when non-nil, blocks Upload until closed or ctx is done; it
	// models a slow provider so lease renewal runs during the operation.
	// gateHoldsUntilClosed makes it IGNORE ctx.Done(): only close(gate)
	// releases the upload (determinism seam for the lease-expiry test — a
	// lost lease must not abort the upload, it must only poison the commits
	// after it).
	uploadGate           chan struct{}
	gateHoldsUntilClosed bool
	// uploadStarted is closed when Upload enters the gate.
	uploadStarted chan struct{}
	// expireAlways makes every Upload fail with RestartRequired after a partial read.
	expireAlways bool
	// reconcileNext makes the next Upload answer like a Drive adapter whose
	// status probe found the session complete: the object is stored under
	// reconcileVersion and returned WITHOUT reading the body (see armReconciled).
	reconcileNext    bool
	reconcileSilent  bool
	reconcileData    []byte
	reconcileVersion string
	// reconcileErr, when non-nil, replaces the fixture's own reconciliation
	// error for the armed Upload: a test composes it with errors.Join to prove
	// the executor's precedence between the marker and a refusal/cancel.
	reconcileErr error
	// afterReconcile runs under no lock right before Upload returns the
	// reconciled result: a barrier for revoking authorization between the
	// provider's answer and the executor's commit.
	afterReconcile func()
	// afterLookup runs under no lock after the idempotency lookup decided,
	// before it answers: a barrier for revoking authorization during the
	// lookup. lookupMissOnce makes the next lookup answer "not found" once
	// (a transient 404 on the provider), so the upload path runs.
	afterLookup    func()
	lookupMissOnce bool
}
type fixtureRemote struct {
	metadata publicationverify.Metadata
	data     []byte
}

// restartableError is what a provider returns when its session expired after
// consuming body bytes (the Drive adapter's sessionExpiredError).
type restartableError struct{}

func (*restartableError) Error() string {
	return "fixture resumable session expired after partial read"
}
func (*restartableError) RestartFromSource() bool { return true }

func newFixturePublisher() *fixturePublisher {
	return &fixturePublisher{caps: Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, byKey: map[string]RemoteObject{}, byObject: map[string]fixtureRemote{}}
}
func providerKey(account, destination, key string) string {
	return account + "\x00" + destination + "\x00" + key
}
func (p *fixturePublisher) Capabilities(_ context.Context, account string) (Capabilities, error) {
	if account == "" {
		return Capabilities{}, ErrProviderCapability
	}
	return p.caps, nil
}
func (p *fixturePublisher) LookupByIdempotencyKey(_ context.Context, account, destination, key string) (RemoteObject, bool, error) {
	p.mu.Lock()
	p.keyLookups++
	remote, ok := p.byKey[providerKey(account, destination, key)]
	miss := p.lookupMissOnce
	p.lookupMissOnce = false
	hook := p.afterLookup
	p.afterLookup = nil
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	if miss {
		return RemoteObject{}, false, nil
	}
	return remote, ok, nil
}
func (p *fixturePublisher) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (RemoteObject, error) {
	p.mu.Lock()
	started, gate := p.uploadStarted, p.uploadGate
	holdsUntilClosed := p.gateHoldsUntilClosed
	p.uploadStarted = nil
	p.mu.Unlock()
	if started != nil {
		close(started)
	}
	if gate != nil {
		if holdsUntilClosed {
			// Determinism seam (lease-expiry test): ONLY close(gate) releases
			// the upload. A renewal tick that lands between the expiry UPDATE
			// and the close would otherwise cancel the context and abort the
			// upload, and the test would take the cancellation path instead of
			// the one it exists to pin (upload COMPLETES, commit rejected by
			// the expired lease).
			<-p.uploadGate
		} else {
			select {
			case <-p.uploadGate:
			case <-ctx.Done():
				return RemoteObject{}, ctx.Err()
			}
		}
	}
	p.mu.Lock()
	if p.accountMismatch {
		p.mu.Unlock()
		return RemoteObject{}, fmt.Errorf("%w: fixture authenticated account mismatch", ErrAccountMismatch)
	}
	if p.restartFirstUpload || p.expireAlways {
		p.restartFirstUpload = false
		p.restarts++
		var head [4]byte
		_, _ = io.ReadFull(io.LimitReader(body, 4), head[:])
		p.mu.Unlock()
		return RemoteObject{}, &restartableError{}
	}
	if p.beforeRead != nil {
		hook := p.beforeRead
		p.mu.Unlock()
		hook()
		p.mu.Lock()
	}
	if p.reconcileNext {
		p.reconcileNext = false
		hook := p.afterReconcile
		p.afterReconcile = nil
		override := p.reconcileErr
		p.reconcileErr = nil
		p.mu.Unlock()
		if hook != nil {
			hook()
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		k := providerKey(account, destination, key)
		objectID := fmt.Sprintf("fixture-object-reconciled-%d", len(p.byObject)+1)
		remote := RemoteObject{AccountID: account, ObjectID: objectID, Version: p.reconcileVersion}
		p.byKey[k] = remote
		p.byObject[account+"\x00"+objectID] = fixtureRemote{metadata: publicationverify.Metadata{AccountID: account, ObjectID: objectID, Version: p.reconcileVersion, Size: size}, data: append([]byte(nil), p.reconcileData...)}
		if override != nil {
			return remote, override
		}
		if p.reconcileSilent {
			return remote, nil
		}
		return remote, fmt.Errorf("%w: fixture session already complete", ErrCompletionReconciled)
	}
	defer p.mu.Unlock()
	k := providerKey(account, destination, key)
	if remote, ok := p.byKey[k]; ok {
		return remote, nil
	}
	p.uploadCalls++
	// Same contract as the Drive adapter: never consume more than `size`
	// bytes (io.LimitReader); the executor proves EOF of the staged source.
	data, err := io.ReadAll(io.LimitReader(body, size))
	if err != nil {
		return RemoteObject{}, err
	}
	if int64(len(data)) != size {
		return RemoteObject{}, fmt.Errorf("fixture upload size got %d want %d", len(data), size)
	}
	objectID := fmt.Sprintf("fixture-object-%d", p.uploadCalls)
	version := fmt.Sprintf("generation-%d", p.uploadCalls)
	remote := RemoteObject{AccountID: account, ObjectID: objectID, Version: version}
	p.byKey[k] = remote
	p.byObject[account+"\x00"+objectID] = fixtureRemote{metadata: publicationverify.Metadata{AccountID: account, ObjectID: objectID, Version: version, Size: size}, data: append([]byte(nil), data...)}
	if p.afterUpload != nil {
		p.afterUpload()
	}
	if p.loseNextResponse {
		p.loseNextResponse = false
		// Like the real adapter, the create SUCCEEDED and its revision was
		// journaled; only the acknowledgement to the caller was lost. The
		// remote travels with the error; no manifest-path caller uses it.
		return remote, errSimulatedLostResponse
	}
	return remote, nil
}
func (p *fixturePublisher) Lookup(_ context.Context, account, object string) (publicationverify.Metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.readCalls++
	remote, ok := p.byObject[account+"\x00"+object]
	if !ok {
		return publicationverify.Metadata{}, publicationverify.ErrIdentityMismatch
	}
	return remote.metadata, nil
}
func (p *fixturePublisher) OpenVersion(_ context.Context, account, object, version string) (io.ReadCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	remote, ok := p.byObject[account+"\x00"+object]
	if !ok {
		return nil, publicationverify.ErrIdentityMismatch
	}
	if remote.metadata.Version != version {
		return nil, publicationverify.ErrVersionMismatch
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), remote.data...))), nil
}
func (p *fixturePublisher) counts() (uploads, keyLookups, reads int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uploadCalls, p.keyLookups, p.readCalls
}

type fixtureStager struct {
	path  string
	mu    sync.Mutex
	opens int
	// reader overrides how the staged file is opened (e.g. chunked reads).
	reader func(string) (io.ReadCloser, error)
}

func (s *fixtureStager) Open(_ context.Context, node, path, asset, version string) (io.ReadCloser, error) {
	if node != "node-stager" || path != s.path || asset != "asset-logical-1" || version != "local-version-1" {
		return nil, ErrSourceMismatch
	}
	s.mu.Lock()
	s.opens++
	reader := s.reader
	s.mu.Unlock()
	if reader != nil {
		return reader(s.path)
	}
	return os.Open(s.path)
}
func (s *fixtureStager) count() int { s.mu.Lock(); defer s.mu.Unlock(); return s.opens }

type fixtureAuthorizer struct {
	mu     sync.Mutex
	denied bool
	calls  int
}

func (a *fixtureAuthorizer) Authorize(_ context.Context, bind Authorization) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if bind.PrincipalID != 0 || bind.DestinationID != "drive-library-fixture" || bind.AccountID != "provider-account" || a.denied {
		return ErrUnauthorized
	}
	return nil
}
func (a *fixtureAuthorizer) setDenied(v bool) { a.mu.Lock(); a.denied = v; a.mu.Unlock() }

func executorFixture(t *testing.T, content []byte) (*Store, *Executor, *fixturePublisher, *fixtureStager, *fixtureAuthorizer, Intent) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	in := stagedFixture()
	in.SourcePath = path
	in.ContentSize = int64(len(content))
	in.ContentDigest = sha256Hex(content)
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	provider := newFixturePublisher()
	stager := &fixtureStager{path: path}
	authz := &fixtureAuthorizer{}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: stager, Authorizer: authz, LeaseTTL: time.Minute}
	return store, executor, provider, stager, authz, created
}
func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func TestProviderOperationKeyIsDistinctAcrossOwnersWithSameClientKey(t *testing.T) {
	first := Intent{ID: "server-intent-1", OwnerID: 10, IdempotencyKey: "client-key"}
	second := Intent{ID: "server-intent-2", OwnerID: 11, IdempotencyKey: "client-key"}
	if providerOperationKey(first) == providerOperationKey(second) {
		t.Fatal("provider operation identity reused across independent owners")
	}
}

func TestCaptureSnapshotValidatesSourceBeforeAnyUse(t *testing.T) {
	dir := t.TempDir()
	content := []byte("immutable snapshot fixture")
	for _, tc := range []struct {
		name    string
		source  []byte
		digest  string
		wantErr error
	}{
		{"exact", content, sha256Hex(content), nil},
		{"oversize by one byte", append(append([]byte(nil), content...), '!'), sha256Hex(content), ErrSourceMismatch},
		{"short", content[:3], sha256Hex(content), ErrSourceMismatch},
		{"same size different bytes", []byte("mmutable snapshot fixtureX"), sha256Hex(content), ErrSourceMismatch},
		{"same size different digest", content, sha256Hex([]byte("other")), ErrSourceMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, err := captureSnapshot(dir, bytes.NewReader(tc.source), int64(len(content)), tc.digest)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err=%v want %v", err, tc.wantErr)
				}
				if snapshot != nil {
					t.Fatal("mismatch returned a snapshot")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				r, err := snapshot.reader()
				if err != nil {
					t.Fatal(err)
				}
				got, _ := io.ReadAll(r)
				if !bytes.Equal(got, content) {
					t.Fatalf("snapshot bytes=%q", got)
				}
				// Re-reading from byte zero yields the same bytes (restart path).
				r, _ = snapshot.reader()
				again, _ := io.ReadAll(r)
				if !bytes.Equal(again, content) {
					t.Fatalf("second read bytes=%q", again)
				}
				info, err := os.Stat(snapshot.file.Name())
				if err != nil || info.Mode().Perm() != 0o600 {
					t.Fatalf("snapshot mode=%v err=%v", info.Mode().Perm(), err)
				}
				snapshot.close()
			}
			left, _ := os.ReadDir(dir)
			if len(left) != 0 {
				t.Fatalf("snapshot files leaked: %d", len(left))
			}
		})
	}
	// A denied read is not a proven mismatch: the authorization error is
	// returned as is so the intent stays resumable.
	denied := &deniedReader{}
	if _, err := captureSnapshot(dir, denied, int64(len(content)), sha256Hex(content)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("authorization denial err=%v", err)
	}
}

type deniedReader struct{}

func (*deniedReader) Read([]byte) (int, error) {
	return 0, fmt.Errorf("%w: fixture denial", ErrUnauthorized)
}

func TestExecutorVerifiesThroughPublicationVerifierAndLeavesStaging(t *testing.T) {
	content := []byte("safe disposable publication fixture")
	store, executor, provider, stager, _, created := executorFixture(t, content)
	got, err := executor.Execute(context.Background(), 0, created.ID, "executor-worker")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteVerified || got.Verification == nil || got.Remote == nil {
		t.Fatalf("result=%+v", got)
	}
	uploads, keyLookups, reads := provider.counts()
	if uploads != 1 || keyLookups != 1 || reads != 2 {
		t.Fatalf("provider calls upload=%d idem_lookup=%d verifier_lookup=%d", uploads, keyLookups, reads)
	}
	if stager.count() != 1 {
		t.Fatalf("stager opened %d times", stager.count())
	}
	if data, err := os.ReadFile(created.SourcePath); err != nil || !bytes.Equal(data, content) {
		t.Fatalf("staged source changed: data=%q err=%v", data, err)
	}
	persisted, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != RemoteVerified || persisted.Verification.Method != EvidenceExactVersionFullRead {
		t.Fatalf("persisted=%+v", persisted)
	}
	if persisted.Lease != nil {
		t.Fatalf("completed intent kept its lease until TTL expiry: %+v", persisted.Lease)
	}
}

func TestExecutorRecoversLostCreateResponseUsingIdempotencyKey(t *testing.T) {
	_, executor, provider, stager, _, created := executorFixture(t, []byte("lost response fixture"))
	provider.loseNextResponse = true
	first, err := executor.Execute(context.Background(), 0, created.ID, "worker-first")
	if !errors.Is(err, errSimulatedLostResponse) {
		t.Fatalf("first execute err=%v", err)
	}
	if first.State != Publishing {
		t.Fatalf("uncertain operation should remain resumable, state=%s", first.State)
	}
	if _, err := os.Stat(created.SourcePath); err != nil {
		t.Fatalf("staging lost after uncertain response: %v", err)
	}
	second, err := executor.Execute(context.Background(), 0, created.ID, "worker-recovery")
	if err != nil {
		t.Fatal(err)
	}
	if second.State != RemoteVerified {
		t.Fatalf("recovered state=%s", second.State)
	}
	uploads, lookups, _ := provider.counts()
	if uploads != 1 || lookups != 2 {
		t.Fatalf("recovery duplicated upload or skipped lookup: uploads=%d keyLookups=%d", uploads, lookups)
	}
	if stager.count() != 1 {
		t.Fatalf("recovery reopened staged source %d times", stager.count())
	}
}

// #350: an intent whose destination account differs from the provider's
// authenticated account can never succeed as-is — the executor must fail it
// terminally (worker stops backing off), not leave it publishing forever.
func TestExecutorFailsTerminallyOnAccountMismatch(t *testing.T) {
	store, executor, provider, _, _, created := executorFixture(t, []byte("account mismatch fixture"))
	provider.accountMismatch = true
	got, err := executor.Execute(context.Background(), 0, created.ID, "executor-worker")
	if !errors.Is(err, ErrAccountMismatch) {
		t.Fatalf("err=%v, want ErrAccountMismatch", err)
	}
	if got.State != Failed {
		t.Fatalf("result state=%s, want Failed (terminal)", got.State)
	}
	persisted, getErr := store.Get(context.Background(), created.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if persisted.State != Failed || persisted.Failure != accountMismatchReason {
		t.Fatalf("persisted state=%s failure=%q, want failed/%q", persisted.State, persisted.Failure, accountMismatchReason)
	}
}

func TestExecutorRechecksPrincipalAndLeavesPublishingOnRevocation(t *testing.T) {
	store, executor, provider, _, authz, created := executorFixture(t, []byte("authorization revocation fixture"))
	denied, denyErr := executor.Execute(context.Background(), 999, created.ID, "wrong-principal")
	if !errors.Is(denyErr, ErrUnauthorized) {
		t.Fatalf("wrong principal err=%v", denyErr)
	}
	if denied != (Intent{}) {
		t.Fatalf("unauthorized caller received intent fields: %+v", denied)
	}
	if uploads, _, _ := provider.counts(); uploads != 0 {
		t.Fatalf("unauthorized principal caused %d uploads", uploads)
	}
	// An owner whose access was already revoked receives nothing either; the
	// intent stays staged and untouched.
	authz.setDenied(true)
	preDenied, preErr := executor.Execute(context.Background(), 0, created.ID, "revoked-before-start")
	if !errors.Is(preErr, ErrUnauthorized) || preDenied != (Intent{}) {
		t.Fatalf("revoked owner got=%+v err=%v", preDenied, preErr)
	}
	if staged, _ := store.Get(context.Background(), created.ID); staged.State != Staged || staged.Lease != nil || staged.FencingToken != 0 {
		t.Fatalf("revoked-before-start changed the journal: %+v", staged)
	}
	authz.setDenied(false)
	provider.afterUpload = func() { authz.setDenied(true) }
	got, err := executor.Execute(context.Background(), 0, created.ID, "authorized-at-start")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked principal err=%v", err)
	}
	if got != (Intent{}) {
		t.Fatalf("revoked owner received the intent record: %+v", got)
	}
	persisted, readErr := store.Get(context.Background(), created.ID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	// The upload completed on the provider, but the principal was revoked
	// before the RemoteCreated commit: that commit is itself re-checked, so
	// nothing is recorded and the lease is released. The object stays
	// recoverable through the idempotency key on the next authorized attempt.
	if persisted.State != Publishing || persisted.Remote != nil || persisted.Verification != nil || persisted.Lease != nil || persisted.Failure != "" {
		t.Fatalf("revoked operation advanced state or kept its lease: %+v", persisted)
	}
	if _, err := os.Stat(created.SourcePath); err != nil {
		t.Fatalf("staging removed after revocation: %v", err)
	}
	// Revoked permission is checked again on recovery. Restoring it permits only
	// verification of the existing idempotent remote object; no second upload.
	authz.setDenied(false)
	recovered, err := executor.Execute(context.Background(), 0, created.ID, "authorized-recovery")
	if err != nil {
		t.Fatal(err)
	}
	if recovered.State != RemoteVerified {
		t.Fatalf("recovered=%s", recovered.State)
	}
	uploads, _, _ := provider.counts()
	if uploads != 1 {
		t.Fatalf("recovery uploaded %d times", uploads)
	}
}

func TestExecutorFailsClosedOnChangedStagingAndUnsupportedCapabilities(t *testing.T) {
	store, executor, provider, _, _, created := executorFixture(t, []byte("changed staged bytes"))
	// Replace the fixture only before execution to model violation of the
	// immutable local asset-version promise.
	if err := os.WriteFile(created.SourcePath, []byte("different staged bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshotDir := t.TempDir()
	executor.SnapshotDir = snapshotDir
	failed, err := executor.Execute(context.Background(), 0, created.ID, "source-mutated-worker")
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("changed source err=%v", err)
	}
	if failed.State != Failed || failed.Remote != nil {
		t.Fatalf("source mismatch must fail terminally without any remote identity: %+v", failed)
	}
	if failed.Lease != nil {
		t.Fatalf("failed intent kept its lease until TTL expiry: %+v", failed.Lease)
	}
	// The manifest is validated on an immutable snapshot BEFORE the upload:
	// altered or confidential bytes never reach the provider.
	if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 1 || reads != 0 {
		t.Fatalf("mismatch reached the provider: uploads=%d keyLookups=%d reads=%d", uploads, keyLookups, reads)
	}
	if left, _ := os.ReadDir(snapshotDir); len(left) != 0 {
		t.Fatalf("snapshot leaked after mismatch: %d files", len(left))
	}
	if _, err := os.Stat(created.SourcePath); err != nil {
		t.Fatalf("source mismatch deleted source: %v", err)
	}

	// Separate unsupported-provider case: no remote side effect may start when
	// the required cross-retry idempotency guarantee is absent.
	_, blockedExecutor, blockedProvider, blockedStager, _, blockedIntent := executorFixture(t, []byte("unsupported provider fixture"))
	blockedProvider.caps.IdempotentCreateByKey = false
	blocked, err := blockedExecutor.Execute(context.Background(), 0, blockedIntent.ID, "unsupported-worker")
	if !errors.Is(err, ErrProviderCapability) {
		t.Fatalf("unsupported create semantics err=%v", err)
	}
	if uploads, _, _ := blockedProvider.counts(); uploads != 0 || blockedStager.count() != 0 {
		t.Fatalf("unsupported provider touched stage/upload: uploads=%d opens=%d", uploads, blockedStager.count())
	}
	if blocked.State != Staged {
		t.Fatalf("unsupported capability changed intent state=%s", blocked.State)
	}
	if _, err := store.Get(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
}

// A provider call that outlives the lease TTL must keep running: the
// heartbeat renews the lease (CAS on revision) and every later commit must use
// the renewed revision, or the intent would be lost as ErrLeaseLost.
func TestExecutorRenewsLeaseDuringSlowUploadAndReleasesIt(t *testing.T) {
	content := []byte("slow upload fixture")
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	in := stagedFixture()
	in.SourcePath = path
	in.ContentSize = int64(len(content))
	in.ContentDigest = sha256Hex(content)
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	provider := newFixturePublisher()
	provider.uploadGate = make(chan struct{})
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{path: path}, Authorizer: &fixtureAuthorizer{}, LeaseTTL: 2 * time.Second}

	type outcome struct {
		in  Intent
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		got, err := executor.Execute(context.Background(), 0, created.ID, "slow-worker")
		done <- outcome{in: got, err: err}
	}()

	// revision: create=1, claim=2, initial keeper renew=3, start_publishing=4;
	// >=6 means at least two ticker renewals committed while the upload ran.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	renewed := int64(0)
	for renewed < 6 {
		deadline, stop := context.WithTimeout(ctx, 15*time.Second)
		if err := db.QueryRowContext(deadline, `SELECT revision FROM publication_intents WHERE id=$1`, created.ID).Scan(&renewed); err != nil {
			stop()
			t.Fatalf("read revision: %v", err)
		}
		stop()
		if renewed >= 6 {
			break
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			close(provider.uploadGate)
			t.Fatalf("lease was not renewed while the upload was blocked: revision=%d", renewed)
		}
	}
	close(provider.uploadGate)

	var out outcome
	select {
	case out = <-done:
	case <-ctx.Done():
		t.Fatal("Execute did not finish after the upload was released")
	}
	if out.err != nil {
		t.Fatalf("slow upload err=%v", out.err)
	}
	if out.in.State != RemoteVerified || out.in.Lease != nil {
		t.Fatalf("slow upload must verify and release the renewed lease: %+v", out.in)
	}
	if out.in.Revision < renewed+2 {
		t.Fatalf("remote identity and verification were not committed after renewal: revision=%d renewed=%d", out.in.Revision, renewed)
	}
	persisted, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != RemoteVerified || persisted.Lease != nil || persisted.FencingToken != 1 {
		t.Fatalf("persisted=%+v", persisted)
	}
}

func TestExecutorConcurrentCallsDoNotDuplicateUpload(t *testing.T) {
	store, executor, provider, _, _, created := executorFixture(t, []byte("concurrent fixture"))
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, worker := range []string{"parallel-worker-1", "parallel-worker-2"} {
		wg.Add(1)
		go func(worker string) {
			defer wg.Done()
			<-start
			_, err := executor.Execute(context.Background(), 0, created.ID, worker)
			errs <- err
		}(worker)
	}
	close(start)
	wg.Wait()
	close(errs)
	// The slower worker either loses the Claim race (ErrLeaseUnavailable) or, if
	// the winner already finished and released, observes remote_verified and
	// returns it idempotently. Either way exactly one upload may happen.
	completed, unavailable := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			completed++
		case errors.Is(err, ErrLeaseUnavailable):
			unavailable++
		default:
			t.Fatalf("concurrent execute err=%v", err)
		}
	}
	if completed < 1 || completed+unavailable != 2 {
		t.Fatalf("completed=%d unavailable=%d", completed, unavailable)
	}
	if uploads, _, _ := provider.counts(); uploads != 1 {
		t.Fatalf("concurrent calls caused %d uploads", uploads)
	}
	final, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.State != RemoteVerified || final.Lease != nil || final.FencingToken != 1 {
		t.Fatalf("concurrent calls must verify exactly once: %+v", final)
	}
}

// Bytes sent to the provider come from the validated immutable snapshot, never
// from the staging file: a mutation of staging after the snapshot is taken
// cannot change what is uploaded, and the mutation is only detected locally
// (mismatch -> zero uploads) when it precedes the snapshot.
func TestExecutorUploadsOnlyValidatedSnapshotBytes(t *testing.T) {
	content := []byte("snapshot-only upload fixture")
	_, executor, provider, stager, _, created := executorFixture(t, content)
	snapshotDir := t.TempDir()
	executor.SnapshotDir = snapshotDir
	mutated := []byte("MUTATED-staging-bytes-fixture-xx")
	// The provider rewrites staging right before it starts reading the body.
	provider.beforeRead = func() {
		if err := os.WriteFile(created.SourcePath, mutated, 0600); err != nil {
			t.Error(err)
		}
	}
	got, err := executor.Execute(context.Background(), 0, created.ID, "snapshot-worker")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteVerified {
		t.Fatalf("state=%s", got.State)
	}
	provider.mu.Lock()
	remote := provider.byObject[got.Remote.AccountID+"\x00"+got.Remote.ObjectID]
	provider.mu.Unlock()
	if !bytes.Equal(remote.data, content) {
		t.Fatalf("provider received %q, want the validated snapshot %q", remote.data, content)
	}
	if stager.count() != 1 {
		t.Fatalf("stager opened %d times", stager.count())
	}
	if left, _ := os.ReadDir(snapshotDir); len(left) != 0 {
		t.Fatalf("snapshot leaked after success: %d files", len(left))
	}
	// Staging itself is never modified by the executor (the fixture mutated it).
	if data, _ := os.ReadFile(created.SourcePath); !bytes.Equal(data, mutated) {
		t.Fatalf("executor touched staging: %q", data)
	}
}

// A provider session that expires after consuming body bytes must lead to one
// restart from byte zero of the same snapshot, never to a re-read of the
// partially consumed body.
func TestExecutorRestartsOnceFromSourceWhenProviderSessionExpires(t *testing.T) {
	content := []byte("restart from byte zero fixture")
	_, executor, provider, stager, _, created := executorFixture(t, content)
	provider.restartFirstUpload = true
	got, err := executor.Execute(context.Background(), 0, created.ID, "restart-worker")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteVerified {
		t.Fatalf("state=%s", got.State)
	}
	provider.mu.Lock()
	remote := provider.byObject[got.Remote.AccountID+"\x00"+got.Remote.ObjectID]
	uploads, restarts := provider.uploadCalls, provider.restarts
	provider.mu.Unlock()
	if uploads != 1 || restarts != 1 {
		t.Fatalf("uploads=%d restarts=%d", uploads, restarts)
	}
	if !bytes.Equal(remote.data, content) {
		t.Fatalf("restarted upload sent %q", remote.data)
	}
	if stager.count() != 1 {
		t.Fatalf("restart reopened staging %d times instead of reusing the snapshot", stager.count())
	}
}

// A provider that keeps expiring is not retried forever: one restart, then the
// error surfaces and the intent stays resumable (publishing) without a remote.
func TestExecutorDoesNotLoopOnRepeatedSessionExpiry(t *testing.T) {
	store, executor, provider, _, _, created := executorFixture(t, []byte("no restart loop fixture"))
	provider.restartFirstUpload = true
	provider.caps = Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}
	provider.mu.Lock()
	provider.expireAlways = true
	provider.mu.Unlock()
	_, err := executor.Execute(context.Background(), 0, created.ID, "loop-worker")
	var restart RestartRequired
	if !errors.As(err, &restart) {
		t.Fatalf("err=%v", err)
	}
	provider.mu.Lock()
	restarts := provider.restarts
	provider.mu.Unlock()
	if restarts != 2 {
		t.Fatalf("provider attempts=%d, want exactly 2 (initial + one restart)", restarts)
	}
	persisted, _ := store.Get(context.Background(), created.ID)
	if persisted.State != Publishing || persisted.Remote != nil || persisted.Lease != nil {
		t.Fatalf("persisted=%+v", persisted)
	}
}

// Lease takeover while a provider call is in flight: the old worker's renewal
// fails, its operation context is cancelled (the provider call returns), its
// later commits are rejected, and the new owner's claim is left intact.
func TestExecutorTakeoverCancelsInFlightUploadAndBlocksStaleWorker(t *testing.T) {
	content := []byte("takeover fixture")
	store, executor, provider, _, _, created := executorFixture(t, content)
	executor.LeaseTTL = 2 * time.Second
	provider.uploadGate = make(chan struct{})
	provider.uploadStarted = make(chan struct{})
	type outcome struct {
		in  Intent
		err error
	}
	provider.mu.Lock()
	started := provider.uploadStarted
	provider.mu.Unlock()
	done := make(chan outcome, 1)
	go func() {
		got, err := executor.Execute(context.Background(), 0, created.ID, "worker-stale")
		done <- outcome{in: got, err: err}
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("upload never started")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := store.db.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	taken, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-takeover", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if taken.Lease == nil || taken.FencingToken != 2 {
		t.Fatalf("takeover claim=%+v", taken.Lease)
	}
	var out outcome
	select {
	case out = <-done:
	case <-ctx.Done():
		t.Fatal("stale worker kept running after takeover")
	}
	if !errors.Is(out.err, ErrLeaseLost) {
		t.Fatalf("stale worker err=%v", out.err)
	}
	if uploads, _, _ := provider.counts(); uploads != 0 {
		t.Fatalf("stale worker completed %d uploads after losing its lease", uploads)
	}
	persisted, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != Publishing || persisted.Remote != nil || persisted.FencingToken != 2 || persisted.Lease == nil || persisted.Lease.WorkerID != "worker-takeover" {
		t.Fatalf("takeover owner's claim was disturbed: %+v", persisted)
	}
}

type allowAllAuthorizer struct{}

func (allowAllAuthorizer) Authorize(context.Context, Authorization) error { return nil }

// BLOCKER 2 (independent review): Execute is mode-blind. On a
// torrent_v1_pieces intent, captureSnapshot would hash the staged source
// against the METAINFO digest and terminally fail the intent, and the
// streaming path would send the bytes to the provider BEFORE body.Verify
// failed — closing the intent under the manifest rule with the opposite
// verdict. Since fatia 3/3 observed-evidence execution exists, but only with
// the pieces executor fully configured (stager + digest journal); this test
// configures none of them on purpose, so the executor still refuses pieces
// intents BEFORE the claim and any I/O: no state, revision, lease or fencing
// change, and the provider is never contacted.
func TestExecuteRefusesTorrentModeWithoutClaimOrIO(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	content := []byte("disposable pieces-mode execution fixture")
	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	in := torrentFixture("executor-refuses-pieces")
	in.SourcePath = path
	in.ContentSize = int64(len(content))
	in.Origin.Length = in.ContentSize // a pieces intent publishes exactly its origin
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	provider := newFixturePublisher()
	stager := &fixtureStager{path: path}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: stager, Authorizer: allowAllAuthorizer{}, LeaseTTL: time.Minute}
	got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-refuses-pieces")
	if !errors.Is(err, ErrVerificationBlocked) {
		t.Fatalf("Execute on a pieces intent err=%v, want ErrVerificationBlocked", err)
	}
	if got.State != Staged {
		t.Fatalf("returned intent state=%s, want staged", got.State)
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != Staged || after.Revision != before.Revision || after.FencingToken != before.FencingToken || after.Lease != nil || after.EvidenceMode != EvidenceTorrentV1Pieces {
		t.Fatalf("refused execution mutated the intent: before=%+v after=%+v", before, after)
	}
	if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 0 || reads != 0 {
		t.Fatalf("provider contacted on refused execution: upload=%d idem_lookup=%d reads=%d", uploads, keyLookups, reads)
	}
	if stager.count() != 0 {
		t.Fatalf("stager opened %d times on refused execution", stager.count())
	}
}
