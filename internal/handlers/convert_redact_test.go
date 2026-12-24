package handlers

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

func TestMagnetResolution_LogHidesThePasskey(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	if _, cerr := magnetResolution("magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&tr=https://t.example/PASSKEY/announce&x=Show #100% real"); cerr == nil {
		t.Fatal("want an error")
	}
	if got := out.String(); strings.Contains(got, "PASSKEY") || !strings.Contains(got, "invalid URL escape") {
		t.Errorf("log = %q, want the reason without the magnet", got)
	}
}
