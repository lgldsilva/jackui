package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

func fixtureMount(t *testing.T) (root string, key []byte, files map[string][]byte) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "Media")
	key = make([]byte, atrest.KeySize)
	for i := range key {
		key[i] = byte(i + 11)
	}
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	files = map[string][]byte{
		"a.txt":         []byte("alpha"),
		"Movies/b.mkv":  bytes.Repeat([]byte("m"), 40<<10),
		"Movies/日本.txt": []byte("unicode"),
	}
	for rel, data := range files {
		disk, err := ns.EnsureFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(disk), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(disk)
		if err != nil {
			t.Fatal(err)
		}
		w, err := atrest.Create(f, int64(len(data)), key, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 0 {
			if _, err := w.WriteAt(data, 0); err != nil {
				t.Fatal(err)
			}
			if err := w.SealRange(0, int64(len(data))); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	// A legacy plaintext file must be recovered as-is.
	if err := os.WriteFile(filepath.Join(root, "legacy.nfo"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, key, files
}

func TestDecryptMountRecoversByteIdentical(t *testing.T) {
	root, key, files := fixtureMount(t)
	out := filepath.Join(t.TempDir(), "out")
	var stdout, stderr bytes.Buffer
	args := []string{"decrypt", "--in", root, "--out", out,
		"--scope-key", encodeKey(key)}
	if err := run(args, &stdout, &stderr); err != nil {
		t.Fatalf("run: %v (stderr %s)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "recovered 4 files") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %d bytes, err %v", rel, len(got), err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(out, "legacy.nfo")); err != nil || string(got) != "legacy" {
		t.Fatalf("legacy file = %q, %v", got, err)
	}
}

func TestVerifyOnlyWritesNothing(t *testing.T) {
	root, key, _ := fixtureMount(t)
	out := filepath.Join(t.TempDir(), "out")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"verify", "--in", root, "--out", out, "--scope-key", encodeKey(key)}, &stdout, &stderr); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("verify-only created the output directory")
	}
}

func TestWrongKeyFailsWithoutPartialOutput(t *testing.T) {
	root, _, _ := fixtureMount(t)
	out := filepath.Join(t.TempDir(), "out")
	wrong := make([]byte, atrest.KeySize)
	var stdout, stderr bytes.Buffer
	err := run([]string{"decrypt", "--in", root, "--out", out, "--scope-key", encodeKey(wrong)}, &stdout, &stderr)
	if err == nil {
		t.Fatal("wrong key recovered content")
	}
	if _, statErr := os.Stat(filepath.Join(out, "a.txt")); !os.IsNotExist(statErr) {
		t.Fatal("wrong key left a plaintext file behind")
	}
}

func TestVerifyRejectsUnsealedUnits(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := make([]byte, atrest.KeySize)
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := ns.EnsureFile("half.bin")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(2 * atrest.UnitSize)
	w, err := atrest.Create(f, size, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(bytes.Repeat([]byte("a"), atrest.UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, atrest.UnitSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	var stdout, stderr bytes.Buffer
	err = run([]string{"verify", "--in", root, "--scope-key", encodeKey(key)}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "unsealed") {
		t.Fatalf("verify = %v, want unsealed-unit refusal", err)
	}
}

func TestDecryptRefusesOutputInsideInput(t *testing.T) {
	root, key, _ := fixtureMount(t)
	var stdout, stderr bytes.Buffer
	err := run([]string{"decrypt", "--in", root, "--out", filepath.Join(root, "out"),
		"--scope-key", encodeKey(key)}, &stdout, &stderr)
	if err == nil {
		t.Fatal("decrypt accepted --out inside --in")
	}
}

func TestUsageErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cases := [][]string{
		nil,
		{"decrypt", "--in", "/x"},
		{"decrypt", "--in", "/x", "--out", "/y", "--scope-key", "not-base64"},
		{"verify", "--in", "/x", "--scope-key", encodeKey(make([]byte, atrest.KeySize-1))},
		{"bogus", "--in", "/x"},
	}
	for _, args := range cases {
		if err := run(args, &stdout, &stderr); err == nil {
			t.Fatalf("args %v accepted", args)
		}
	}
}

func encodeKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}
