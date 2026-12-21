package streamer

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent"
)

var (
	zeroV1Magnet     = "magnet:?xt=urn:btih:" + strings.Repeat("0", 40)
	zeroV1MagnetLong = zeroV1Magnet + "&dn=x&tr=udp%3A%2F%2Ftracker.invalid%3A1"
	// base32 of 20 zero bytes: the same zero hash in the other accepted encoding.
	zeroV1MagnetB32 = "magnet:?xt=urn:btih:" + strings.Repeat("A", 32)
)

func assertZeroInfoHashError(t *testing.T, magnet string, info *TorrentInfo, err error) {
	t.Helper()
	if err == nil || info != nil {
		t.Fatalf("Add(%q) = %v, %v; want nil info and an error", magnet, info, err)
	}
	if !errors.Is(err, errZeroInfoHash) {
		t.Fatalf("Add(%q) error = %q, want errors.Is errZeroInfoHash", magnet, err)
	}
	if !strings.Contains(err.Error(), "zero info hash") {
		t.Fatalf("Add(%q) error = %q, want it to name the zero info hash", magnet, err)
	}
}

// TestAdd_ZeroInfoHashIsAnError guards #216: anacrolix's AddTorrentOpt panics
// on an all-zero v1 info hash with no v2 hash, so a magnet carrying one must be
// rejected as an ordinary, identifiable error before it reaches the client.
// Both public entry points and the redirect-captured path share addMagnet.
func TestAdd_ZeroInfoHashIsAnError(t *testing.T) {
	s, _ := newRealStreamer(t)
	for _, magnet := range []string{zeroV1Magnet, zeroV1MagnetLong, zeroV1MagnetB32} {
		info, err := s.Add(context.Background(), magnet)
		assertZeroInfoHashError(t, magnet, info, err)
		info, err = s.AddForDownload(context.Background(), magnet, DownloadStorageSpec{BaseDir: t.TempDir()})
		assertZeroInfoHashError(t, magnet, info, err)
	}
	// A Jackett-style redirect to the zero magnet goes through the same door.
	handle, err := s.addFromCapturedMagnet(zeroV1Magnet, nil)
	if handle != nil || !errors.Is(err, errZeroInfoHash) {
		t.Fatalf("addFromCapturedMagnet = %v, %v; want nil and errZeroInfoHash", handle, err)
	}
	// Rejection happens before the client: nothing was registered or left
	// waiting on the zero hash.
	if len(s.active) != 0 || len(s.addWaiters) != 0 {
		t.Fatalf("active=%d addWaiters=%d; want no trace of the rejected magnet", len(s.active), len(s.addWaiters))
	}
}

// TestAddMagnet_ValidHashesUnaffected pins the controls: the classification
// only fires on a well-formed magnet with a zero v1 hash and no v2 hash.
// Valid v1, v2-only and hybrid magnets still reach the client (the handle
// comes back — no metadata wait at this level), and malformed input keeps
// the library's error instead of being reported as a zero hash.
func TestAddMagnet_ValidHashesUnaffected(t *testing.T) {
	s, _ := newRealStreamer(t)
	// v2 infohash as a multihash (0x1220 = sha2-256, 32-byte length) over a
	// non-zero 32-byte digest, in hex.
	v2 := "1220" + strings.Repeat("01", 32)
	for _, magnet := range []string{
		"magnet:?xt=urn:btih:" + strings.Repeat("ab", 20),      // valid v1
		"magnet:?xt=urn:btmh:" + v2,                            // v2-only
		zeroV1Magnet + "&xt=urn:btmh:" + v2,                    // hybrid, zero v1 + v2
		"magnet:?xt=urn:btih:VOV2XK5LVOV2XK5LVOV2XK5LVOV2XK5L", // base32 of the same non-zero v1 hash
	} {
		tt, err := s.addMagnet(magnet, nil)
		if err != nil {
			t.Fatalf("addMagnet(%q) error = %v; want accepted", magnet, err)
		}
		if tt == nil {
			t.Fatalf("addMagnet(%q) = nil handle; want a torrent", magnet)
		}
		tt.Drop()
	}
	for _, magnet := range []string{
		"magnet:?xt=urn:btih:" + strings.Repeat("zz", 20), // invalid hex
		"magnet:?xt=urn:btih:short",
		zeroV1Magnet + "&xt=urn:btih:" + strings.Repeat("1", 40),
		zeroV1Magnet + "&xt=urn:btmh:bad",
		"magnet:?xt=urn:btmh:notahash",
		"magnet:?xt=urn:ed2k:x", // no btih/btmh at all
		"magnet:?dn=onlyname",
		"",
	} {
		tt, err := s.addMagnet(magnet, nil)
		if tt != nil || err == nil {
			t.Fatalf("addMagnet(%q) = %v, %v; want nil and an error", magnet, tt, err)
		}
		// v1.63 accepts a URI without a supported xt as an empty spec.
		// v1.66 rejects it in the parser. Preserve each version's path.
		_, parseErr := torrent.TorrentSpecFromMagnetUri(magnet)
		if errors.Is(err, errZeroInfoHash) != (parseErr == nil) {
			t.Fatalf("addMagnet(%q) error = %v, parser error = %v", magnet, err, parseErr)
		}
	}
	// The public path reports the same non-zero failure for malformed input.
	if _, err := s.Add(context.Background(), "magnet:?xt=urn:btih:"+strings.Repeat("zz", 20)); err == nil || errors.Is(err, errZeroInfoHash) {
		t.Fatalf("Add(invalid hex) = %v; want the library's error, not errZeroInfoHash", err)
	}
}

func TestMagnetParseCause(t *testing.T) {
	parseErr := errors.New("parser sentinel")
	v1 := "urn:btih:" + strings.Repeat("ab", 20)
	v2 := "urn:btmh:1220" + strings.Repeat("01", 32)
	tests := []struct {
		name string
		src  string
		want error
	}{
		{"zero v1 hex", zeroV1Magnet, errZeroInfoHash},
		{"zero with tracker", zeroV1MagnetLong, errZeroInfoHash},
		{"zero v1 base32", zeroV1MagnetB32, errZeroInfoHash},
		{"duplicate v1", zeroV1Magnet + "&xt=" + v1, parseErr},
		{"valid v1", "magnet:?xt=" + v1, parseErr},
		{"v2 only", "magnet:?xt=" + v2, parseErr},
		{"hybrid", "magnet:?xt=" + v1 + "&xt=" + v2, parseErr},
		{"hybrid zero v1", zeroV1Magnet + "&xt=" + v2, parseErr},
		{"missing xt", "magnet:?dn=name", parseErr},
		{"invalid xt", "magnet:?xt=urn:btih:not-a-hash", parseErr},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := magnetParseCause(tc.src, parseErr); got != tc.want {
				t.Fatalf("cause = %v, want %v", got, tc.want)
			}
		})
	}
}
