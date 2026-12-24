package handlers

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

func TestMagnetResolution_LogHidesThePasskey(t *testing.T) {
	const hash = "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for magnet, reason := range map[string]string{
		hash + "&tr=https://t.example/PASSKEY/announce&x=Show #100% real": "invalid URL escape",
		hash + "%26tr=https://t.example/PASSKEY/announce":                 "unhandled xt parameter encoding",
	} {
		var out bytes.Buffer
		log.SetOutput(&out)
		_, cerr := magnetResolution(magnet)
		log.SetOutput(os.Stderr)
		if got := out.String(); cerr == nil || strings.Contains(got, "PASSKEY") || !strings.Contains(got, reason) {
			t.Errorf("log = %q (error %v), want %q without the magnet", got, cerr, reason)
		}
	}
}
