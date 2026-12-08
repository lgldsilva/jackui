package netguard

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeResolver map[string][]net.IPAddr

func (f fakeResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, errors.New("no such host")
}

func TestPublicURLHost(t *testing.T) {
	r := fakeResolver{
		"tracker.example":  {{IP: net.ParseIP("93.184.216.34")}},
		"lan.example":      {{IP: net.ParseIP("192.168.0.100")}},
		"mixed.example":    {{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("10.0.0.1")}},
		"localhost.direct": {{IP: net.ParseIP("127.0.0.1")}},
	}
	for raw, want := range map[string]bool{
		"udp://tracker.example:6969/announce":   true,
		"http://93.184.216.34:80/announce":      true,
		"http://192.168.0.100:8989/api":         false,
		"http://127.0.0.1:8989/announce":        false,
		"udp://[::1]:6969":                      false,
		"http://lan.example/announce":           false,
		"http://mixed.example/announce":         false,
		"http://localhost.direct/announce":      false,
		"http://unknown.example/announce":       false,
		"wss://tracker.example/announce":        true,
		"not a url":                             false,
		"http:///announce":                      false,
		"http://100.64.0.1/announce":            false,
		"http://[fc00::1]/announce":             false,
		"https://tracker.example:443/announce?": true,
	} {
		if got := PublicURLHost(context.Background(), r, raw); got != want {
			t.Errorf("PublicURLHost(%q)=%t, want %t", raw, got, want)
		}
	}
}

func TestPublicURLsKeepsOrderCapsAndRunsConcurrently(t *testing.T) {
	urls := make([]string, 0, 100)
	for i := range 100 {
		urls = append(urls, "http://t"+string(rune('a'+i%26))+".example/"+string(rune('0'+i%10)))
	}
	var mu sync.Mutex
	inFlight, peak, calls := 0, 0, 0
	release := make(chan struct{})
	go func() { time.Sleep(50 * time.Millisecond); close(release) }()
	got := PublicURLs(context.Background(), urls, func(_ context.Context, u string) bool {
		mu.Lock()
		calls++
		inFlight++
		peak = max(peak, inFlight)
		mu.Unlock()
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		return u != urls[1]
	})
	if calls != MaxCheckedURLs || peak < 2 {
		t.Fatalf("calls=%d peak=%d, want %d calls run concurrently", calls, peak, MaxCheckedURLs)
	}
	if len(got) != MaxCheckedURLs-1 || got[0] != urls[0] || got[1] != urls[2] {
		t.Fatalf("got %v", got[:3])
	}
}
