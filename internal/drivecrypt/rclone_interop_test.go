package drivecrypt

import (
	"bytes"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The bytes and names this package writes must be exactly what an rclone
// crypt remote reads (and the other way round): the Drive copy is played back
// through `rclone mount` of that remote. These tests drive the real rclone
// binary and skip when it is not installed.

const (
	testPassword = "correct horse battery staple"
	testSalt     = "pepper"
)

func rcloneRemote(t *testing.T, dir, password, salt string) func(args ...string) ([]byte, error) {
	t.Helper()
	bin, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone not installed")
	}
	obscure := func(s string) string {
		out, err := exec.Command(bin, "obscure", s).Output()
		if err != nil {
			t.Fatalf("rclone obscure: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	conf := filepath.Join(t.TempDir(), "rclone.conf")
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"RCLONE_CONFIG="+conf,
		"RCLONE_CONFIG_SECRET_TYPE=crypt",
		"RCLONE_CONFIG_SECRET_REMOTE="+dir,
		"RCLONE_CONFIG_SECRET_PASSWORD="+obscure(password))
	if salt != "" {
		env = append(env, "RCLONE_CONFIG_SECRET_PASSWORD2="+obscure(salt))
	}
	return func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Logf("rclone %v: %s", args, stderr.String())
		}
		return out, err
	}
}

// sizes straddle the 64 KiB block boundary, plus empty and multi-block files.
var interopSizes = []int{0, 1, blockSize - 1, blockSize, blockSize + 1, 3*blockSize + 17}

func TestRcloneReadsWhatWeWrite(t *testing.T) {
	for _, salt := range []string{testSalt, ""} { // "" = rclone's default salt
		dir := t.TempDir()
		rc := rcloneRemote(t, dir, testPassword, salt)
		c, err := New(testPassword, salt)
		if err != nil {
			t.Fatal(err)
		}
		folder := "Show (2024)/Season 01"
		want := map[string][]byte{}
		for i, n := range interopSizes {
			name := []string{"ep01.mkv", "Épisode 2 — ação.mkv", "a", "x.y.z", "legenda.pt-BR.srt", "big.bin"}[i]
			plain := make([]byte, n)
			_, _ = rand.Read(plain)
			want[name] = plain
			encDir := filepath.Join(dir, filepath.FromSlash(c.EncryptPath(folder)))
			if err := os.MkdirAll(encDir, 0o700); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(c.EncryptReader(bytes.NewReader(plain), DeriveNonce(c, name), int64(len(plain)))); err != nil {
				t.Fatal(err)
			}
			if int64(buf.Len()) != EncryptedSize(int64(n)) {
				t.Fatalf("size %d: wrote %d bytes, EncryptedSize says %d", n, buf.Len(), EncryptedSize(int64(n)))
			}
			if err := os.WriteFile(filepath.Join(encDir, c.EncryptName(name)), buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		listing, err := rc("lsf", "secret:"+folder)
		if err != nil {
			t.Fatalf("salt %q: rclone cannot list the encrypted folder: %v", salt, err)
		}
		for name, plain := range want {
			if !bytes.Contains(listing, []byte(name+"\n")) {
				t.Errorf("salt %q: rclone lists %q, missing %q", salt, listing, name)
			}
			got, err := rc("cat", "secret:"+folder+"/"+name)
			if err != nil || !bytes.Equal(got, plain) {
				t.Errorf("salt %q: rclone decrypted %q to %d bytes (err %v), want %d", salt, name, len(got), err, len(plain))
			}
		}
	}
}

func TestWeReadWhatRcloneWrites(t *testing.T) {
	dir := t.TempDir()
	rc := rcloneRemote(t, dir, testPassword, testSalt)
	c, err := New(testPassword, testSalt)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	plain := make([]byte, 2*blockSize+5)
	_, _ = rand.Read(plain)
	if err := os.WriteFile(filepath.Join(src, "filme.mkv"), plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rc("copy", src, "secret:Filmes"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, c.EncryptName("Filmes"), c.EncryptName("filme.mkv")))
	if err != nil {
		t.Fatalf("rclone's encrypted path differs from ours: %v", err)
	}
	if DecryptedSize(int64(len(raw))) != int64(len(plain)) {
		t.Fatalf("DecryptedSize(%d) = %d, want %d", len(raw), DecryptedSize(int64(len(raw))), len(plain))
	}
	var got bytes.Buffer
	if _, err := got.ReadFrom(c.DecryptReader(bytes.NewReader(raw))); err != nil || !bytes.Equal(got.Bytes(), plain) {
		t.Fatalf("decrypting rclone's file: err %v, equal %v", err, bytes.Equal(got.Bytes(), plain))
	}
}
