package atrest

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

// SC-004: sequential read throughput of encrypted media ≥ 70 % of plaintext,
// playback start ≤ 1 s slower.
//
// The reader decrypts unit by unit after reading it (no overlap), so reading
// a container from a source of throughput S costs 1/S + 1/D per byte, D being
// the decrypt-from-memory throughput measured here: the encrypted/plaintext
// ratio for that source is D / (S + D). A page-cache read has no meaningful S
// (it measures memcpy), so the ratio is evaluated against the media sources
// JackUI serves from: a 1 GbE NAS or rclone mount, the USB HDD of the
// homelab volume and a SATA SSD.
var sc004Sources = []struct {
	name string
	mbps float64
}{
	{"1GbE NAS / rclone", 110},
	{"USB HDD", 200},
	{"SATA SSD", 500},
}

const (
	sc004Size      = 64 << 20
	sc004StartRead = 64 << 10
	sc004MinRatio  = 0.70
	sc004MaxStart  = time.Second
	// sc004GateMBps is the source the ratio gate holds for: the USB HDD that
	// backs the homelab media volume.
	sc004GateMBps = 200
)

// sc004Fixture writes the same random bytes as a plaintext file and as a
// container, and returns both paths plus the scope key.
func sc004Fixture(tb testing.TB, size int) (plainPath, encPath string, scopeKey []byte) {
	tb.Helper()
	dir := tb.TempDir()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		tb.Fatal(err)
	}
	plainPath = filepath.Join(dir, "plain.bin")
	if err := os.WriteFile(plainPath, data, 0o600); err != nil {
		tb.Fatal(err)
	}
	scopeKey = make([]byte, KeySize)
	if _, err := rand.Read(scopeKey); err != nil {
		tb.Fatal(err)
	}
	encPath = filepath.Join(dir, "enc.bin")
	f, err := os.Create(encPath)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	w, err := Create(f, int64(size), scopeKey, nil)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := w.WriteAt(data, 0); err != nil {
		tb.Fatal(err)
	}
	if err := w.SealRange(0, int64(size)); err != nil {
		tb.Fatal(err)
	}
	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}
	return plainPath, encPath, scopeKey
}

// openPlainFile opens a plaintext file as the reader playback uses.
func openPlainFile(path string, _ []byte) (io.ReadCloser, error) { return os.Open(path) }

// openContainerFile does what a play request does before the first byte: open,
// parse the header, unwrap the file key and build the reader.
func openContainerFile(path string, scopeKey []byte) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	h, err := ParseHeader(raw)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	fileKey, err := UnwrapFileKey(raw, scopeKey)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return NewReadSeeker(f, h, fileKey, f), nil
}

type opener func(path string, key []byte) (io.ReadCloser, error)

// readAll streams the whole file through a 1 MiB buffer (the size an HTTP
// Range copy uses) and returns the bytes read.
func readAll(open opener, path string, key []byte, buf []byte) (int64, error) {
	r, err := open(path, key)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	return io.CopyBuffer(io.Discard, struct{ io.Reader }{r}, buf)
}

// firstBytes is playback start: open and read the first 64 KiB.
func firstBytes(open opener, path string, key []byte, buf []byte) error {
	r, err := open(path, key)
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.ReadFull(r, buf[:sc004StartRead])
	return err
}

// bestThroughput returns the best of runs full reads, in MB/s.
func bestThroughput(tb testing.TB, open opener, path string, key []byte, runs int) float64 {
	tb.Helper()
	buf := make([]byte, 1<<20)
	best := 0.0
	for range runs {
		start := time.Now()
		n, err := readAll(open, path, key, buf)
		if err != nil {
			tb.Fatal(err)
		}
		if mbps := float64(n) / 1e6 / time.Since(start).Seconds(); mbps > best {
			best = mbps
		}
	}
	return best
}

// medianStart returns the median time to the first 64 KiB.
func medianStart(tb testing.TB, open opener, path string, key []byte, runs int) time.Duration {
	tb.Helper()
	buf := make([]byte, sc004StartRead)
	times := make([]time.Duration, 0, runs)
	for range runs {
		start := time.Now()
		if err := firstBytes(open, path, key, buf); err != nil {
			tb.Fatal(err)
		}
		times = append(times, time.Since(start))
	}
	slices.Sort(times)
	return times[len(times)/2]
}

// sourceRatio is the encrypted/plaintext throughput ratio for a source of
// sourceMBps when decryption runs at decryptMBps and does not overlap I/O.
func sourceRatio(decryptMBps, sourceMBps float64) float64 {
	return decryptMBps / (sourceMBps + decryptMBps)
}

// TestSC004 measures SC-004 on this machine. It runs only with
// JACKUI_SC004=1 (scripts/ci-arm.sh sc004 on the ARM CI node) and prints one
// markdown table recorded in specs/001-encrypted-mounts/research.md (R2).
func TestSC004(t *testing.T) {
	if os.Getenv("JACKUI_SC004") != "1" {
		t.Skip("set JACKUI_SC004=1 to measure SC-004 (scripts/ci-arm.sh sc004)")
	}
	plain, enc, key := sc004Fixture(t, sc004Size)
	cachePlain := bestThroughput(t, openPlainFile, plain, key, 5)
	decrypt := bestThroughput(t, openContainerFile, enc, key, 5)
	startPlain := medianStart(t, openPlainFile, plain, key, 101)
	startEnc := medianStart(t, openContainerFile, enc, key, 101)
	added := startEnc - startPlain

	t.Logf("SC-004 on %s/%s, %d CPUs, %d MiB file", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), sc004Size>>20)
	t.Logf("| measure | value |")
	t.Logf("|---|---|")
	t.Logf("| plaintext read, page cache | %.0f MB/s |", cachePlain)
	t.Logf("| container read (decrypt-bound), page cache | %.0f MB/s |", decrypt)
	t.Logf("| raw page-cache ratio (memcpy vs AES-GCM, informative) | %.0f %% |", 100*decrypt/cachePlain)
	for _, s := range sc004Sources {
		t.Logf("| ratio vs %s (%.0f MB/s) | %.0f %% |", s.name, s.mbps, 100*sourceRatio(decrypt, s.mbps))
	}
	t.Logf("| start (open → first 64 KiB), plaintext / encrypted | %v / %v |", startPlain, startEnc)
	t.Logf("| added start | %v |", added)

	if added > sc004MaxStart {
		t.Errorf("SC-004: encrypted start is %v slower (budget %v)", added, sc004MaxStart)
	}
	if r := sourceRatio(decrypt, sc004GateMBps); r < sc004MinRatio {
		t.Errorf("SC-004: %.0f %% of plaintext throughput on a %d MB/s source (need %.0f %%); decrypt %.0f MB/s",
			100*r, sc004GateMBps, 100*sc004MinRatio, decrypt)
	}
}

func TestSC004Model(t *testing.T) {
	cases := []struct{ d, s, want float64 }{
		{1000, 1000, 0.5},
		{700, 300, 0.7},
		{0, 100, 0},
	}
	for _, c := range cases {
		if got := sourceRatio(c.d, c.s); fmt.Sprintf("%.3f", got) != fmt.Sprintf("%.3f", c.want) {
			t.Fatalf("ratio(%v, %v) = %v, want %v", c.d, c.s, got, c.want)
		}
	}
	// The measurement helpers work on a small fixture (kept in the default run
	// so they cannot rot while the gated test is skipped).
	plain, enc, key := sc004Fixture(t, 3*UnitSize+17)
	if bestThroughput(t, openPlainFile, plain, key, 1) <= 0 || bestThroughput(t, openContainerFile, enc, key, 1) <= 0 {
		t.Fatal("throughput not measured")
	}
	if _, err := openContainerFile(plain, key); err == nil {
		t.Fatal("a plaintext file opened as a container")
	}
	if _, err := openContainerFile(filepath.Join(t.TempDir(), "missing"), key); err == nil {
		t.Fatal("a missing file opened")
	}
}

// BenchmarkPlainSequential is the plaintext baseline of BenchmarkReaderSequential.
func BenchmarkPlainSequential(b *testing.B) {
	plain, _, key := sc004Fixture(b, 8<<20)
	buf := make([]byte, 1<<20)
	b.SetBytes(8 << 20)
	b.ResetTimer()
	for range b.N {
		if _, err := readAll(openPlainFile, plain, key, buf); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStartPlain and BenchmarkStartEncrypted measure playback start
// (open → first 64 KiB); their difference is SC-004's added start.
func BenchmarkStartPlain(b *testing.B) { benchStart(b, openPlainFile, false) }

func BenchmarkStartEncrypted(b *testing.B) { benchStart(b, openContainerFile, true) }

func benchStart(b *testing.B, open opener, encrypted bool) {
	plain, enc, key := sc004Fixture(b, 4<<20)
	path := plain
	if encrypted {
		path = enc
	}
	buf := make([]byte, sc004StartRead)
	b.ResetTimer()
	for range b.N {
		if err := firstBytes(open, path, key, buf); err != nil {
			b.Fatal(err)
		}
	}
}
