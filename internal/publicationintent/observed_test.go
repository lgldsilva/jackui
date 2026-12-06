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
	"strings"
	"syscall"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationsource"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// Contract of the torrent_v1_pieces evidence mode (v1): the source has NO
// prior SHA-256, so the upload cannot be judged against a manifest. What the
// contract yields instead is an ObservedPass — the SHA-256 observed over
// exactly size bytes of ONE complete attempt by the body itself, at the
// upload boundary — bound to the origin the BODY serves, checked against the
// request before anything is read or sent. It is NOT integrable evidence:
// nothing here proves a lease, an authorization or a journal (see the package
// file); a readback expectation is never produced by this package.

const (
	fixtureInfoHash  = "0123456789abcdef0123456789abcdef01234567"
	otherInfoHash    = "89abcdef0123456789abcdef0123456789abcdef"
	fixtureOwner     = int64(4)
	fixtureIntentID  = "intent-observed-1"
	fixtureFileIndex = 1
	fixtureOffset    = int64(300_000)
)

var errFixtureStall = io.ErrUnexpectedEOF

func fixtureOrigin(size int64) OriginIdentity {
	return OriginIdentity{InfoHash: fixtureInfoHash, FileIndex: fixtureFileIndex, Offset: fixtureOffset, Length: size}
}

func provenFixtureRequest(size int64) ObservedRequest {
	return ObservedRequest{OwnerID: fixtureOwner, IntentID: fixtureIntentID,
		NodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin", AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		AccountID: "acct", DestinationID: "dest", Key: "publication-intent:" + fixtureIntentID,
		Origin: fixtureOrigin(size)}
}

// provenFixtureBody is a ProvenBody over fixed bytes. Its Observed answers
// only when THIS body read exactly the requested number of bytes; readErrAt
// (> 0) makes Read fail with readErr once that many bytes were delivered, so
// a test can model a source that dies mid-pass.
type provenFixtureBody struct {
	data      []byte
	origin    OriginIdentity
	off       int64
	readErrAt int64
	readErr   error
	// sourceErr, when set, is reported as the body's own failure whatever it
	// delivered (a pass that died on its next piece after its last Read).
	sourceErr error
	closeErr  error
	// onObserved, when set, runs inside Observed: a cancellation landing THERE.
	onObserved    func()
	closed        bool
	observedCalls int
}

func (b *provenFixtureBody) Read(p []byte) (int, error) {
	if b.readErrAt > 0 {
		// The body never delivers past readErrAt: the failure lands INSIDE the
		// file, where the provider meets it.
		if b.off >= b.readErrAt {
			return 0, b.readErr
		}
		if int64(len(p)) > b.readErrAt-b.off {
			p = p[:b.readErrAt-b.off]
		}
	}
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += int64(n)
	return n, nil
}
func (b *provenFixtureBody) Close() error           { b.closed = true; return b.closeErr }
func (b *provenFixtureBody) Origin() OriginIdentity { return b.origin }
func (b *provenFixtureBody) Observed(size int64) (string, bool) {
	b.observedCalls++
	if b.onObserved != nil {
		b.onObserved()
	}
	if b.off != size || b.readErrAt > 0 && b.off >= b.readErrAt {
		return "", false
	}
	sum := sha256.Sum256(b.data[:b.off])
	return hex.EncodeToString(sum[:]), true
}

// SourceError is the body's own failure, once it failed (sourceErrorer).
func (b *provenFixtureBody) SourceError() error {
	if b.sourceErr != nil {
		return b.sourceErr
	}
	if b.readErrAt > 0 && b.off >= b.readErrAt {
		return b.readErr
	}
	return nil
}

// provenFixtureStager opens one body per attempt from a factory; bodies
// records every body it handed out, in attempt order.
type provenFixtureStager struct {
	open   func(attempt int) *provenFixtureBody
	bodies []*provenFixtureBody
	err    error
	bind   func(node, path, asset, version string) error
}

func (s *provenFixtureStager) OpenProvenBody(_ context.Context, node, path, asset, version string) (ProvenBody, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.bind != nil {
		if err := s.bind(node, path, asset, version); err != nil {
			return nil, err
		}
	}
	b := s.open(len(s.bodies) + 1)
	if b == nil {
		return nil, nil // a typed nil is not a body
	}
	s.bodies = append(s.bodies, b)
	return b, nil
}

func bytesBody(content []byte) func(int) *provenFixtureBody {
	return func(int) *provenFixtureBody {
		return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content)))}
	}
}

// partialProvider is the fixture provider answering SUCCESS after reading
// only `n` body bytes: a provider that stops consuming the body and still
// reports the object created. The pass is then incomplete by construction.
type partialProvider struct {
	*fixturePublisher
	n     int64
	sizes []int64
}

func (p *partialProvider) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (RemoteObject, error) {
	p.mu.Lock()
	p.uploadCalls++
	data, err := io.ReadAll(io.LimitReader(body, p.n))
	if err != nil {
		p.mu.Unlock()
		return RemoteObject{}, err
	}
	objectID, version := "fixture-object-partial", "generation-partial"
	remote := RemoteObject{AccountID: account, ObjectID: objectID, Version: version}
	p.byKey[providerKey(account, destination, key)] = remote
	p.byObject[account+"\x00"+objectID] = fixtureRemote{metadata: publicationverify.Metadata{AccountID: account, ObjectID: objectID, Version: version, Size: size}, data: data}
	p.sizes = append(p.sizes, size)
	p.mu.Unlock()
	return remote, nil
}

// storedData is what the fixture provider read from the body: the bytes that
// crossed the upload boundary.
func storedData(p *fixturePublisher, objectID string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byObject["acct\x00"+objectID].data
}

// guard is a ReadGuard fixture: it refuses with err once `allow` calls were
// allowed, and never touches a byte.
type guard struct {
	allow int
	calls int
	err   error
}

func (g *guard) AuthorizeRead(context.Context) error {
	g.calls++
	if g.calls > g.allow {
		return g.err
	}
	return nil
}

// readback is what a TEST holds the exact-revision readback to: the observed
// digest and the remote the provider reported. The package itself produces
// no such expectation (its evidence is not integrable); this helper only
// lets a test demonstrate what the readback would decide.
func readback(t *testing.T, ctx context.Context, provider UploadProvider, remote RemoteObject, pass ObservedPass) error {
	t.Helper()
	if !pass.Complete() {
		t.Fatalf("test needs a complete pass, got %+v", pass)
	}
	_, err := publicationverify.Verify(ctx, provider, publicationverify.Expectation{
		AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version, Size: pass.Size(), SHA256: pass.SHA256()})
	return err
}

func completePass(t *testing.T, got ObservedPass, req ObservedRequest, wantDigest string, attempt int) {
	t.Helper()
	if !got.Complete() {
		t.Fatalf("pass not complete")
	}
	want := ObservedPass{version: EvidenceVersion, mode: EvidenceTorrentV1Pieces, algorithm: EvidenceAlgorithmSHA256,
		ownerID: req.OwnerID, intentID: req.IntentID, origin: req.Origin, size: req.Origin.Length, sha256: wantDigest, attempt: attempt}
	if got != want {
		t.Fatalf("pass=%+v\nwant %+v", got, want)
	}
	if got.Mode() != EvidenceTorrentV1Pieces || got.Algorithm() != EvidenceAlgorithmSHA256 || got.OwnerID() != req.OwnerID ||
		got.IntentID() != req.IntentID || got.Origin() != req.Origin || got.Size() != req.Origin.Length || got.SHA256() != wantDigest || got.Attempt() != attempt {
		t.Fatalf("getters disagree with the pass: %+v", got)
	}
}

func TestUploadObservedBindsThePassToTheBodyOriginAndTheAttempt(t *testing.T) {
	content := []byte("bytes proven by v1 pieces, observed — never a manifest digest")
	req := provenFixtureRequest(int64(len(content)))
	provider := newFixturePublisher()
	stager := &provenFixtureStager{open: bytesBody(content)}

	obs, err := UploadObserved(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	completePass(t, obs.Pass(), req, sha256Hex(content), 1)
	if remote := obs.Remote(); remote.AccountID != "acct" || remote.ObjectID == "" || remote.Version == "" {
		t.Fatalf("remote=%+v, want the created object with its pinned revision", remote)
	}
	body := stager.bodies[0]
	if body.off != int64(len(content)) || !body.closed || body.observedCalls != 1 {
		t.Fatalf("body off=%d closed=%v observedCalls=%d, want fully read, closed and judged exactly once", body.off, body.closed, body.observedCalls)
	}
	// The bytes that crossed the upload boundary are the file's, unaltered.
	if got := storedData(provider, obs.Remote().ObjectID); !bytes.Equal(got, content) {
		t.Fatalf("the provider stored %d bytes that differ from the body's", len(got))
	}
	// A TEST holds the readback to the observed digest; the package does not
	// produce the expectation (not integrable evidence).
	if err := readback(t, context.Background(), provider, obs.Remote(), obs.Pass()); err != nil {
		t.Fatalf("exact readback: %v", err)
	}
	// A pass carries no lease: nothing here may claim fencing from a context.
	if strings.Contains(strings.ToLower(obs.Pass().Mode()), "fence") {
		t.Fatal("the mode names a fence")
	}
}

func TestUploadObservedRefusesABodyServingAnotherOriginBeforeAnyByte(t *testing.T) {
	content := []byte("a file of the same size, correctly proven by ITS pieces, is still another file")
	req := provenFixtureRequest(int64(len(content)))
	other := fixtureOrigin(int64(len(content)))
	other.InfoHash = otherInfoHash // same index, offset and length: only the identity differs

	for name, open := range map[string]func(int) *provenFixtureBody{
		"another infohash": func(int) *provenFixtureBody { return &provenFixtureBody{data: content, origin: other} },
		"another file index": func(int) *provenFixtureBody {
			o := fixtureOrigin(int64(len(content)))
			o.FileIndex = 2
			return &provenFixtureBody{data: content, origin: o}
		},
		"another offset": func(int) *provenFixtureBody {
			o := fixtureOrigin(int64(len(content)))
			o.Offset++
			return &provenFixtureBody{data: content, origin: o}
		},
		"another length": func(int) *provenFixtureBody {
			o := fixtureOrigin(int64(len(content)))
			o.Length++
			return &provenFixtureBody{data: content, origin: o}
		},
		"empty origin": func(int) *provenFixtureBody { return &provenFixtureBody{data: content} },
		"malformed origin": func(int) *provenFixtureBody {
			return &provenFixtureBody{data: content, origin: OriginIdentity{InfoHash: "zz"}}
		},
	} {
		provider := newFixturePublisher()
		stager := &provenFixtureStager{open: open}
		obs, err := UploadObserved(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
		if !errors.Is(err, ErrSourceMismatch) {
			t.Fatalf("%s: UploadObserved err=%v, want ErrSourceMismatch", name, err)
		}
		if obs.Pass().Complete() || obs.Remote() != (RemoteObject{}) {
			t.Fatalf("%s: a refused body left evidence: %+v", name, obs)
		}
		if uploads, _, _ := provider.counts(); uploads != 0 {
			t.Fatalf("%s: the provider was called %d times before the origin was checked", name, uploads)
		}
		body := stager.bodies[0]
		if body.off != 0 || !body.closed || body.observedCalls != 0 {
			t.Fatalf("%s: body off=%d closed=%v observedCalls=%d, want unread, closed and never judged", name, body.off, body.closed, body.observedCalls)
		}
		// The observation pass refuses the same way: no read at all.
		provider = newFixturePublisher()
		stager = &provenFixtureStager{open: open}
		pass, err := ObservePass(context.Background(), stager, req, nil)
		if !errors.Is(err, ErrSourceMismatch) || pass.Complete() || stager.bodies[0].off != 0 || !stager.bodies[0].closed {
			t.Fatalf("%s: ObservePass err=%v complete=%v off=%d closed=%v, want the refusal before any read", name, err, pass.Complete(), stager.bodies[0].off, stager.bodies[0].closed)
		}
	}
}

func TestUploadObservedRechecksTheOriginOnEveryRestart(t *testing.T) {
	content := []byte("every restart opens a new body, and each body's origin is checked again")
	req := provenFixtureRequest(int64(len(content)))
	other := fixtureOrigin(int64(len(content)))
	other.InfoHash = otherInfoHash
	provider := newFixturePublisher()
	provider.restartFirstUpload = true // attempt 1 consumes 4 bytes, then RestartRequired
	stager := &provenFixtureStager{open: func(attempt int) *provenFixtureBody {
		b := bytesBody(content)(attempt)
		if attempt == 2 {
			b.origin = other // the second body serves another file
		}
		return b
	}}
	obs, err := UploadObserved(context.Background(), provider, stager, req, nil, 1)
	if !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrSourceMismatch on the restart", err)
	}
	if obs.Pass().Complete() || obs.Remote() != (RemoteObject{}) {
		t.Fatalf("the refused restart left evidence: %+v", obs)
	}
	if len(stager.bodies) != 2 || stager.bodies[1].off != 0 || !stager.bodies[1].closed || stager.bodies[1].observedCalls != 0 {
		t.Fatalf("bodies=%d second off=%d closed=%v observed=%d, want the second body unread and closed", len(stager.bodies), stager.bodies[1].off, stager.bodies[1].closed, stager.bodies[1].observedCalls)
	}
	// The fixture provider counts a restart attempt before its upload counter.
	if provider.restarts != 1 {
		t.Fatalf("restarts=%d, want only the first attempt to reach the provider", provider.restarts)
	}
}

func TestUploadObservedReconciledCompletionYieldsNoPassAndNeedsAFreshPass(t *testing.T) {
	content := []byte("bytes whose final acknowledgement was lost after the session completed")
	req := provenFixtureRequest(int64(len(content)))

	// 1. The provider read NOTHING from the body (a completed-session probe
	//    with a journaled revision): there is no pass to take, however
	//    complete the body looks. The remote is handed back for
	//    reconciliation with NO evidence.
	provider := newFixturePublisher()
	provider.armReconciled(content, "generation-9", false)
	stager := &provenFixtureStager{open: bytesBody(content)}
	obs, err := UploadObserved(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrCompletionReconciled) || errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("err=%v, want ErrCompletionReconciled and not a pass verdict", err)
	}
	if obs.Remote().ObjectID == "" || obs.Remote().Version != "generation-9" {
		t.Fatalf("remote=%+v, want the reconciled object with its pinned revision", obs.Remote())
	}
	body := stager.bodies[0]
	if body.off != 0 || !body.closed || body.observedCalls != 0 {
		t.Fatalf("body off=%d closed=%v observedCalls=%d, want unread, closed and never judged", body.off, body.closed, body.observedCalls)
	}
	if obs.Pass().Complete() {
		t.Fatalf("a reconciled completion carried a pass")
	}
	if uploads, _, reads := provider.counts(); uploads != 0 || reads != 0 {
		t.Fatalf("uploads=%d reads=%d, want nothing sent and nothing read back without evidence", uploads, reads)
	}

	// 2. The revision is proven (journaled) but no digest is durable: the
	//    only safe way to a readback is a FRESH complete pass over the
	//    source — re-read in full, nothing sent.
	fresh := &provenFixtureStager{open: bytesBody(content)}
	pass, err := ObservePass(context.Background(), fresh, req, nil)
	if err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	completePass(t, pass, req, sha256Hex(content), 0)
	if fresh.bodies[0].off != int64(len(content)) || !fresh.bodies[0].closed {
		t.Fatalf("observation body off=%d closed=%v, want read in full and closed", fresh.bodies[0].off, fresh.bodies[0].closed)
	}
	if uploads, _, _ := provider.counts(); uploads != 0 {
		t.Fatalf("an observation pass sent %d uploads, want none", uploads)
	}
	if err := readback(t, context.Background(), provider, obs.Remote(), pass); err != nil {
		t.Fatalf("exact readback of the reconciled revision: %v", err)
	}

	// 3. The same revision holding OTHER bytes is refused by the readback
	//    of the exact version: the observed digest is what decides.
	foreign := append([]byte(nil), content...)
	foreign[0] ^= 0xff
	other := newFixturePublisher()
	other.armReconciled(foreign, "generation-9", false)
	stager = &provenFixtureStager{open: bytesBody(content)}
	obs, err = UploadObserved(context.Background(), other, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrCompletionReconciled) {
		t.Fatalf("err=%v, want ErrCompletionReconciled", err)
	}
	pass, err = ObservePass(context.Background(), &provenFixtureStager{open: bytesBody(content)}, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := readback(t, context.Background(), other, obs.Remote(), pass); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("foreign bytes at the pinned revision: err=%v, want ErrDigestMismatch", err)
	}

	// 4. Not relaxed: a provider that reports plain success for a body it did
	//    not consume is an incomplete stream, never a reconciled completion
	//    and never a pass.
	provider.armReconciled(content, "generation-10", true)
	stager = &provenFixtureStager{open: bytesBody(content)}
	obs, err = UploadObserved(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrIncompleteStream) || errors.Is(err, ErrCompletionReconciled) {
		t.Fatalf("silent unread success: err=%v, want ErrIncompleteStream", err)
	}
	if obs.Pass().Complete() {
		t.Fatal("an unread body produced a pass")
	}
}

func TestUploadObservedRestartsFromByteZeroAndThePassCoversTheWholeFile(t *testing.T) {
	content := []byte("a session that expires after a few bytes restarts the pass from byte zero")
	req := provenFixtureRequest(int64(len(content)))
	provider := newFixturePublisher()
	provider.restartFirstUpload = true // attempt 1 consumes 4 bytes, then RestartRequired
	stager := &provenFixtureStager{open: bytesBody(content)}

	obs, err := UploadObserved(context.Background(), provider, stager, req, nil, 1)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	// Attempt 1's body delivered 4 bytes and was judged by nobody; attempt 2
	// is a NEW pass over the whole file, and its digest is the whole file's.
	if len(stager.bodies) != 2 || stager.bodies[0].off != 4 || stager.bodies[0].observedCalls != 0 || !stager.bodies[0].closed {
		t.Fatalf("attempt 1: bodies=%d off=%d observedCalls=%d closed=%v, want 4 bytes, unjudged and closed", len(stager.bodies), stager.bodies[0].off, stager.bodies[0].observedCalls, stager.bodies[0].closed)
	}
	if stager.bodies[1].off != int64(len(content)) {
		t.Fatalf("attempt 2 read %d bytes, want the whole file", stager.bodies[1].off)
	}
	completePass(t, obs.Pass(), req, sha256Hex(content), 2)

	// Without a restart budget the expired session is the result: no pass.
	provider = newFixturePublisher()
	provider.restartFirstUpload = true
	stager = &provenFixtureStager{open: bytesBody(content)}
	obs, err = UploadObserved(context.Background(), provider, stager, req, nil, 0)
	var restart RestartRequired
	if !errors.As(err, &restart) || obs.Pass().Complete() || obs.Remote() != (RemoteObject{}) {
		t.Fatalf("err=%v (%T) pass complete=%v remote=%+v, want the restart error with no pass and no remote", err, err, obs.Pass().Complete(), obs.Remote())
	}
}

func TestUploadObservedRefusesAnIncompletePassWithoutProof(t *testing.T) {
	content := []byte("a pass that stops before the last byte proves nothing")
	req := provenFixtureRequest(int64(len(content)))

	// A source that dies mid-pass: the provider sees a body that stops
	// producing bytes; the result names the SOURCE's reason and carries no
	// pass and no remote identity.
	provider := newFixturePublisher()
	stager := &provenFixtureStager{open: func(int) *provenFixtureBody {
		return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), readErrAt: 10, readErr: errFixtureStall}
	}}
	obs, err := UploadObserved(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrStreamSource) || !errors.Is(err, errFixtureStall) {
		t.Fatalf("err=%v, want ErrStreamSource wrapping the stall", err)
	}
	if obs.Pass().Complete() || obs.Remote() != (RemoteObject{}) {
		t.Fatalf("a failed pass left evidence: %+v", obs)
	}
	if !stager.bodies[0].closed || stager.bodies[0].observedCalls != 0 {
		t.Fatalf("body closed=%v observedCalls=%d, want closed and never judged", stager.bodies[0].closed, stager.bodies[0].observedCalls)
	}

	// A provider that stops consuming the body and reports success anyway:
	// the object exists remotely and is handed back for reconciliation, but
	// the pass is incomplete and no digest is produced.
	partial := &partialProvider{fixturePublisher: newFixturePublisher(), n: 4}
	stager = &provenFixtureStager{open: bytesBody(content)}
	obs, err = UploadObserved(context.Background(), partial, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("err=%v, want ErrIncompleteStream", err)
	}
	if obs.Pass().Complete() {
		t.Fatalf("an incomplete pass produced a digest")
	}
	if obs.Remote().ObjectID != "fixture-object-partial" || obs.Remote().Version != "generation-partial" {
		t.Fatalf("remote=%+v, want the created object left for reconciliation", obs.Remote())
	}
	if partial.sizes[0] != int64(len(content)) || stager.bodies[0].off != 4 {
		t.Fatalf("provider size=%v body off=%d, want the declared size sent down and 4 bytes consumed", partial.sizes, stager.bodies[0].off)
	}

	// A provider that stopped consuming while the pass died on its next
	// piece: the object exists remotely and is handed back UNPROVEN, with the
	// source's reason — never a pass, never the provider's transport view.
	partial = &partialProvider{fixturePublisher: newFixturePublisher(), n: 4}
	stager = &provenFixtureStager{open: func(int) *provenFixtureBody {
		return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), sourceErr: errFixtureStall}
	}}
	obs, err = UploadObserved(context.Background(), partial, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrStreamSource) || !errors.Is(err, errFixtureStall) || errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("err=%v, want ErrStreamSource wrapping the stall", err)
	}
	if obs.Pass().Complete() || obs.Remote().ObjectID != "fixture-object-partial" {
		t.Fatalf("an unproven remote: %+v", obs)
	}

	// An observation pass over a dying source is refused the same way.
	stager = &provenFixtureStager{open: func(int) *provenFixtureBody {
		return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), readErrAt: 10, readErr: errFixtureStall}
	}}
	_, err = ObservePass(context.Background(), stager, req, nil)
	if !errors.Is(err, ErrStreamSource) || !errors.Is(err, errFixtureStall) || stager.bodies[0].off != 10 {
		t.Fatalf("ObservePass err=%v off=%d, want ErrStreamSource wrapping the stall after 10 bytes", err, stager.bodies[0].off)
	}
}

func TestUploadObservedRefusesInvalidRequestsBeforeAnyIO(t *testing.T) {
	content := []byte("identity and limits are checked before the source is opened")
	cases := []struct {
		name string
		ctx  context.Context
		req  func(ObservedRequest) ObservedRequest
	}{
		{"nil ctx", nil, func(r ObservedRequest) ObservedRequest { return r }},
		{"canceled ctx", canceledCtx(), func(r ObservedRequest) ObservedRequest { return r }},
		{"owner negative", context.Background(), func(r ObservedRequest) ObservedRequest { r.OwnerID = -1; return r }},
		{"intent empty", context.Background(), func(r ObservedRequest) ObservedRequest { r.IntentID = " "; return r }},
		{"account empty", context.Background(), func(r ObservedRequest) ObservedRequest { r.AccountID = ""; return r }},
		{"destination empty", context.Background(), func(r ObservedRequest) ObservedRequest { r.DestinationID = ""; return r }},
		{"key empty", context.Background(), func(r ObservedRequest) ObservedRequest { r.Key = ""; return r }},
		{"infohash short", context.Background(), func(r ObservedRequest) ObservedRequest { r.Origin.InfoHash = "0123"; return r }},
		{"infohash not hex", context.Background(), func(r ObservedRequest) ObservedRequest { r.Origin.InfoHash = strings.Repeat("z", 40); return r }},
		{"infohash uppercase", context.Background(), func(r ObservedRequest) ObservedRequest {
			r.Origin.InfoHash = strings.ToUpper(fixtureInfoHash)
			return r
		}},
		{"file index negative", context.Background(), func(r ObservedRequest) ObservedRequest { r.Origin.FileIndex = -1; return r }},
		{"offset negative", context.Background(), func(r ObservedRequest) ObservedRequest { r.Origin.Offset = -1; return r }},
		{"length negative", context.Background(), func(r ObservedRequest) ObservedRequest { r.Origin.Length = -1; return r }},
	}
	for _, tc := range cases {
		stager := &provenFixtureStager{open: bytesBody(content)}
		provider := newFixturePublisher()
		req := tc.req(provenFixtureRequest(int64(len(content))))
		obs, err := UploadObserved(tc.ctx, provider, stager, req, nil, DefaultStreamRestarts)
		if err == nil || obs.Pass().Complete() || obs.Remote() != (RemoteObject{}) {
			t.Fatalf("%s: err=%v obs=%+v, want a refusal and nothing", tc.name, err, obs)
		}
		if len(stager.bodies) != 0 {
			t.Fatalf("%s: the source was opened %d times before the refusal", tc.name, len(stager.bodies))
		}
		pass, err := ObservePass(tc.ctx, stager, req, nil)
		if err == nil || pass.Complete() || len(stager.bodies) != 0 {
			t.Fatalf("%s: ObservePass err=%v complete=%v opens=%d, want a refusal before I/O", tc.name, err, pass.Complete(), len(stager.bodies))
		}
	}
	for name, tc := range map[string]struct {
		ctx      context.Context
		provider UploadProvider
		stager   ProvenStager
	}{
		"nil provider": {context.Background(), nil, &provenFixtureStager{}},
		"nil stager":   {context.Background(), newFixturePublisher(), nil},
	} {
		if _, err := UploadObserved(tc.ctx, tc.provider, tc.stager, provenFixtureRequest(1), nil, 0); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	nilStager := &provenFixtureStager{open: func(int) *provenFixtureBody { return nil }}
	if _, err := UploadObserved(context.Background(), newFixturePublisher(), nilStager, provenFixtureRequest(1), nil, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil body: err=%v, want ErrInvalid", err)
	}
	// A stager that refuses the binding fails before the provider is called.
	refusing := &provenFixtureStager{open: bytesBody(content), bind: func(node, path, asset, version string) error {
		if node != "node-pieces" || path != "/disposable/staging/part-b.bin" || asset != "asset-logical-1" || version != "local-version-1" {
			return ErrSourceMismatch
		}
		return nil
	}}
	provider := newFixturePublisher()
	if _, err := UploadObserved(context.Background(), provider, refusing, provenFixtureRequest(int64(len(content))), nil, 0); err != nil {
		t.Fatalf("bound tuple refused: %v", err)
	}
	req := provenFixtureRequest(int64(len(content)))
	req.SourcePath = "/disposable/staging/part-a.bin"
	if _, err := UploadObserved(context.Background(), provider, refusing, req, nil, 0); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("other source path: err=%v, want the stager's refusal", err)
	}
	if uploads, _, _ := provider.counts(); uploads != 1 {
		t.Fatalf("uploads=%d, want exactly the one bound upload", uploads)
	}
}

func canceledCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestUploadObservedCloseFailureOrCancellationNeverYieldsAUsablePass(t *testing.T) {
	content := []byte("a complete pass whose end is not clean proves nothing reusable")
	req := provenFixtureRequest(int64(len(content)))
	// A failed Close after a complete pass: the error is returned with the
	// remote reference (reconciliation), and NO pass — the evidence cannot be
	// used separately from the failed attempt.
	for name, closeErr := range map[string]error{
		"authorization refused": ErrUnauthorized,
		"canceled":              context.Canceled,
		"deadline":              context.DeadlineExceeded,
		"generic":               errors.New("fixture close failure"),
	} {
		provider := newFixturePublisher()
		stager := &provenFixtureStager{open: func(int) *provenFixtureBody {
			return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), closeErr: closeErr}
		}}
		obs, err := UploadObserved(context.Background(), provider, stager, req, nil, 0)
		if err == nil || !strings.Contains(err.Error(), "closed with a failure") {
			t.Fatalf("%s: err=%v, want the close failure returned", name, err)
		}
		if !errors.Is(err, closeErr) && closeErr != nil && closeErr.Error() != "fixture close failure" {
			t.Fatalf("%s: err=%v, want %v preserved", name, err, closeErr)
		}
		if obs.Pass().Complete() {
			t.Fatalf("%s: a failed Close handed back a usable pass", name)
		}
		if obs.Remote().ObjectID == "" {
			t.Fatalf("%s: remote=%+v, want the created object for reconciliation", name, obs.Remote())
		}
		if stager.bodies[0].observedCalls != 0 {
			t.Fatalf("%s: observedCalls=%d, want the pass never judged once Close failed", name, stager.bodies[0].observedCalls)
		}
	}
	// Cancellation AFTER the last byte, before the provider answers: the
	// context is checked before any evidence is emitted.
	ctx, cancel := context.WithCancel(context.Background())
	provider := newFixturePublisher()
	provider.afterUpload = cancel
	stager := &provenFixtureStager{open: bytesBody(content)}
	obs, err := UploadObserved(ctx, provider, stager, req, nil, 0)
	if !errors.Is(err, context.Canceled) || obs.Pass().Complete() || !stager.bodies[0].closed {
		t.Fatalf("canceled after the last byte: err=%v complete=%v closed=%v, want context.Canceled, no pass, closed body", err, obs.Pass().Complete(), stager.bodies[0].closed)
	}
	if obs.Remote().ObjectID == "" {
		t.Fatalf("remote=%+v, want the created object kept for reconciliation", obs.Remote())
	}
	// The same for an observation pass canceled after the last byte: the
	// guard refuses on the call that would meet EOF.
	stager = &provenFixtureStager{open: bytesBody(content)}
	late := &guard{allow: 1, err: context.Canceled}
	_, err = ObservePass(context.Background(), stager, req, late)
	if !errors.Is(err, context.Canceled) || !stager.bodies[0].closed {
		t.Fatalf("observation canceled after the last byte: err=%v closed=%v, want context.Canceled and a closed body", err, stager.bodies[0].closed)
	}
}

// remoteStored is the object the fixture provider recorded for the
// request's key.
func remoteStored(p *fixturePublisher, req ObservedRequest) RemoteObject {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byKey[providerKey(req.AccountID, req.DestinationID, req.Key)]
}

// TestObservedThatCancelsTheContextNeverYieldsAPass: Observed is the body's
// call. A cancellation landing INSIDE it — after the ctx check that precedes
// it — must still leave no evidence: the context is checked again immediately
// before the pass is returned. In the upload the remote reference is kept
// for reconciliation; an observation pass simply has nothing to return.
func TestObservedThatCancelsTheContextNeverYieldsAPass(t *testing.T) {
	content := []byte("a complete pass whose evidence is asked for as the context dies")
	req := provenFixtureRequest(int64(len(content)))
	ctx, cancel := context.WithCancel(context.Background())
	provider := newFixturePublisher()
	stager := &provenFixtureStager{open: func(int) *provenFixtureBody {
		b := bytesBody(content)(1)
		b.onObserved = cancel
		return b
	}}
	obs, err := UploadObserved(ctx, provider, stager, req, nil, 0)
	if !errors.Is(err, context.Canceled) || obs.Pass().Complete() {
		t.Fatalf("err=%v complete=%v, want context.Canceled and no pass", err, obs.Pass().Complete())
	}
	if obs.Remote().ObjectID == "" || obs.Remote() != remoteStored(provider, req) {
		t.Fatalf("remote=%+v, want the created object preserved for reconciliation", obs.Remote())
	}
	if stager.bodies[0].observedCalls != 1 || !stager.bodies[0].closed {
		t.Fatalf("observedCalls=%d closed=%v, want the body judged once and closed", stager.bodies[0].observedCalls, stager.bodies[0].closed)
	}
	// The same cancellation inside an observation pass's Observed: nothing
	// is returned as evidence.
	ctx, cancel = context.WithCancel(context.Background())
	stager = &provenFixtureStager{open: func(int) *provenFixtureBody {
		b := bytesBody(content)(1)
		b.onObserved = cancel
		return b
	}}
	pass, err := ObservePass(ctx, stager, req, nil)
	if !errors.Is(err, context.Canceled) || pass.Complete() || !stager.bodies[0].closed {
		t.Fatalf("ObservePass err=%v complete=%v closed=%v, want context.Canceled, no pass, closed body", err, pass.Complete(), stager.bodies[0].closed)
	}
}

func TestUploadObservedAppliesTheReadGuardWithoutTouchingBytes(t *testing.T) {
	content := bytes.Repeat([]byte("authorized bytes, "), 64)
	req := provenFixtureRequest(int64(len(content)))
	provider := newFixturePublisher()
	stager := &provenFixtureStager{open: bytesBody(content)}
	// An always-allowing guard changes nothing: the provider gets the file's
	// bytes exactly, and the evidence is the whole file's.
	allowing := &guard{allow: 1 << 30}
	obs, err := UploadObserved(context.Background(), provider, stager, req, allowing, DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	completePass(t, obs.Pass(), req, sha256Hex(content), 1)
	if got := storedData(provider, obs.Remote().ObjectID); !bytes.Equal(got, content) {
		t.Fatalf("the provider stored %d bytes that differ from the body's: the guard transformed the stream", len(got))
	}
	if allowing.calls == 0 {
		t.Fatal("the guard was never consulted")
	}
	// A guard that refuses is the result: never a source failure, never a
	// pass, and the body is closed.
	refusing := &guard{allow: 1, err: ErrUnauthorized}
	provider = newFixturePublisher()
	stager = &provenFixtureStager{open: bytesBody(content)}
	obs, err = UploadObserved(context.Background(), provider, stager, req, refusing, DefaultStreamRestarts)
	if !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrStreamSource) {
		t.Fatalf("err=%v, want ErrUnauthorized alone", err)
	}
	if obs.Pass().Complete() || !stager.bodies[0].closed || obs.Remote() != (RemoteObject{}) {
		t.Fatalf("pass complete=%v closed=%v remote=%+v, want no pass, a closed body and no remote", obs.Pass().Complete(), stager.bodies[0].closed, obs.Remote())
	}
	if uploads, _, _ := provider.counts(); uploads != 1 || len(provider.byKey) != 0 {
		t.Fatalf("uploads=%d objects=%d, want one attempt that stored no object under a refused authorization", uploads, len(provider.byKey))
	}
	// The same guard guards an observation pass.
	if _, err := ObservePass(context.Background(), &provenFixtureStager{open: bytesBody(content)}, req, &guard{allow: 0, err: ErrUnauthorized}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("ObservePass under a revoked authorization: err=%v, want ErrUnauthorized", err)
	}
}

// failingUploadProvider is the fixture publisher whose Upload reads the body
// as directed and then fails with a verdict of its own (already sanitized by
// the provider, as the Drive adapter's are).
type failingUploadProvider struct {
	*fixturePublisher
	verdict error
	readAll bool
	success bool // answer success with a created object instead of the verdict
}

func (p *failingUploadProvider) Upload(_ context.Context, _, _, _ string, size int64, body io.Reader) (RemoteObject, error) {
	if p.readAll {
		_, _ = io.Copy(io.Discard, io.LimitReader(body, size))
	}
	if p.success {
		return RemoteObject{AccountID: "acct", ObjectID: "created-object", Version: "v1"}, nil
	}
	return RemoteObject{}, p.verdict
}

// assertNoSensitiveText formats err with every verb a logger might use and
// fails if the sensitive text appears in any of them.
func assertNoSensitiveText(t *testing.T, err error, secret string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, verb := range []string{"%v", "%s", "%q", "%+v", "%#v"} {
		if out := fmt.Sprintf(verb, err); strings.Contains(out, secret) {
			t.Fatalf("sensitive text leaked through %q: %s", verb, out)
		}
	}
	if out := fmt.Sprintf("%v", errors.Join(err, errors.New("outer"))); strings.Contains(out, secret) {
		t.Fatalf("sensitive text leaked once joined by a caller: %s", out)
	}
	if chain, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range chain.Unwrap() {
			assertNoSensitiveText(t, cause, secret)
		}
	} else if cause := errors.Unwrap(err); cause != nil {
		assertNoSensitiveText(t, cause, secret)
	}
}

// TestUploadObservedNeverPublishesTheSourceOrTheCloseText: whatever the
// streaming body reports on its own — SourceError, a failed Close — may
// carry a staging path, a peer or tracker URL, a token. The result the
// caller gets keeps the CLASSIFICATIONS (ErrStreamSource; the provider's own
// verdict it used to replace; an authorization refusal, a cancellation, a
// deadline the source or the close expressed) and never the raw text, under
// every format verb and once a caller joins it again.
func TestUploadObservedNeverPublishesTheSourceOrTheCloseText(t *testing.T) {
	const secret = "passkey=SECRET-tracker-announce"
	content := []byte("a pass whose source and close failures carry sensitive text")
	req := provenFixtureRequest(int64(len(content)))
	verdict := errors.New("fixture provider verdict") // the provider's own sanitized result
	for _, tc := range []struct {
		name      string
		sourceErr error // the body's SourceError()
		closeErr  error
		success   bool // the provider SUCCEEDS; only the body's own verdicts fail
		want      []error
		notWant   []error
		text      string // a fixed phrase naming what happened
	}{
		{"generic source failure", errors.New("piece fetch failed: " + secret), nil, false, []error{ErrStreamSource, verdict}, nil, "streaming source failed"},
		{"source refusal with sensitive detail", fmt.Errorf("%w: node acl %s", ErrUnauthorized, secret), nil, false, []error{ErrStreamSource, ErrUnauthorized, verdict}, nil, "refused"},
		{"source canceled with sensitive detail", fmt.Errorf("%w: %s", context.Canceled, secret), nil, false, []error{ErrStreamSource, context.Canceled, verdict}, nil, "canceled"},
		{"source deadline with sensitive detail", fmt.Errorf("%w: %s", context.DeadlineExceeded, secret), nil, false, []error{ErrStreamSource, context.DeadlineExceeded, verdict}, nil, "deadline"},
		{"close failure joined to the provider's failure", nil, errors.New("close: " + secret), false, []error{ErrStreamSource, verdict}, []error{ErrUnauthorized}, "streaming body failed"},
		{"close refusal joined to the provider's failure", nil, fmt.Errorf("%w: %s", ErrUnauthorized, secret), false, []error{ErrStreamSource, ErrUnauthorized, verdict}, nil, "streaming body refused"},
		{"close failure after the provider's success", nil, errors.New("close: " + secret), true, []error{ErrStreamSource}, []error{ErrUnauthorized}, "closed with a failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &failingUploadProvider{fixturePublisher: newFixturePublisher(), verdict: verdict, readAll: true, success: tc.success}
			stager := &provenFixtureStager{open: func(int) *provenFixtureBody {
				return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), sourceErr: tc.sourceErr, closeErr: tc.closeErr}
			}}
			obs, err := UploadObserved(context.Background(), provider, stager, req, nil, 0)
			if err == nil {
				t.Fatal("an upload whose source or close failed succeeded")
			}
			for _, want := range tc.want {
				if !errors.Is(err, want) {
					t.Fatalf("err=%v, want %v kept in the chain", err, want)
				}
			}
			for _, notWant := range tc.notWant {
				if errors.Is(err, notWant) {
					t.Fatalf("err=%v, want %v absent", err, notWant)
				}
			}
			if !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("err=%q, want the fixed phrase %q", err.Error(), tc.text)
			}
			assertNoSensitiveText(t, err, secret)
			if obs.Pass().Complete() {
				t.Fatal("a failed source or close handed back a usable pass")
			}
			if tc.success && obs.Remote().ObjectID == "" {
				t.Fatalf("after the provider's success the remote must stay for reconciliation: %+v", obs.Remote())
			}
		})
	}
	// ObservePass: the body's read failure, its SourceError and a failed
	// Close are reported the same way — classified, never raw.
	for _, tc := range []struct {
		name string
		body *provenFixtureBody
		want []error
		text string
	}{
		{"read failure with sensitive detail", &provenFixtureBody{readErrAt: 10, readErr: fmt.Errorf("%w: %s", context.Canceled, secret)}, []error{ErrStreamSource, context.Canceled}, "canceled"},
		{"read refusal with sensitive detail", &provenFixtureBody{readErrAt: 10, readErr: fmt.Errorf("%w: %s", ErrUnauthorized, secret)}, []error{ErrUnauthorized}, "refused"},
		// A body that stopped short without a read error and closed cleanly
		// is judged by its SourceError: data shorter than the declared size.
		{"source verdict after a short pass", &provenFixtureBody{data: content[:len(content)-5], sourceErr: errors.New("piece: " + secret)}, []error{ErrStreamSource}, "streaming source failed"},
		{"close failure after the pass", &provenFixtureBody{closeErr: errors.New("close: " + secret)}, []error{ErrStreamSource}, "closed with a failure"},
	} {
		t.Run("ObservePass/"+tc.name, func(t *testing.T) {
			if tc.body.data == nil {
				tc.body.data = content
			}
			tc.body.origin = fixtureOrigin(int64(len(content)))
			_, err := ObservePass(context.Background(), &provenFixtureStager{open: func(int) *provenFixtureBody { return tc.body }}, req, nil)
			if err == nil {
				t.Fatal("a failed observation pass produced evidence")
			}
			for _, want := range tc.want {
				if !errors.Is(err, want) {
					t.Fatalf("err=%v, want %v kept in the chain", err, want)
				}
			}
			if !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("err=%q, want the fixed phrase %q", err.Error(), tc.text)
			}
			assertNoSensitiveText(t, err, secret)
		})
	}
}

// Source errors cannot supply provider control flow, even if they implement its interface.
type privateRestartFailure struct{ detail string }

func (e *privateRestartFailure) Error() string           { return e.detail }
func (e *privateRestartFailure) RestartFromSource() bool { return true }
func (e *privateRestartFailure) Unwrap() error           { return context.DeadlineExceeded }

func TestUploadObservedOnlyCleanSourceCanRetryProviderFailure(t *testing.T) {
	const secret = "private-tracker-passkey"
	private := &privateRestartFailure{detail: secret}
	uncertain := errors.New("provider result uncertain")
	content := []byte("source data")
	req := provenFixtureRequest(int64(len(content)))
	for _, tc := range []struct {
		name                             string
		providerErr, readErr, src, close error
		reads                            bool
	}{
		{"source cannot authorize retry", uncertain, nil, nil, private, false},
		{"close vetoes provider restart", &restartableError{}, nil, nil, private, false},
		{"source verdict vetoes provider restart", &restartableError{}, nil, private, nil, false},
		{"body read vetoes provider restart", &restartableError{}, private, nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &failingUploadProvider{fixturePublisher: newFixturePublisher(), verdict: tc.providerErr, readAll: tc.reads}
			stager := &provenFixtureStager{open: func(int) *provenFixtureBody {
				return &provenFixtureBody{data: content, origin: req.Origin, readErrAt: 1, readErr: tc.readErr, sourceErr: tc.src, closeErr: tc.close}
			}}
			obs, err := UploadObserved(context.Background(), provider, stager, req, nil, 1)
			if len(stager.bodies) != 1 || obs.Pass().Complete() || !errors.Is(err, tc.providerErr) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrStreamSource) {
				t.Errorf("bodies=%d complete=%v err=%v, want one unopened retry and both verdicts", len(stager.bodies), obs.Pass().Complete(), err)
			}
			var raw *privateRestartFailure
			if errors.As(err, &raw) || errors.Is(err, private) {
				t.Errorf("raw source error remains reachable despite sanitization")
			}
			assertNoSensitiveText(t, err, secret)
		})
	}
}

// A storage fault of the source keeps its class (and the errno that says
// which) through sanitization, while the raw error and its path do not.
func TestSanitizedSourceFailureKeepsTheStorageClass(t *testing.T) {
	const private = "/private/cache/dir"
	for _, errno := range []syscall.Errno{syscall.ENOSPC, syscall.EDQUOT} {
		raw := fmt.Errorf("%w: writing a chunk: %w", publicationsource.ErrStorage, &os.PathError{Op: "write", Path: private, Err: errno})
		got := sanitizeSourceFailure(raw)
		if !errors.Is(got, publicationsource.ErrStorage) || !errors.Is(got, errno) {
			t.Fatalf("sanitized %v lost the storage class or %v", got, errno)
		}
		var pathErr *os.PathError
		if errors.As(got, &pathErr) || strings.Contains(got.Error(), private) {
			t.Fatalf("sanitized error %q still carries the raw path error", got)
		}
	}
}
