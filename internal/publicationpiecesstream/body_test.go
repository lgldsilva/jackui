package publicationpiecesstream

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationstream"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// The upload side of the bridge: Body turns the proven pass of a Reader into
// publicationintent's ProvenBody, so a torrent_v1_pieces file with NO prior
// digest can be uploaded through UploadObserved. The fixture's own SHA-256 of
// the target file — computed by the fixture, outside the code under test — is
// the oracle for every digest here. The evidence is NOT integrable (no lease,
// no journal: see publicationintent/observed.go); the readback below is what
// a TEST holds the exact revision to, never something the package produces.

// captureProvider is an in-memory UploadProvider that stores exactly what it
// read; `limit` (> 0) makes it stop after that many bytes and still report
// success (a provider that stops consuming the body).
type captureProvider struct {
	mu      sync.Mutex
	limit   int64
	data    []byte
	sizes   []int64
	calls   int
	remote  publicationintent.RemoteObject
	objects map[string][]byte
}

func newCaptureProvider() *captureProvider {
	return &captureProvider{objects: map[string][]byte{}}
}

func (p *captureProvider) Capabilities(context.Context, string) (publicationintent.Capabilities, error) {
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}
func (p *captureProvider) LookupByIdempotencyKey(context.Context, string, string, string) (publicationintent.RemoteObject, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return publicationintent.RemoteObject{}, false, nil
}
func (p *captureProvider) Upload(_ context.Context, account, destination, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	r := io.Reader(body)
	if p.limit > 0 {
		r = io.LimitReader(body, p.limit)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.data, p.sizes = data, append(p.sizes, size)
	p.remote = publicationintent.RemoteObject{AccountID: account, ObjectID: "captured-object", Version: "captured-revision"}
	p.objects[p.remote.ObjectID+"\x00"+p.remote.Version] = data
	return p.remote, nil
}
func (p *captureProvider) Lookup(_ context.Context, account, object string) (publicationverify.Metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data, ok := p.objects[object+"\x00captured-revision"]
	if !ok || account != p.remote.AccountID {
		return publicationverify.Metadata{}, publicationverify.ErrIdentityMismatch
	}
	return publicationverify.Metadata{AccountID: account, ObjectID: object, Version: "captured-revision", Size: int64(len(data))}, nil
}
func (p *captureProvider) OpenVersion(_ context.Context, account, object, version string) (io.ReadCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data, ok := p.objects[object+"\x00"+version]
	if !ok || account != p.remote.AccountID {
		return nil, publicationverify.ErrIdentityMismatch
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// bridgeStager adapts one Admitted file to publicationintent.ProvenStager,
// binding the tuple to that admitted source and nothing else (the stager's
// contract); every other binding is refused before any I/O.
type bridgeStager struct {
	admitted *Admitted
	source   *publicationstream.Source
	budget   *MemoryBudget
	opens    int
}

func (s *bridgeStager) OpenProvenBody(ctx context.Context, node, path, asset, version string) (publicationintent.ProvenBody, error) {
	if node != "node-pieces" || path != "/disposable/staging/part-b.bin" || asset != "asset-logical-1" || version != "local-version-1" {
		return nil, publicationintent.ErrSourceMismatch
	}
	s.opens++
	return s.admitted.OpenBody(ctx, s.source, s.budget)
}

// bridgeRequest names the target file of fx by ITS admitted identity.
func bridgeRequest(fx *fixture) publicationintent.ObservedRequest {
	return publicationintent.ObservedRequest{OwnerID: 3, IntentID: "intent-bridge-1",
		NodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin", AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		AccountID: "acct-bridge", DestinationID: "dest-bridge", Key: "publication-intent:intent-bridge-1",
		Origin: publicationintent.OriginIdentity{InfoHash: hex.EncodeToString(fx.InfoHash[:]), FileIndex: target, Offset: fx.Offset[target], Length: fx.Lengths[target]}}
}

func targetBytes(fx *fixture) []byte {
	return fx.Stream[fx.Offset[target] : fx.Offset[target]+fx.Lengths[target]]
}

// readback is what a TEST holds the exact-revision readback to: the observed
// digest. The packages produce no expectation (not integrable evidence).
func readback(ctx context.Context, provider publicationverify.Provider, remote publicationintent.RemoteObject, pass publicationintent.ObservedPass) error {
	return func() error {
		_, err := publicationverify.Verify(ctx, provider, publicationverify.Expectation{
			AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version, Size: pass.Size(), SHA256: pass.SHA256()})
		return err
	}()
}

// TestBodyUploadsWithoutAPriorDigestAndTheReadbackHoldsToTheObservedOne is
// the slice end to end over loopback: the MIDDLE file — both boundary pieces
// shared with a neighbour, the last piece short — is uploaded through
// UploadObserved with no digest given anywhere, and the evidence is exactly
// the fixture's oracle: the same bytes, the same SHA-256, the origin identity
// derived from the admitted metainfo. A test's exact-revision readback
// against that evidence passes; against a provider that stored other bytes
// it fails.
func TestBodyUploadsWithoutAPriorDigestAndTheReadbackHoldsToTheObservedOne(t *testing.T) {
	fx := buildFixture(t, 8)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	stager := &bridgeStager{admitted: a, source: s, budget: budget}
	provider := newCaptureProvider()
	req := bridgeRequest(fx)
	if req.Origin.Length != specs[target].Length || req.Origin.InfoHash != hex.EncodeToString(fx.InfoHash[:]) {
		t.Fatalf("fixture request origin=%+v", req.Origin)
	}

	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, req, nil, publicationintent.DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	want := targetBytes(fx)
	if !bytes.Equal(provider.data, want) {
		t.Fatalf("the provider received %d bytes that differ from the file (%d bytes)", len(provider.data), len(want))
	}
	pass := obs.Pass()
	if !pass.Complete() || pass.SHA256() != fx.SHA256[target] {
		t.Fatalf("observed digest %q complete=%v, want the fixture oracle %q", pass.SHA256(), pass.Complete(), fx.SHA256[target])
	}
	if pass.Mode() != publicationintent.EvidenceTorrentV1Pieces || pass.Attempt() != 1 || pass.Algorithm() != "sha256" ||
		pass.OwnerID() != req.OwnerID || pass.IntentID() != req.IntentID || pass.Origin() != req.Origin || pass.Size() != req.Origin.Length {
		t.Fatalf("pass=%+v, want the request's declared bindings", pass)
	}
	if obs.Remote() != (publicationintent.RemoteObject{AccountID: "acct-bridge", ObjectID: "captured-object", Version: "captured-revision"}) {
		t.Fatalf("remote=%+v, want what the provider reported", obs.Remote())
	}
	if err := readback(context.Background(), provider, obs.Remote(), pass); err != nil {
		t.Fatalf("exact readback: %v", err)
	}
	// A provider that stored OTHER bytes at the pinned revision is refused
	// by the readback of the exact version: the observed digest decides.
	provider.objects["captured-object\x00captured-revision"] = append([]byte(nil), want...)
	provider.objects["captured-object\x00captured-revision"][len(want)/2] ^= 0xff
	if err := readback(context.Background(), provider, obs.Remote(), pass); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("altered readback: err=%v, want ErrDigestMismatch", err)
	}
	// The body closed the pass: slot and reservation are back.
	if budget.InUse() != 0 || stager.opens != 1 {
		t.Fatalf("budget holds %d after the upload, opens=%d", budget.InUse(), stager.opens)
	}
	f, err := s.File(context.Background(), 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Open(); err != nil {
		t.Fatalf("slot not released by the body: %v", err)
	} else {
		b.Close()
	}
}

// TestBodyServingAnotherFileOfTheSameSizeIsRefusedBeforeAnyByte: a second
// torrent with the SAME file geometry (sizes, so the same index, offset and
// length) but other bytes is correctly proven by ITS pieces — and is still
// another file. Its body is refused against a request naming the first
// torrent's identity before the provider is called, unread, and the refusal
// is repeated by an observation pass.
func TestBodyServingAnotherFileOfTheSameSizeIsRefusedBeforeAnyByte(t *testing.T) {
	named := buildFixture(t, 14)  // the identity the request names
	served := buildFixture(t, 15) // same specs: same sizes, other bytes, other infohash
	if named.InfoHash == served.InfoHash || named.SHA256[target] == served.SHA256[target] || named.Lengths[target] != served.Lengths[target] {
		t.Fatal("fixture: the two torrents must have the same geometry and different identities")
	}
	seed := startSeeder(t, served)
	s := openSource(t, served, seed.addr, nil)
	a, err := Admit(served.Metainfo, served.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	stager := &bridgeStager{admitted: a, source: s, budget: budget}
	provider := newCaptureProvider()

	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, bridgeRequest(named), nil, publicationintent.DefaultStreamRestarts)
	if !errors.Is(err, publicationintent.ErrSourceMismatch) || !strings.Contains(err.Error(), hex.EncodeToString(served.InfoHash[:])) {
		t.Fatalf("err=%v, want ErrSourceMismatch naming the served origin", err)
	}
	if obs.Pass().Complete() || obs.Remote() != (publicationintent.RemoteObject{}) {
		t.Fatalf("a refused body left evidence: %+v", obs)
	}
	if provider.calls != 0 || len(provider.data) != 0 || provider.sizes != nil {
		t.Fatalf("provider calls=%d data=%d sizes=%v, want no call before the origin check", provider.calls, len(provider.data), provider.sizes)
	}
	if budget.InUse() != 0 || stager.opens != 1 {
		t.Fatalf("budget holds %d opens=%d, want the refused body closed (reservation returned)", budget.InUse(), stager.opens)
	}
	pass, err := publicationintent.ObservePass(context.Background(), stager, bridgeRequest(named), nil)
	if !errors.Is(err, publicationintent.ErrSourceMismatch) || pass.Complete() || budget.InUse() != 0 {
		t.Fatalf("ObservePass err=%v complete=%v budget=%d, want the same refusal, nothing read, nothing held", err, pass.Complete(), budget.InUse())
	}
	// The same body under ITS OWN identity is served: the refusal was about
	// identity, not about the source.
	obs, err = publicationintent.UploadObserved(context.Background(), provider, stager, bridgeRequest(served), nil, 0)
	if err != nil || obs.Pass().SHA256() != served.SHA256[target] {
		t.Fatalf("under its own identity: err=%v digest=%q, want served %q", err, obs.Pass().SHA256(), served.SHA256[target])
	}
}

// TestBodyCorruptedNeighbourBytesEmitNothingAndNoProof: a shared boundary
// piece whose NEIGHBOUR part is corrupt is refused whole — not a byte of the
// target's part in it reaches the provider, no digest is observed, and the
// result names the source (ErrStreamSource under ErrPieceMismatch). Nothing
// can be read back.
func TestBodyCorruptedNeighbourBytesEmitNothingAndNoProof(t *testing.T) {
	fx := buildFixture(t, 9)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := a.File().PieceRange()
	// Piece `first` holds the target's first bytes after the previous
	// file's tail: corrupt ONLY that neighbour's tail (buffer offset 0, far
	// from the target's part, which starts at fx.Offset[target]-first*pieceLen).
	neighbourOnly := int(fx.Offset[target] - int64(first)*pieceLen)
	if neighbourOnly <= 0 {
		t.Fatalf("fixture: the target does not start inside piece %d", first)
	}
	var corrupted int
	installWrapper(t, func(inner publicationpieces.PieceSource) publicationpieces.PieceSource {
		return corruptingSource{inner: inner, index: first, at: 0, mark: &corrupted}
	})
	stager := &bridgeStager{admitted: a, source: s, budget: NewMemoryBudget(0)}
	provider := newCaptureProvider()
	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, bridgeRequest(fx), nil, publicationintent.DefaultStreamRestarts)
	if !errors.Is(err, publicationintent.ErrStreamSource) || !errors.Is(err, publicationpieces.ErrPieceMismatch) {
		t.Fatalf("err=%v, want ErrStreamSource wrapping ErrPieceMismatch", err)
	}
	if corrupted == 0 || len(provider.data) != 0 || obs.Pass().Complete() {
		t.Fatalf("corrupted=%d provider received %d bytes complete=%v, want the corruption hit, nothing emitted and no pass", corrupted, len(provider.data), obs.Pass().Complete())
	}
	// An observation pass over the same corrupted source is refused the
	// same way: there is no path to a digest.
	if _, err := publicationintent.ObservePass(context.Background(), stager, bridgeRequest(fx), nil); !errors.Is(err, publicationpieces.ErrPieceMismatch) {
		t.Fatalf("ObservePass err=%v, want ErrPieceMismatch", err)
	}
}

type corruptingSource struct {
	inner publicationpieces.PieceSource
	index int
	at    int
	mark  *int
}

func (c corruptingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if err := c.inner.ReadPiece(ctx, index, buf); err != nil {
		return err
	}
	if index == c.index {
		buf[c.at] ^= 0xff
		*c.mark++
	}
	return nil
}

// TestBodyStalledSourceProducesNoProof: no peer, so the first piece never
// arrives; the body dies with the stall, nothing is sent, no pass.
func TestBodyStalledSourceProducesNoProof(t *testing.T) {
	fx := buildFixture(t, 10)
	s := openSource(t, fx, deadLoopbackAddr(t), nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	stager := &bridgeStager{admitted: a, source: s, budget: NewMemoryBudget(0)}
	provider := newCaptureProvider()
	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, bridgeRequest(fx), nil, 0)
	if !errors.Is(err, publicationintent.ErrStreamSource) || !errors.Is(err, publicationstream.ErrStalled) || len(provider.data) != 0 || obs.Pass().Complete() {
		t.Fatalf("err=%v sent=%d complete=%v, want the stall under ErrStreamSource, nothing sent, no pass", err, len(provider.data), obs.Pass().Complete())
	}
}

// TestBodyProviderThatStopsEarlyGetsNoProof: a provider that stops consuming
// after half the file and reports success gets the object back for
// reconciliation and NO digest — the body delivered less than the file at
// the boundary.
func TestBodyProviderThatStopsEarlyGetsNoProof(t *testing.T) {
	fx := buildFixture(t, 11)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	stager := &bridgeStager{admitted: a, source: s, budget: NewMemoryBudget(0)}
	provider := newCaptureProvider()
	provider.limit = specs[target].Length / 2
	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, bridgeRequest(fx), nil, 0)
	if !errors.Is(err, publicationintent.ErrIncompleteStream) || obs.Pass().Complete() {
		t.Fatalf("err=%v complete=%v, want ErrIncompleteStream and no pass", err, obs.Pass().Complete())
	}
	if int64(len(provider.data)) != provider.limit || obs.Remote().ObjectID != "captured-object" {
		t.Fatalf("sent=%d remote=%+v, want half the file and the object left for reconciliation", len(provider.data), obs.Remote())
	}
}

// TestBodyObservedRequiresExactlyTheWholeFile: the body answers its digest
// only for the declared size and only once the whole file was delivered
// THROUGH THE BODY — before that, after a Close that cut the pass, and for
// any other size it answers nothing. After a complete pass the answer
// survives Close.
func TestBodyObservedRequiresExactlyTheWholeFile(t *testing.T) {
	fx := buildFixture(t, 12)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	size := specs[target].Length

	// Cut short: half the file, then Close.
	body, err := a.OpenBody(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	if body.Origin() != bridgeRequest(fx).Origin {
		t.Fatalf("origin=%+v, want the admitted file's identity", body.Origin())
	}
	if _, err := io.ReadFull(body, make([]byte, size/2)); err != nil {
		t.Fatal(err)
	}
	if d, ok := body.Observed(size); ok || d != "" {
		t.Fatalf("a half-delivered pass observed %q", d)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if d, ok := body.Observed(size); ok || d != "" {
		t.Fatalf("a pass cut by Close observed %q", d)
	}
	if body.SourceError() != nil {
		t.Fatalf("a pass cut by Close reports a source failure: %v", body.SourceError())
	}
	if budget.InUse() != 0 {
		t.Fatalf("budget holds %d after Close", budget.InUse())
	}

	// Whole file through the body itself.
	body, err = a.OpenBody(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, targetBytes(fx)) {
		t.Fatalf("the body delivered %d bytes that differ from the file", len(data))
	}
	for _, wrong := range []int64{size - 1, size + 1, 0} {
		if d, ok := body.Observed(wrong); ok || d != "" {
			t.Fatalf("Observed(%d) of a %d-byte pass answered %q", wrong, size, d)
		}
	}
	d, ok := body.Observed(size)
	if !ok || d != fx.SHA256[target] {
		t.Fatalf("Observed=%q ok=%v, want the fixture oracle %q", d, ok, fx.SHA256[target])
	}
	// Asked again and after Close: the same answer, never another.
	if d2, ok2 := body.Observed(size); !ok2 || d2 != d {
		t.Fatalf("second Observed=%q ok=%v, want %q", d2, ok2, d)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if d2, ok2 := body.Observed(size); !ok2 || d2 != d {
		t.Fatalf("Observed after Close=%q ok=%v, want the captured %q", d2, ok2, d)
	}
	// Every read after Close is refused, and the body still answers only
	// for the exact size.
	if _, err := body.Read(make([]byte, 1)); !errors.Is(err, publicationstream.ErrClosed) {
		t.Fatalf("read after Close: %v", err)
	}
	if _, ok := body.Observed(size + 1); ok {
		t.Fatal("Observed for another size answered after Close")
	}
}

// TestBodyExposesNoWayAroundItsBoundary: the only exported ways into a Body
// are Read (the boundary), Close, Observed, SourceError and Origin. There is
// deliberately NO accessor for the Reader behind it: a cursor handle would
// let a caller drain the pass without the body counting the bytes, and
// Observed would then answer for bytes that never crossed the boundary.
// The resume pair (#350) is the one deliberate exception, and it hands out
// no bytes: Checkpoint copies the pass's hash state, and ResumeAt — only on
// a body that delivered nothing — counts a checkpoint's prefix as delivered,
// a prefix an earlier pass over the same origin hashed and that the exact
// readback still checks.
func TestBodyExposesNoWayAroundItsBoundary(t *testing.T) {
	typ := reflect.TypeOf(&Body{})
	var exported []string
	for i := 0; i < typ.NumMethod(); i++ {
		exported = append(exported, typ.Method(i).Name)
	}
	sort.Strings(exported)
	want := []string{"Checkpoint", "Close", "Observed", "Origin", "Read", "ResumeAt", "SourceError"}
	if strings.Join(exported, ",") != strings.Join(want, ",") {
		t.Fatalf("*Body exports %v, want exactly %v (no cursor accessor, no transforming wrapper)", exported, want)
	}
	var _ publicationintent.ProvenBody = (*Body)(nil)
}

// TestBodyBindsTheStagerTupleToTheAdmittedSource: a stager binding that is
// not the admitted tuple is refused before the pass is opened; a body
// opened over another Admitted (another approved identity) carries that
// other origin, never the first's.
func TestBodyBindsTheStagerTupleToTheAdmittedSource(t *testing.T) {
	fx := buildFixture(t, 13)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Admit(fx.Metainfo, fx.InfoHash, 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	stager := &bridgeStager{admitted: a, source: s, budget: NewMemoryBudget(0)}
	_, err = stager.OpenProvenBody(context.Background(), "node-pieces", "/disposable/staging/part-b.bin", "asset-logical-1", "another-version")
	if !errors.Is(err, publicationintent.ErrSourceMismatch) || stager.opens != 0 {
		t.Fatalf("err=%v opens=%d, want the stager's refusal before the pass", err, stager.opens)
	}
	_, err = publicationintent.UploadObserved(context.Background(), newCaptureProvider(), stager, bridgeRequest(fx), nil, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	b1, err := a.OpenBody(context.Background(), s, NewMemoryBudget(0))
	if err != nil {
		t.Fatal(err)
	}
	defer b1.Close()
	if b1.Origin() != bridgeRequest(fx).Origin {
		t.Fatalf("origin=%+v, want the admitted file's identity", b1.Origin())
	}
	if b2, err := other.OpenBody(context.Background(), s, NewMemoryBudget(0)); !errors.Is(err, publicationstream.ErrBusy) {
		if b2 != nil {
			b2.Close()
		}
		t.Fatalf("a second body while the first holds the slot: err=%v, want ErrBusy", err)
	}
	b1.Close()
	b2, err := other.OpenBody(context.Background(), s, NewMemoryBudget(0))
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	if b2.Origin().InfoHash != bridgeRequest(fx).Origin.InfoHash || b2.Origin().FileIndex != 0 || b2.Origin().Offset != fx.Offset[0] || b2.Origin().Length != specs[0].Length {
		t.Fatalf("other admitted file's origin=%+v, want file 0 of the same torrent with its own geometry", b2.Origin())
	}
	if _, err := a.OpenBody(context.Background(), nil, NewMemoryBudget(0)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil source: err=%v, want ErrInvalid", err)
	}
	if _, err := a.OpenBody(nil, s, NewMemoryBudget(0)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx: err=%v, want ErrInvalid", err)
	}
	var nilAdmitted *Admitted
	if _, err := nilAdmitted.OpenBody(context.Background(), s, NewMemoryBudget(0)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil admitted: err=%v, want ErrInvalid", err)
	}
}
