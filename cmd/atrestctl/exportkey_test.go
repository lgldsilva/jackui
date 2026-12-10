package main

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/vault"
)

// sealedFixture seals key for mount under a fixed master key and exports the
// master key to the environment.
func sealedFixture(t *testing.T, mount string, key []byte) string {
	t.Helper()
	raw := bytes.Repeat([]byte{4}, vault.KeySize)
	t.Setenv("JACKUI_ATREST_MASTER_KEY", base64.StdEncoding.EncodeToString(raw))
	t.Setenv("ATREST_SEALED_SCOPE_KEY", "")
	mk, err := vault.NewMasterKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := mk.SealScopeKey(mount, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(sealed)
}

func TestExportKeyThenDecrypt(t *testing.T) {
	root, key, files := fixtureMount(t)
	sealed := sealedFixture(t, "Media", key)
	var out, errOut bytes.Buffer
	if err := exportKey([]string{"--mount", "Media"}, strings.NewReader(sealed+"\n"), &out, &errOut); err != nil {
		t.Fatalf("export-key: %v (%s)", err, errOut.String())
	}
	exported := strings.TrimSpace(out.String())
	if got, _ := base64.StdEncoding.DecodeString(exported); !bytes.Equal(got, key) {
		t.Fatal("exported key differs from the scope key")
	}
	// The exported key is exactly what decrypt takes.
	dst := filepath.Join(t.TempDir(), "out")
	out.Reset()
	if err := run([]string{"decrypt", "--in", root, "--out", dst, "--scope-key", exported}, &out, io.Discard); err != nil {
		t.Fatalf("decrypt with the exported key: %v", err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s after recovery: %v", rel, err)
		}
	}
}

func TestExportKeySources(t *testing.T) {
	key := bytes.Repeat([]byte{8}, vault.KeySize)
	sealed := sealedFixture(t, "Media", key)
	var out bytes.Buffer
	if err := exportKey([]string{"--mount", "Media", "--sealed", sealed}, nil, &out, io.Discard); err != nil {
		t.Fatalf("--sealed: %v", err)
	}
	// psql wraps base64 at 76 characters: a wrapped value still reads.
	out.Reset()
	if err := exportKey([]string{"--mount", "Media"}, strings.NewReader(sealed[:76]+"\n"+sealed[76:]+"\n"), &out, io.Discard); err != nil {
		t.Fatalf("wrapped stdin: %v", err)
	}
	t.Setenv("ATREST_SEALED_SCOPE_KEY", sealed)
	out.Reset()
	if err := exportKey([]string{"--mount", "Media"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("env: %v", err)
	}
	if strings.TrimSpace(out.String()) != base64.StdEncoding.EncodeToString(key) {
		t.Fatal("env source exported another key")
	}
}

func TestExportKeyRefusals(t *testing.T) {
	key := bytes.Repeat([]byte{8}, vault.KeySize)
	sealed := sealedFixture(t, "Media", key)
	keyB64 := base64.StdEncoding.EncodeToString(key)
	cases := []struct {
		name  string
		args  []string
		stdin string
		env   map[string]string
		want  string
	}{
		{"no mount", []string{}, sealed, nil, "--mount is required"},
		{"bad flag", []string{"--nope"}, "", nil, "flag provided but not defined"},
		{"no master key", []string{"--mount", "Media"}, sealed, map[string]string{"JACKUI_ATREST_MASTER_KEY": ""}, "JACKUI_ATREST_MASTER_KEY"},
		{"short master key", []string{"--mount", "Media"}, sealed, map[string]string{"JACKUI_ATREST_MASTER_KEY": "c2hvcnQ="}, "exactly 32 bytes"},
		{"no sealed key", []string{"--mount", "Media"}, "", nil, "sealed scope key is required"},
		{"sealed not base64", []string{"--mount", "Media"}, "%%%", nil, "must be base64"},
		{"other mount", []string{"--mount", "Other"}, sealed, nil, "cannot unseal"},
		{"wrong master key", []string{"--mount", "Media"}, sealed,
			map[string]string{"JACKUI_ATREST_MASTER_KEY": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, vault.KeySize))}, "cannot unseal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			var out, errOut bytes.Buffer
			err := exportKey(tc.args, strings.NewReader(tc.stdin), &out, &errOut)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if out.Len() != 0 || strings.Contains(err.Error(), keyB64) {
				t.Fatal("a refused export printed or leaked key material")
			}
		})
	}
}

func TestRunDispatchesExportKey(t *testing.T) {
	if err := run([]string{"export-key"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--mount") {
		t.Fatalf("export-key via run: %v", err)
	}
}
