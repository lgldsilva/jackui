package push

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPayloadForDefaultsToWatchlist(t *testing.T) {
	var p payload
	if err := json.Unmarshal(payloadFor("t", "b", "m", ""), &p); err != nil || p.URL != "/watchlist" || p.Magnet != "m" {
		t.Fatalf("default payload %+v %v", p, err)
	}
	p = payload{}
	if err := json.Unmarshal(payloadFor("t", "b", "", "/downloads"), &p); err != nil || p.URL != "/downloads" || p.Magnet != "" {
		t.Fatalf("payload at %+v %v", p, err)
	}
}

func TestNotifyUserAtWritesFeedAndDelivers(t *testing.T) {
	sender, store := newTestSender(t)
	var delivered atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	p256dh, auth := browserKeys(t)
	if err := store.Subscribe(context.Background(), 1, srv.URL, p256dh, auth); err != nil {
		t.Fatal(err)
	}
	if err := sender.NotifyUserAt(context.Background(), 1, "Added", "Pack", "/downloads"); err != nil {
		t.Fatal(err)
	}
	items, _ := store.Notifications(context.Background(), 1, 10)
	if len(items) != 1 || items[0].Title != "Added" || items[0].Magnet != "" || delivered.Load() != 1 {
		t.Fatalf("feed %+v delivered %d", items, delivered.Load())
	}
}
