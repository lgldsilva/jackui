package push

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// browserKeys fabricates a valid browser-side subscription key pair: p256dh is
// an uncompressed P-256 public key and auth a 16-byte secret — webpush-go
// encrypts against them before any HTTP happens, so they must be real.
func browserKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authBytes := make([]byte, 16)
	if _, err := rand.Read(authBytes); err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(priv.PublicKey().Bytes()), enc.EncodeToString(authBytes)
}

func newTestSender(t *testing.T) (*Sender, *Store) {
	t.Helper()
	s := newTestStore(t)
	sender, err := NewSender(s)
	if err != nil {
		t.Fatal(err)
	}
	// The endpoint SSRF guard would (correctly) refuse every httptest URL —
	// they are loopback http doubles for the push service. Disable it here;
	// the guard itself is covered by TestSendOne_SkipsNonPublicEndpoint and
	// the ValidateEndpoint tests.
	sender.endpointGuard = nil
	return sender, s
}

func TestNotifyUser_WritesFeedWithoutSubscriptions(t *testing.T) {
	sender, store := newTestSender(t)
	if sender.PublicKey() == "" {
		t.Fatal("expected a VAPID public key")
	}
	if err := sender.NotifyUser(context.Background(), 1, "Title", "body", "magnet:x"); err != nil {
		t.Fatal(err)
	}
	items, _ := store.Notifications(context.Background(), 1, 10)
	if len(items) != 1 || items[0].Title != "Title" || items[0].Magnet != "magnet:x" {
		t.Fatalf("feed mismatch: %+v", items)
	}
}

func TestNotifyUser_DeliversToEndpointAndDropsGone(t *testing.T) {
	sender, store := newTestSender(t)
	var delivered atomic.Int32
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer okSrv.Close()
	goneSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer goneSrv.Close()

	p256dh, auth := browserKeys(t)
	if err := store.Subscribe(context.Background(), 1, okSrv.URL, p256dh, auth); err != nil {
		t.Fatal(err)
	}
	if err := store.Subscribe(context.Background(), 1, goneSrv.URL, p256dh, auth); err != nil {
		t.Fatal(err)
	}

	if err := sender.NotifyUser(context.Background(), 1, "Hit", "5 seeders", "magnet:y"); err != nil {
		t.Fatal(err)
	}
	if delivered.Load() != 1 {
		t.Fatalf("expected 1 delivery to the live endpoint, got %d", delivered.Load())
	}
	subs, _ := store.SubscriptionsFor(context.Background(), 1)
	if len(subs) != 1 || subs[0].Endpoint != okSrv.URL {
		t.Fatalf("gone endpoint should be dropped, kept %+v", subs)
	}
}

func TestNewSender_ErrorOnClosedStore(t *testing.T) {
	pool := dbtest.NewDB(t)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	pool.Close() // Store.Close is a no-op; close the pool to force the error
	if _, err := NewSender(s); err == nil {
		t.Fatal("NewSender on closed store should error")
	}
}

func TestSendOne_TransportErrorAndServerError(t *testing.T) {
	sender, store := newTestSender(t)
	p256dh, auth := browserKeys(t)
	// Unreachable endpoint → transport error path (just logs).
	_ = store.Subscribe(context.Background(), 1, "http://127.0.0.1:1/unreachable", p256dh, auth)
	// 500 from the push service → logged, subscription kept.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	_ = store.Subscribe(context.Background(), 1, errSrv.URL, p256dh, auth)

	if err := sender.NotifyUser(context.Background(), 1, "T", "b", ""); err != nil {
		t.Fatal(err)
	}
	subs, _ := store.SubscriptionsFor(context.Background(), 1)
	if len(subs) != 2 {
		t.Fatalf("non-410 failures must keep subscriptions, got %d", len(subs))
	}
}

// Whoever holds the endpoint can push to that browser. Short ones (ntfy,
// UnifiedPush) fit whole in a truncated log line.
func TestSendOne_LogHidesTheEndpoint(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer refusing.Close()
	p256dh, auth := browserKeys(t)
	private, public, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	blocked := func(string) error { return errors.New("not a public address") }
	for name, tc := range map[string]struct {
		endpoint, want string
		guard          func(string) error
	}{
		"short":   {"http://127.0.0.1:1/upSECRET?up=1", "connection refused", nil},
		"long":    {"http://127.0.0.1:1/" + strings.Repeat("a", 60) + "SECRET", "connection refused", nil},
		"status":  {refusing.URL + "/upSECRET", "500", nil},
		"blocked": {"https://10.0.0.1/upSECRET", "not a public address", blocked},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			log.SetOutput(&out)
			defer log.SetOutput(os.Stderr)
			s := &Sender{publicKey: public, privateKey: private, endpointGuard: tc.guard}
			s.sendOne(context.Background(), Subscription{Endpoint: tc.endpoint, P256dh: p256dh, Auth: auth}, []byte("{}"))
			if got := out.String(); strings.Contains(got, "SECRET") || !strings.Contains(got, tc.want) {
				t.Errorf("log = %q, want %q without the endpoint", got, tc.want)
			}
		})
	}
}

type redirectTransport struct{ requests int }

func (rt *redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.requests++
	resp := &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), Body: http.NoBody, Request: req}
	if rt.requests == 1 {
		resp.StatusCode = http.StatusTemporaryRedirect
		resp.Header.Set("Location", "https://other.invalid/next")
	}
	return resp, nil
}

func TestPushTransport(t *testing.T) {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	key, auth := browserKeys(t)
	fake := &redirectTransport{}
	prev := http.DefaultTransport
	http.DefaultTransport = fake
	defer func() { http.DefaultTransport = prev }()
	s := &Sender{publicKey: pub, privateKey: priv}
	sub := Subscription{Endpoint: "https://push.invalid/test", P256dh: key, Auth: auth}
	s.sendOne(t.Context(), sub, []byte("{}"))
	if fake.requests != 1 {
		t.Errorf("followed redirect: %d requests", fake.requests)
	}
	fake.requests = 0
	// A successful preflight must not let the default transport choose the connection.
	s.endpointGuard = func(string) error { return nil }
	sub.Endpoint = "https://127.0.0.1/test"
	s.sendOne(t.Context(), sub, []byte("{}"))
	if fake.requests != 0 {
		t.Errorf("unguarded transport used after preflight")
	}
}

func TestCommittedPushOwnershipError(t *testing.T) {
	const endpoint = "https://example.invalid/private-subscription"
	db := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "SELECT user_id, endpoint", Rows: [][]any{{7, endpoint, "", ""}}},
		dbtest.QueryResult{Match: "SELECT EXISTS", Err: errors.New("lookup unavailable")})
	store, err := New(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(prev)
	s := Sender{store: store}
	if err := s.SendCommitted(t.Context(), 7, "title", "body", "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ownership") || strings.Contains(out.String(), endpoint) {
		t.Fatalf("missing or unsafe ownership diagnostic: %q", out.String())
	}
}
