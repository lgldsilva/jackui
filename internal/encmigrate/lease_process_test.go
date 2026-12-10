package encmigrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/vault"
)

// The two-process test re-executes this test binary as a second migration
// process (TestLeaseHelperProcess) sharing the job row through PostgreSQL.
const (
	helperEnv  = "ENCMIGRATE_LEASE_HELPER"
	helperDSN  = "ENCMIGRATE_LEASE_DSN"
	helperRoot = "ENCMIGRATE_LEASE_ROOT"
	helperJob  = "ENCMIGRATE_LEASE_JOB"
	helperMark = "ENCMIGRATE_LEASE_MARK"
	helperTTL  = 2 * time.Second
	mountName  = "Media"
)

func helperMasterKey(t *testing.T) vault.MasterKey {
	t.Helper()
	mk, err := vault.NewMasterKey(bytes.Repeat([]byte{5}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return mk
}

// TestLeaseHelperProcess is the second process. It does nothing in a normal
// run: only the parent test sets helperEnv.
func TestLeaseHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	db, err := sql.Open("pgx", os.Getenv(helperDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := vault.NewStore(db, helperMasterKey(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, key, err := store.Scope(ctx, mountName)
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv(helperRoot)
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	var mark sync.Once
	cfg := LeaseConfig{Store: store, JobID: os.Getenv(helperJob), Owner: "child-process",
		TTL: helperTTL, Renew: 200 * time.Millisecond, SaveEvery: time.Nanosecond}
	err = RunLeased(ctx, cfg, func(ctx context.Context, progress func(Progress)) error {
		return Run(ctx, ns, root, key, func(p Progress) {
			progress(p)
			mark.Do(func() { _ = os.WriteFile(os.Getenv(helperMark), []byte("leased"), 0o600) })
			time.Sleep(15 * time.Millisecond) // slow enough to be killed mid-run
		})
	})
	fmt.Printf("helper result: %v\n", err)
}

// seedLibrary writes n plaintext files with random content under root.
func seedLibrary(t *testing.T, root string, n int) map[string][]byte {
	t.Helper()
	rng := rand.New(rand.NewPCG(42, 7)) // #nosec G404 -- test data
	files := map[string][]byte{}
	for i := range n {
		rel := fmt.Sprintf("dir%d/sub%d/file-%03d.bin", i%4, i%3, i)
		data := make([]byte, 1+rng.IntN(300<<10))
		for j := range data {
			data[j] = byte(rng.Uint32())
		}
		write(t, root, rel, data)
		files[rel] = data
	}
	return files
}

// assertLibraryIntact fails on any lost, corrupt or still-plaintext file and
// on staging leftovers.
func assertLibraryIntact(t *testing.T, root string, key []byte, files map[string][]byte) {
	t.Helper()
	ns := mustNS(t, root, key)
	for rel, want := range files {
		if got := readDecrypted(t, ns, key, rel); !bytes.Equal(got, want) {
			t.Fatalf("%s: corrupt (%d bytes, want %d)", rel, len(got), len(want))
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.Contains(d.Name(), ".migrating-") {
			t.Errorf("staging leftover %s", path)
		}
		if !skipEntry(d.Name()) {
			if enc, _, cerr := isContainer(path); cerr != nil || !enc {
				t.Errorf("%s is not a container (%v)", path, cerr)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Two processes share one migration job: while the first holds the lease the
// second cannot run it; after the first is killed mid-run, the second takes
// over once the lease expires and finishes with no lost or corrupt file.
func TestLeaseTwoProcesses(t *testing.T) {
	pool, dsn := dbtest.NewIsolatedDBDSN(t)
	store, err := vault.NewStore(pool, helperMasterKey(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, key, err := store.Scope(ctx, mountName)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), mountName)
	files := seedLibrary(t, root, 60)
	job, err := store.BeginMigration(ctx, mountName)
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "leased")
	child := exec.Command(os.Args[0], "-test.run=^TestLeaseHelperProcess$", "-test.count=1") // #nosec G204 -- the test binary itself
	child.Env = append(os.Environ(), helperEnv+"=1", helperDSN+"="+dsn, helperRoot+"="+root,
		helperJob+"="+job.ID, helperMark+"="+mark)
	var out bytes.Buffer
	child.Stdout, child.Stderr = &out, &out
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, mark, 30*time.Second, &out)

	ns := mustNS(t, root, key)
	cfg := LeaseConfig{Store: store, JobID: job.ID, Owner: "parent-process", TTL: helperTTL,
		Renew: 200 * time.Millisecond, SaveEvery: time.Nanosecond}
	work := func(ctx context.Context, progress func(Progress)) error { return Run(ctx, ns, root, key, progress) }
	if err := RunLeased(ctx, cfg, work); !errors.Is(err, ErrLeaseHeld) {
		t.Fatalf("second process ran while the first held the lease: %v", err)
	}
	_ = child.Process.Kill() // crash mid-run: no release, no final write
	_ = child.Wait()
	if st, _ := store.Job(ctx, job.ID); st.State != vault.JobRunning || st.Owner != "child-process" {
		t.Fatalf("after the crash the row is %+v", st)
	}

	deadline := time.Now().Add(helperTTL + 20*time.Second)
	for {
		err = RunLeased(ctx, cfg, work)
		if !errors.Is(err, ErrLeaseHeld) || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("takeover run: %v\nchild output:\n%s", err, out.String())
	}
	if st, _ := store.Job(ctx, job.ID); st.State != vault.JobCompleted || st.Owner != "" {
		t.Fatalf("job after the takeover = %+v", st)
	}
	assertLibraryIntact(t, root, key, files)
}

func waitForFile(t *testing.T, path string, d time.Duration, out *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the helper process never took the lease; output:\n%s", out.String())
}
