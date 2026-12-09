package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/vault"
)

type migrationLookup struct{ key []byte }

func (m *migrationLookup) Scope(_ context.Context, name string) (vault.Scope, []byte, error) {
	return vault.Scope{ID: "id-" + name, MountName: name}, m.key, nil
}

func migrationMounts(root string) func() []config.ExternalMount {
	return func() []config.ExternalMount {
		return []config.ExternalMount{
			{Name: "Media", Path: root, Encrypt: true},
			{Name: "Plain", Path: filepath.Join(root, "plain")},
		}
	}
}

func writePlain(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitState(t *testing.T, r *migrationRunner, mount string, want ...string) migrationStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := r.Snapshot(mount)
		for _, w := range want {
			if st.State == w {
				return st
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("migration %q never reached %v (last %+v)", mount, want, r.Snapshot(mount))
	return migrationStatus{}
}

func TestMigrationRunnerMigratesMount(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	writePlain(t, root, "a.txt", []byte("alpha"))
	writePlain(t, root, "Movies/b.mkv", bytes.Repeat([]byte("m"), 40<<10))
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	mounts := migrationMounts(root)
	r := newMigrationRunner(newAtRestStorageResolver(&migrationLookup{key: key}, mounts), mounts)

	st, err := r.Start("Media")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.State != "running" {
		t.Fatalf("initial state = %q", st.State)
	}
	done := waitState(t, r, "Media", "completed")
	if done.FilesDone != 2 || done.FilesTotal != 2 {
		t.Fatalf("completed = %+v", done)
	}
	// No plaintext names remain. Legacy directories are adopted in place (their
	// marker now lives inside), so Movies itself stays as the protected dir.
	for _, rel := range []string{"a.txt", filepath.Join("Movies", "b.mkv")} {
		if _, err := os.Stat(filepath.Join(root, rel)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plaintext %q survived", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Movies", atrest.MarkerName)); err != nil {
		t.Fatalf("adopted Movies dir has no marker: %v", err)
	}
	var containers int
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		if d.Name() == atrest.MarkerName || d.Name() == atrest.IndexName {
			return nil
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		head := make([]byte, len(atrest.Magic))
		if _, rerr := f.Read(head); rerr != nil {
			return rerr
		}
		if !atrest.IsEncrypted(head) {
			t.Fatalf("%s is not a container", path)
		}
		containers++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if containers != 2 {
		t.Fatalf("containers = %d, want 2", containers)
	}
}

func TestMigrationRunnerRejectsPlainMount(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	mounts := migrationMounts(root)
	r := newMigrationRunner(newAtRestStorageResolver(&migrationLookup{key: make([]byte, vault.KeySize)}, mounts), mounts)
	if _, err := r.Start("Plain"); !errors.Is(err, ErrMigrationMount) {
		t.Fatalf("plain mount start: %v, want ErrMigrationMount", err)
	}
	if st := r.Snapshot("Plain"); st.State != "idle" {
		t.Fatalf("plain mount state = %q", st.State)
	}
}

func TestMigrationRunnerPausesAndResumes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	data := bytes.Repeat([]byte("p"), 6<<20)
	writePlain(t, root, "big.bin", data)
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 2)
	}
	mounts := migrationMounts(root)
	r := newMigrationRunner(newAtRestStorageResolver(&migrationLookup{key: key}, mounts), mounts)
	// Hold the first run at its first progress update until it is paused, so
	// a fast disk cannot finish the job before Pause lands.
	flowing := make(chan struct{})
	var hold sync.Once
	r.onProgress = func(ctx context.Context) {
		hold.Do(func() {
			close(flowing)
			<-ctx.Done()
		})
	}
	if _, err := r.Start("Media"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-flowing:
	case <-time.After(10 * time.Second):
		t.Fatal("the migration never reported progress")
	}
	st, _ := r.Pause("Media")
	if st.State != "paused" {
		t.Fatalf("paused state = %+v", st)
	}
	// The source is intact after a pause.
	got, err := os.ReadFile(filepath.Join(root, "big.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("source after pause: %d bytes, %v", len(got), err)
	}
	// Resuming finishes the job.
	if _, err := r.Start("Media"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if done := waitState(t, r, "Media", "completed"); done.FilesDone != 1 {
		t.Fatalf("resumed = %+v", done)
	}
}
