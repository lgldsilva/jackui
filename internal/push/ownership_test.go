package push

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const testEndpoint = "https://push/browser"

func endpointID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])
}

func mustSubscribe(t *testing.T, s *Store, userID int, endpoint, p256dh, auth string) {
	t.Helper()
	if err := s.Subscribe(context.Background(), userID, endpoint, p256dh, auth); err != nil {
		t.Fatalf("Subscribe(user %d, %s): %v", userID, endpoint, err)
	}
}

func assertOwner(t *testing.T, s *Store, userID int, endpoint string, want bool) {
	t.Helper()
	got, err := s.Owns(context.Background(), userID, endpoint)
	if err != nil || got != want {
		t.Fatalf("Owns(user %d, %s) = %v, %v; want %v", userID, endpoint, got, err, want)
	}
	byID, err := s.OwnsID(context.Background(), userID, endpointID(endpoint))
	if err != nil || byID != want {
		t.Fatalf("OwnsID(user %d, %s) = %v, %v; want %v", userID, endpoint, byID, err, want)
	}
}

func TestSubscribe_KnowingTheEndpointIsNotEnoughToTakeIt(t *testing.T) {
	s := newTestStore(t)
	mustSubscribe(t, s, 1, testEndpoint, "p", "a")
	for _, keys := range [][2]string{{"p2", "a2"}, {"p", "a2"}, {"p2", "a"}} {
		if err := s.Subscribe(context.Background(), 2, testEndpoint, keys[0], keys[1]); !errors.Is(err, ErrEndpointTaken) {
			t.Fatalf("takeover with keys %v: err = %v, want ErrEndpointTaken", keys, err)
		}
	}
	assertOwner(t, s, 1, testEndpoint, true)
	assertOwner(t, s, 2, testEndpoint, false)
	subs, err := s.SubscriptionsFor(context.Background(), 1)
	if err != nil || len(subs) != 1 || subs[0].P256dh != "p" || subs[0].Auth != "a" {
		t.Fatalf("owner's keys changed: %+v, %v", subs, err)
	}
	// The owner may still refresh their own keys.
	mustSubscribe(t, s, 1, testEndpoint, "p3", "a3")
}

func TestSubscribe_SameBrowserMovesToTheSecondPersonOnly(t *testing.T) {
	s := newTestStore(t)
	mustSubscribe(t, s, 1, testEndpoint, "p", "a")
	mustSubscribe(t, s, 2, testEndpoint, "p", "a")
	assertOwner(t, s, 1, testEndpoint, false)
	assertOwner(t, s, 2, testEndpoint, true)
}

func TestRelease_NeedsTheWholeSubscriptionAndSparesOtherDevices(t *testing.T) {
	s := newTestStore(t)
	mustSubscribe(t, s, 1, testEndpoint, "p", "a")
	mustSubscribe(t, s, 1, "https://push/phone", "pp", "aa")
	for _, keys := range [][2]string{{"", ""}, {"p", "x"}, {"x", "a"}, {"pp", "aa"}} {
		if err := s.Release(context.Background(), testEndpoint, keys[0], keys[1]); err != nil {
			t.Fatal(err)
		}
		assertOwner(t, s, 1, testEndpoint, true)
	}
	if err := s.Release(context.Background(), testEndpoint, "p", "a"); err != nil {
		t.Fatal(err)
	}
	assertOwner(t, s, 1, testEndpoint, false)
	assertOwner(t, s, 1, "https://push/phone", true)
}

// A browser that changes hands while a fan-out is under way must not get the
// rest of it: the list was read when it still belonged to the first person.
func TestNotifyUser_SkipsBrowserThatChangedHandsMidSend(t *testing.T) {
	sender, store := newTestSender(t)
	p1, a1 := browserKeys(t)
	p2, a2 := browserKeys(t)
	var secondHits atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := store.Subscribe(context.Background(), 2, second.URL, p2, a2); err != nil {
			t.Errorf("hand over: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer first.Close()
	mustSubscribe(t, store, 1, first.URL, p1, a1)
	mustSubscribe(t, store, 1, second.URL, p2, a2)

	if err := sender.NotifyUser(context.Background(), 1, "private pack", "b", ""); err != nil {
		t.Fatal(err)
	}
	if n := secondHits.Load(); n != 0 {
		t.Fatalf("user 1's notification reached user 2's browser %d time(s)", n)
	}
}
