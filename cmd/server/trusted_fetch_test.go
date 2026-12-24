package main

import (
	"bytes"
	"log"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestTrustedFetchAddrsFromEnv(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	t.Setenv("JACKUI_TRUSTED_FETCH_ADDRS", "NAS.lan:8080, nas-without-port")
	if got, want := trustedFetchAddrsFromEnv(), []string{"nas.lan:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trustedFetchAddrsFromEnv() = %q, want %q", got, want)
	}
	if !strings.Contains(buf.String(), "nas-without-port") {
		t.Errorf("invalid entry should be reported, log: %q", buf.String())
	}

	buf.Reset()
	t.Setenv("JACKUI_TRUSTED_FETCH_ADDRS", "")
	if got := trustedFetchAddrsFromEnv(); len(got) != 0 {
		t.Fatalf("unset knob must trust nothing extra, got %q", got)
	}
	if buf.Len() != 0 {
		t.Errorf("no warning expected for an empty knob, got %q", buf.String())
	}
}

func TestAppDepsTrustedFetchAddrs(t *testing.T) {
	if got := (&appDeps{}).trustedFetchAddrs(); got != nil {
		t.Fatalf("no streamer: got %q, want nil (public targets only)", got)
	}
	s := streamer.NewForTesting()
	s.UpdateJackett("http://localhost:9117", "")
	if got, want := (&appDeps{streamSrv: s}).trustedFetchAddrs(), []string{"localhost:9117"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trustedFetchAddrs() = %q, want %q", got, want)
	}
}

// The env knob must reach the streamer config, or a trusted internal source
// converts via /api/convert but play/download from it is still refused.
func TestPrepareStreamConfigCarriesTrustedFetchAddrs(t *testing.T) {
	t.Setenv("JACKUI_GLUETUN_CONTROL_URL", "")
	t.Setenv("JACKUI_PEER_PORT", "")
	t.Setenv("JACKUI_TRUSTED_FETCH_ADDRS", "nas.lan:8080")
	cfg := &config.Config{}
	cfg.Jackett.URL = "http://localhost:9117"
	sc := prepareStreamConfig(cfg, make(chan struct{}, 1))
	if want := []string{"nas.lan:8080"}; !reflect.DeepEqual(sc.TrustedFetchAddrs, want) {
		t.Fatalf("TrustedFetchAddrs = %q, want %q", sc.TrustedFetchAddrs, want)
	}
	if sc.JackettAddr != "localhost:9117" {
		t.Fatalf("JackettAddr = %q, want localhost:9117", sc.JackettAddr)
	}
}

// The grace-window knob must reach the streamer, or the operator's
// stop_after_seconds is silently ignored (torrents keep seeding forever).
func TestPrepareStreamConfigCarriesStopAfter(t *testing.T) {
	cfg := &config.Config{}
	cfg.Stream.StopAfterSeconds = 90
	sc := prepareStreamConfig(cfg, make(chan struct{}, 1))
	if sc.StopAfter != 90*time.Second {
		t.Fatalf("StopAfter = %s, want 90s", sc.StopAfter)
	}
}

// Converting a fetched .torrent doesn't need the torrent client, so a streamer
// that failed to start must not drop Jackett and the operator's list.
func TestAppDepsTrustedFetchAddrsWithoutStreamer(t *testing.T) {
	d := &appDeps{streamCfg: streamer.Config{
		JackettAddr:       "localhost:9117",
		TrustedFetchAddrs: []string{"nas.lan:8080"},
	}}
	if got, want := d.trustedFetchAddrs(), []string{"localhost:9117", "nas.lan:8080"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trustedFetchAddrs() = %q, want %q", got, want)
	}
}
