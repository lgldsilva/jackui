package publicationdrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// rangeDrive serves one pinned object. answer, when set, replaces the media
// response.
type rangeDrive struct {
	object []byte
	ranges []string
	answer http.HandlerFunc
}

func newRangeProvider(t *testing.T, d *rangeDrive) *Provider {
	t.Helper()
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	return rangeProvider(srv.Client(), srv.URL)
}

func (d *rangeDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/about":
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
	case r.URL.Path == "/files/file-1":
		_, _ = fmt.Fprintf(w, `{"id":"file-1","size":"%d","headRevisionId":"r1","parents":["folder-id"]}`, len(d.object))
	case r.URL.Path == "/files/file-1/revisions/r1" && r.URL.Query().Get("alt") == "media":
		d.ranges = append(d.ranges, r.Header.Get("Range"))
		if d.answer != nil {
			d.answer(w, r)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(d.object))
	case r.URL.Path == "/files/file-1/revisions/r1":
		_, _ = fmt.Fprintf(w, `{"id":"r1","size":"%d","keepForever":true}`, len(d.object))
	default:
		http.NotFound(w, r)
	}
}

func rangeProvider(client *http.Client, base string) *Provider {
	return &Provider{Client: client, BaseURL: base, Token: "t", AllowLoopbackHTTP: true, DestinationGuard: fixtureDestinationGuard{},
		State: &memoryState{destinations: map[string]string{"acct\x00file-1": "dest"}}}
}

func randomBytes(n int) []byte {
	rng := rand.New(rand.NewPCG(uint64(n), 3))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

var published = Published{Account: "acct", Destination: "dest", ObjectID: "file-1", Version: "r1"}

func encryptedDest(yes bool) func(context.Context, string, string) (bool, error) {
	return func(context.Context, string, string) (bool, error) { return yes, nil }
}

func readPlainAt(p *CryptProvider, offset int64) ([]byte, error) {
	rc, err := p.OpenPlainAt(context.Background(), published, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

func TestOpenPlainAtReadsTheSameBytesFromAnyOffset(t *testing.T) {
	c, err := drivecrypt.New("password", "salt")
	if err != nil {
		t.Fatal(err)
	}
	plain := randomBytes(2*drivecrypt.BlockSize + 5)
	sealed, err := io.ReadAll(c.EncryptReader(bytes.NewReader(plain), drivecrypt.DeriveNonce(c, "k"), int64(len(plain))))
	if err != nil {
		t.Fatal(err)
	}
	for name, object := range map[string][]byte{"plain": plain, "encrypted": sealed} {
		p := &CryptProvider{UploadProvider: newRangeProvider(t, &rangeDrive{object: object}), Cipher: c, Encrypted: encryptedDest(name == "encrypted")}
		for _, off := range []int64{0, 1, int64(drivecrypt.HeaderSize), 65535, 65536, 65537, int64(len(plain)) - 1} {
			got, err := readPlainAt(p, off)
			if err != nil || !bytes.Equal(got, plain[off:]) {
				t.Errorf("%s at %d: %d bytes, err %v; want %d equal bytes", name, off, len(got), err, len(plain[off:]))
			}
		}
	}
}

func TestOpenPlainAtReadsSmallObjects(t *testing.T) {
	for _, object := range []string{"", "a", "short"} {
		p := &CryptProvider{UploadProvider: newRangeProvider(t, &rangeDrive{object: []byte(object)}), Encrypted: encryptedDest(false)}
		if got, err := readPlainAt(p, 0); err != nil || string(got) != object {
			t.Errorf("%q: got %q, err %v", object, got, err)
		}
	}
}

func TestOpenPlainAtNeverHandsOutCiphertext(t *testing.T) {
	d := &rangeDrive{object: append([]byte(cryptMagic), randomBytes(200)...)}
	p := &CryptProvider{UploadProvider: newRangeProvider(t, d), Encrypted: encryptedDest(true)}
	for _, off := range []int64{0, 50} {
		if got, err := readPlainAt(p, off); !errors.Is(err, ErrCryptKeyMissing) || len(got) != 0 {
			t.Errorf("offset %d without the password: %d bytes, err %v", off, len(got), err)
		}
	}
}

func TestOpenVersionAtChecksTheAnswer(t *testing.T) {
	whole := func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "0123456789") }
	for name, tc := range map[string]struct {
		answer  http.HandlerFunc
		discard int64
		want    string
		fails   bool
	}{
		"range honoured":   {want: "456789", discard: 1 << 20},
		"range ignored":    {answer: whole, want: "456789", discard: 1 << 20},
		"ignored, too far": {answer: whole, fails: true, discard: 3},
		"another range": {fails: true, answer: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", "bytes 0-9/10")
			w.WriteHeader(206)
		}},
		"refused":              {fails: true, answer: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }},
		"shorter than claimed": {fails: true, discard: 1 << 20, answer: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "01") }},
	} {
		t.Run(name, func(t *testing.T) {
			old := maxDiscard
			maxDiscard = tc.discard
			defer func() { maxDiscard = old }()
			d := &rangeDrive{object: []byte("0123456789"), answer: tc.answer}
			rc, err := newRangeProvider(t, d).OpenVersionAt(context.Background(), "acct", "file-1", "r1", 4)
			if strings.Join(d.ranges, ",") != "bytes=4-" {
				t.Errorf("asked for %v", d.ranges)
			}
			if tc.fails {
				if err == nil {
					_ = rc.Close()
					t.Fatal("accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rc.Close() }()
			if got, err := io.ReadAll(rc); err != nil || string(got) != tc.want {
				t.Errorf("got %q, err %v", got, err)
			}
		})
	}
}

func TestOpenPlainAtRefusesWhatItCannotRead(t *testing.T) {
	if _, err := (&CryptProvider{UploadProvider: &memDrive{}}).OpenPlainAt(context.Background(), published, 0); !errors.Is(err, ErrUnsupported) {
		t.Errorf("a provider without ranges: %v", err)
	}
	p := &CryptProvider{UploadProvider: newRangeProvider(t, &rangeDrive{object: []byte("x")}), Encrypted: encryptedDest(false)}
	if _, err := readPlainAt(p, -1); !errors.Is(err, ErrUnsupported) {
		t.Errorf("negative offset: %v", err)
	}
	other := published
	other.Account = "someone-else"
	p.UploadProvider.(*Provider).State.(*memoryState).destinations["someone-else\x00file-1"] = "dest"
	if _, err := p.OpenPlainAt(context.Background(), other, 0); !errors.Is(err, publicationintent.ErrAccountMismatch) {
		t.Errorf("another account: %v", err)
	}
	p.Encrypted = func(context.Context, string, string) (bool, error) { return false, ErrDestinationUnknown }
	if _, err := readPlainAt(p, 0); !errors.Is(err, ErrDestinationUnknown) {
		t.Errorf("unknown destination: %v", err)
	}
	c, err := drivecrypt.New("password", "salt")
	if err != nil {
		t.Fatal(err)
	}
	p.Encrypted, p.Cipher = encryptedDest(true), c
	if _, err := readPlainAt(p, 0); err == nil {
		t.Error("an object shorter than the header accepted")
	}
}

// Drive failing between the header and the content, and a damaged header.
func TestOpenPlainAtReportsAFailureHalfWay(t *testing.T) {
	c, err := drivecrypt.New("password", "salt")
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }
	d := &rangeDrive{object: bytes.Repeat([]byte("not encrypted "), 20000), answer: refuse}
	p := &CryptProvider{UploadProvider: newRangeProvider(t, d), Cipher: c, Encrypted: encryptedDest(true)}
	if _, err := readPlainAt(p, 0); err == nil {
		t.Error("a refused header accepted")
	}
	d.answer = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			refuse(w, r)
			return
		}
		_, _ = w.Write(d.object)
	}
	if _, err := readPlainAt(p, 100000); err == nil {
		t.Error("a refused content accepted")
	}
	d.answer = nil
	if _, err := readPlainAt(p, 0); !errors.Is(err, drivecrypt.ErrNotEncrypted) {
		t.Errorf("a plain object in an encrypted destination: %v", err)
	}
}

// A person pauses, Drive's connection dies, and the file goes on where it was,
// in the middle of an encrypted block too.
func TestAStalledDownloadGoesOnWhereItStopped(t *testing.T) {
	c, err := drivecrypt.New("password", "salt")
	if err != nil {
		t.Fatal(err)
	}
	plain := randomBytes(300000)
	sealed, err := io.ReadAll(c.EncryptReader(bytes.NewReader(plain), drivecrypt.DeriveNonce(c, "k"), int64(len(plain))))
	if err != nil {
		t.Fatal(err)
	}
	for name, object := range map[string][]byte{"plain": plain, "encrypted": sealed} {
		t.Run(name, func(t *testing.T) {
			d := &rangeDrive{object: object}
			var stalls atomic.Int32
			d.answer = func(w http.ResponseWriter, r *http.Request) {
				if stalls.Add(1) > 1 {
					http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(object))
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(object)))
				_, _ = w.Write(object[:150001])
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
			inner := newRangeProvider(t, d)
			inner.StreamIdleTimeout = 150 * time.Millisecond
			p := &CryptProvider{UploadProvider: inner, Cipher: c, Encrypted: encryptedDest(name == "encrypted")}
			r := &ResumingReader{Ctx: t.Context(), Size: int64(len(plain)), Authorize: func(context.Context) error { return nil },
				Open: func(ctx context.Context, offset int64) (io.ReadCloser, error) {
					return p.OpenPlainAt(ctx, published, offset)
				}}
			defer func() { _ = r.Close() }()
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("%d of %d bytes, same=%v: %v", len(got), len(plain), bytes.Equal(got, plain), err)
			}
			if stalls.Load() < 2 || len(d.ranges) < 2 || d.ranges[len(d.ranges)-1] == "" {
				t.Fatalf("never resumed: ranges %q", d.ranges)
			}
		})
	}
}

// Recreating the destination as plain must not make the old sealed revision
// look like a successful download truncated to the publication's original size.
func TestRecreatedPlainDestination(t *testing.T) {
	const size = 100
	d := &rangeDrive{object: append([]byte(cryptMagic), randomBytes(int(drivecrypt.EncryptedSize(size))-len(cryptMagic))...)}
	client := &http.Client{Timeout: time.Second, Transport: observedRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		d.ServeHTTP(w, req)
		return w.Result(), nil
	})}
	p := &CryptProvider{UploadProvider: rangeProvider(client, "http://127.0.0.1"), Encrypted: encryptedDest(false)}
	for _, off := range []int64{0, 1, 60} {
		r := ResumingReader{Ctx: t.Context(), Size: size, Authorize: func(context.Context) error { return nil },
			Open: func(ctx context.Context, offset int64) (io.ReadCloser, error) {
				return p.OpenPlainAt(ctx, published, offset)
			}}
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if err := r.Start(); !errors.Is(err, drivecrypt.ErrCorrupt) {
			t.Errorf("offset %d: open = %v, want format mismatch before response", off, err)
		}
		_ = r.Close()
	}
}
