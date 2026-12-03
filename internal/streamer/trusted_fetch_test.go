package streamer

import (
	"reflect"
	"testing"
)

func TestTrustedFetchAddrsComposesJackettAndExtras(t *testing.T) {
	s := &Streamer{cfg: Config{JackettAddr: "localhost:9117", TrustedFetchAddrs: []string{"nas.lan:8080"}}}
	if got, want := s.TrustedFetchAddrs(), []string{"localhost:9117", "nas.lan:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("TrustedFetchAddrs() = %q, want %q", got, want)
	}

	// A runtime Jackett change is picked up by the next call.
	s.UpdateJackett("http://jackett.lan:9118", "key")
	if got, want := s.TrustedFetchAddrs(), []string{"jackett.lan:9118", "nas.lan:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after UpdateJackett: %q, want %q", got, want)
	}

	// The result is a copy: callers can't mutate the streamer's list.
	got := s.TrustedFetchAddrs()
	got[1] = "evil.lan:1"
	if s.cfg.TrustedFetchAddrs[0] != "nas.lan:8080" {
		t.Fatal("TrustedFetchAddrs must return a copy")
	}
}

func TestTrustedFetchAddrsWithoutJackett(t *testing.T) {
	s := &Streamer{cfg: Config{TrustedFetchAddrs: []string{"nas.lan:8080"}}}
	if got, want := s.TrustedFetchAddrs(), []string{"nas.lan:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("TrustedFetchAddrs() = %q, want %q (no empty Jackett entry)", got, want)
	}
	if got := (&Streamer{}).TrustedFetchAddrs(); len(got) != 0 {
		t.Fatalf("nothing configured: got %q, want empty", got)
	}
}
