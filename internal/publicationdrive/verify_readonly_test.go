package publicationdrive

// Tests for the READ-ONLY VERIFY ADAPTER (TestReadOnlyVerify*): the
// publicationverify.Provider a readback executes through. The fake Drive
// HTTP server serves a pinned revision's bytes read-only; any non-GET
// (write) request fails the test outright, proving the adapter drives no
// mutation. The adapter refuses any identity or version outside its binding
// BEFORE any HTTP request (asserted with a request counter), and a
// publicationverify.Verify of matching bytes returns the ephemeral verdict
// while tampered bytes fail with ErrDigestMismatch. No PostgreSQL here: the
// adapter is a pure HTTP fence over Provider.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// readonlyDriveFixture serves one file with one retained revision over the
// Drive v3 surface Lookup/OpenVersion need. content is served for the media
// GET, so a test can tamper it independently of the metadata. writes
// non-GET requests with 405 and flags the test: the adapter must never write.
type readonlyDriveFixture struct {
	t                             *testing.T
	content                       []byte
	gets, posts, patches, deletes atomic.Int64
	puts                          atomic.Int64
}

// counts reports the method tally the ephemeral-verdict tests assert on:
// only GETs may ever reach Drive during a readback.
func (f *readonlyDriveFixture) counts() (gets, writes int64) {
	gets = f.gets.Load()
	writes = f.posts.Load() + f.patches.Load() + f.puts.Load() + f.deletes.Load()
	return gets, writes
}

// assertOnlyGets fails the test unless Drive saw ONLY GETs so far.
func (f *readonlyDriveFixture) assertOnlyGets() {
	f.t.Helper()
	if g, w := f.counts(); w != 0 {
		f.t.Fatalf("Drive saw %d write request(s) (GET=%d): the readback path mutated the provider", w, g)
	}
}

func (f *readonlyDriveFixture) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		switch r.Method {
		case http.MethodPost:
			f.posts.Add(1)
		case http.MethodPatch:
			f.patches.Add(1)
		case http.MethodPut:
			f.puts.Add(1)
		case http.MethodDelete:
			f.deletes.Add(1)
		}
		f.t.Errorf("write request reached Drive: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	f.gets.Add(1)
	switch {
	case r.URL.Path == "/about":
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"drive-fixture@example.invalid"}}`)
	case r.URL.Path == "/files/readback-file-id":
		_, _ = io.WriteString(w, `{"id":"readback-file-id","size":"`+itoa(int64(len(f.content)))+`","mimeType":"application/octet-stream","headRevisionId":"rev-readback-1","parents":["folder-id"]}`)
	case r.URL.Path == "/files/readback-file-id/revisions/rev-readback-1" && r.URL.Query().Get("alt") == "media":
		_, _ = w.Write(f.content)
	case r.URL.Path == "/files/readback-file-id/revisions/rev-readback-1":
		_, _ = io.WriteString(w, `{"id":"rev-readback-1","size":"`+itoa(int64(len(f.content)))+`","keepForever":true}`)
	default:
		http.NotFound(w, r)
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func newReadonlyDrive(t *testing.T, content []byte) (*httptest.Server, *readonlyDriveFixture) {
	t.Helper()
	f := &readonlyDriveFixture{t: t, content: content}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return srv, f
}

func readonlyProvider(srv *httptest.Server) *Provider {
	state := &memoryState{destinations: map[string]string{}}
	state.destinations["drive-fixture@example.invalid\x00readback-file-id"] = "dest-library"
	// EnableWrites:false — the PRODUCTION READ PROFILE. Lookup/OpenVersion do
	// not consult the flag, so the whole readback must work against a provider
	// whose write surface is disabled.
	return &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token",
		State: state, AllowLoopbackHTTP: true, EnableWrites: false, DestinationGuard: fixtureDestinationGuard{}}
}

func readonlyContent(t *testing.T, size int64) []byte {
	t.Helper()
	content := bytes.Repeat([]byte{0x3C}, int(size))
	return content
}

func readonlyExpectation(t *testing.T, content []byte) publicationverify.Expectation {
	t.Helper()
	sum := sha256.Sum256(content)
	return publicationverify.Expectation{AccountID: "drive-fixture@example.invalid", ObjectID: "readback-file-id",
		Version: "rev-readback-1", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

func TestReadOnlyVerifyAdapterRunsEphemeralVerdict(t *testing.T) {
	content := readonlyContent(t, 4096)
	srv, f := newReadonlyDrive(t, content)
	p := readonlyProvider(srv)
	expected := readonlyExpectation(t, content)
	adapter, err := NewReadOnlyVerify(p, expected)
	if err != nil {
		t.Fatal(err)
	}
	// The adapter is a publicationverify.Provider usable by Verify directly.
	var _ publicationverify.Provider = adapter

	result, err := publicationverify.Verify(context.Background(), adapter, expected)
	if err != nil {
		t.Fatal(err)
	}
	if result != (publicationverify.Result{AccountID: expected.AccountID, ObjectID: expected.ObjectID,
		Version: expected.Version, Size: expected.Size, SHA256: expected.SHA256}) {
		t.Fatalf("verdict=%+v", result)
	}
	// Method tally: the readback drove ONLY GETs — no PATCH keepForever, no
	// POST/PUT/DELETE, ever (Lookup/OpenVersion are GET-only; pinRevision's
	// PATCH lives on the write paths, never on this one).
	gets, writes := f.counts()
	if writes != 0 {
		t.Fatalf("Drive saw %d write request(s): the readback is not read-only", writes)
	}
	if gets == 0 {
		t.Fatal("Drive saw no GETs: the readback never touched the provider")
	}
	t.Logf("drive method tally: GET=%d POST=0 PATCH=0 PUT=0 DELETE=0", gets)
}

func TestReadOnlyVerifyAdapterTamperedBytesFailWithDigestMismatch(t *testing.T) {
	content := readonlyContent(t, 4096)
	expected := readonlyExpectation(t, content)
	// Same metadata, different bytes: the verdict must fail closed.
	srv, f := newReadonlyDrive(t, bytes.Repeat([]byte{0x99}, len(content)))
	adapter, err := NewReadOnlyVerify(readonlyProvider(srv), expected)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publicationverify.Verify(context.Background(), adapter, expected); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("err=%v want ErrDigestMismatch", err)
	}
	gets, writes := f.counts()
	if writes != 0 {
		t.Fatalf("Drive saw %d write request(s)", writes)
	}
	t.Logf("drive method tally (tampered): GET=%d POST=0 PATCH=0 PUT=0 DELETE=0", gets)
	f.assertOnlyGets()
}

func TestReadOnlyVerifyAdapterRefusesOutsideBindingBeforeAnyRequest(t *testing.T) {
	content := readonlyContent(t, 128)
	srv, f := newReadonlyDrive(t, content)
	p := readonlyProvider(srv)
	expected := readonlyExpectation(t, content)
	adapter, err := NewReadOnlyVerify(p, expected)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := adapter.Lookup(ctx, expected.AccountID, "other-object"); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("foreign object: err=%v want ErrReadbackBinding", err)
	}
	if _, err := adapter.Lookup(ctx, "other-account", expected.ObjectID); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("foreign account: err=%v want ErrReadbackBinding", err)
	}
	if _, err := adapter.OpenVersion(ctx, expected.AccountID, expected.ObjectID, "other-revision"); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("foreign revision: err=%v want ErrReadbackBinding", err)
	}
	if _, err := adapter.OpenVersion(ctx, expected.AccountID, "other-object", expected.Version); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("foreign object revision: err=%v want ErrReadbackBinding", err)
	}
	if n := f.gets.Load(); n != 0 {
		t.Fatalf("%d requests reached Drive; refusals must happen before any I/O", n)
	}
	if _, w := f.counts(); w != 0 {
		t.Fatalf("Drive saw %d write request(s)", w)
	}
}

func TestReadOnlyVerifyAdapterNilAndEmptyRefused(t *testing.T) {
	expected := readonlyExpectation(t, readonlyContent(t, 16))
	if _, err := NewReadOnlyVerify(nil, expected); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("nil provider: err=%v want ErrReadbackBinding", err)
	}
	srv, _ := newReadonlyDrive(t, readonlyContent(t, 16))
	p := readonlyProvider(srv)
	for _, bad := range []publicationverify.Expectation{
		{},
		{ObjectID: expected.ObjectID, Version: expected.Version},
		{AccountID: expected.AccountID, Version: expected.Version},
		{AccountID: expected.AccountID, ObjectID: expected.ObjectID},
	} {
		if _, err := NewReadOnlyVerify(p, bad); !errors.Is(err, ErrReadbackBinding) {
			t.Fatalf("binding %+v: err=%v want ErrReadbackBinding", bad, err)
		}
	}
	// Zero-value adapters and nil receivers are unusable, not panics.
	var zero *ReadOnlyVerify
	if _, err := zero.Lookup(context.Background(), expected.AccountID, expected.ObjectID); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("nil adapter Lookup: err=%v want ErrReadbackBinding", err)
	}
	if _, err := zero.OpenVersion(context.Background(), expected.AccountID, expected.ObjectID, expected.Version); !errors.Is(err, ErrReadbackBinding) {
		t.Fatalf("nil adapter OpenVersion: err=%v want ErrReadbackBinding", err)
	}
	empty, err := NewReadOnlyVerify(p, expected)
	if err != nil {
		t.Fatal(err)
	}
	_ = empty
	if !strings.Contains(ErrReadbackBinding.Error(), "readback") {
		t.Fatalf("sentinel text=%q", ErrReadbackBinding.Error())
	}
}
