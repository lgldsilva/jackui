//go:build unix

package publicationstream

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/lgldsilva/jackui/internal/diskbudget"
)

// allocatedBytes is what the filesystem already allocated for path: the
// bytes a resumed cache occupies and that statfs no longer reports free.
func allocatedBytes(t *testing.T, path string) int64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return min(st.Size, st.Blocks*512)
}

// seedCache writes n random bytes (fully allocated) into the cache dir.
func seedCache(t *testing.T, cacheDir, name string, n int) string {
	t.Helper()
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, n)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cacheDir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A resumed cache already occupies its bytes on the disk — statfs no longer
// counts them as available — so the reservation covers only what the cache
// may still allocate: Capacity minus the bytes already allocated, never the
// whole Capacity again on top of them.
func TestBudgetReservesOnlyWhatAResumedCacheMayStillAllocate(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-resume", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	existing := allocatedBytes(t, seedCache(t, cacheDir, "resumed.part", 1<<20))
	const margin = 4096
	// Exactly enough for the remainder: the old full-Capacity charge does
	// not fit.
	coord := mustCoord(t, cfg.Capacity-existing+margin, 0, margin)
	cfg.Budget = coord
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New over a resumed cache: %v", err)
	}
	defer s.Close()
	if got, want := coord.InFlight(), cfg.Capacity-existing+margin; got != want {
		t.Fatalf("InFlight=%d, want Capacity-allocated+margin=%d", got, want)
	}
}

// The cache may not grow between the measurement the reservation was sized
// on and the cache being opened: bytes that appeared meanwhile were not
// charged, so New refuses — releasing the reservation, deleting nothing.
func TestBudgetRefusesACacheThatGrewAfterItWasMeasured(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-grew", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	seedCache(t, cacheDir, "resumed.part", 256<<10)
	grown := false
	probe := func(context.Context) (int64, error) {
		// The probe runs inside Reserve: after the measurement, before the
		// cache is opened.
		if !grown {
			seedCache(t, cacheDir, "appeared.part", 512<<10)
			grown = true
		}
		return 1 << 40, nil
	}
	coord, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: probe})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Budget = coord
	if _, err := New(context.Background(), cfg); !errors.Is(err, ErrAdmission) {
		t.Fatalf("err=%v, want ErrAdmission for a cache that grew after its measurement", err)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("InFlight=%d after the refusal, want the reservation released", got)
	}
	for _, name := range []string{"resumed.part", "appeared.part"} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); err != nil {
			t.Fatalf("%s: %v — nothing may be deleted", name, err)
		}
	}
}

// A sparse file counts only the bytes actually allocated: its holes can
// still be filled, so they stay charged.
func TestBudgetChargesTheHolesOfASparseResumedFile(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-sparse", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cacheDir, "sparse.part")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 20); err != nil { // logical 1 MiB, nothing allocated
		t.Fatal(err)
	}
	_ = f.Close()
	existing := allocatedBytes(t, p)
	if existing != 0 {
		t.Skip("filesystem without sparse files")
	}
	coord := mustCoord(t, 1<<40, 0, 0)
	cfg.Budget = coord
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := coord.InFlight(); got != cfg.Capacity {
		t.Fatalf("InFlight=%d, want the whole Capacity: a hole may still be filled", got)
	}
}

// A hard-linked file's blocks are shared with another name (inside or
// outside the cache): evicting it frees nothing, so it is charged in full.
func TestBudgetChargesAHardLinkedResumedFileInFull(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-hardlink", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	outside := seedCache(t, filepath.Join(tmp, "seeded"), "data.bin", 1<<20)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(cacheDir, "linked.part")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	existing := allocatedBytes(t, outside)
	coord := mustCoord(t, cfg.Capacity-existing, 0, 0) // fits only if the link were discounted
	cfg.Budget = coord
	if _, err := New(context.Background(), cfg); !errors.Is(err, diskbudget.ErrInsufficient) {
		t.Fatalf("err=%v, want ErrInsufficient: a hard link frees nothing when evicted", err)
	}
}

// Filling a sparse file's hole without changing its size is growth too:
// those blocks were charged as free room, not as cache.
func TestBudgetRefusesACacheWhoseHolesFilledAfterItWasMeasured(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-holes", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cacheDir, "sparse.part")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, 1<<20); err != nil {
		t.Fatal(err)
	}
	if allocatedBytes(t, p) != 0 {
		t.Skip("filesystem without sparse files")
	}
	filled := false
	probe := func(context.Context) (int64, error) {
		if !filled {
			f, err := os.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				return 0, err
			}
			data := make([]byte, 512<<10)
			_, _ = rand.Read(data)
			_, err = f.WriteAt(data, 0)
			_ = f.Sync()
			_ = f.Close()
			filled = err == nil
		}
		return 1 << 40, nil
	}
	coord, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: probe})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Budget = coord
	if _, err := New(context.Background(), cfg); !errors.Is(err, ErrAdmission) || !filled {
		t.Fatalf("err=%v filled=%v, want ErrAdmission for holes filled after the measurement", err, filled)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("InFlight=%d, want released", got)
	}
}

// Files in subdirectories (the piece layout nests them) are measured too.
func TestBudgetMeasuresNestedResumedFiles(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-nested", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	existing := allocatedBytes(t, seedCache(t, filepath.Join(cacheDir, "incomplete", "deadbeef"), "0", 1<<20))
	coord := mustCoord(t, 1<<40, 0, 0)
	cfg.Budget = coord
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := coord.InFlight(); got != cfg.Capacity-existing {
		t.Fatalf("InFlight=%d, want Capacity-%d", got, existing)
	}
}

// A cache that shrinks between the measurement and the free-space probe was
// discounted AND reported free: the reservation would under-charge exactly
// what disappeared. Any change is refused.
func TestBudgetRefusesACacheThatShrankAfterItWasMeasured(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-shrank", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	p := seedCache(t, cacheDir, "resumed.part", 256<<10)
	removed := false
	probe := func(context.Context) (int64, error) {
		if !removed {
			removed = os.Remove(p) == nil
		}
		return 1 << 40, nil
	}
	coord, err := diskbudget.New(diskbudget.Config{Domain: "test-domain", Probe: probe})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Budget = coord
	if _, err := New(context.Background(), cfg); !errors.Is(err, ErrAdmission) || !removed {
		t.Fatalf("err=%v removed=%v, want ErrAdmission for a cache that shrank after its measurement", err, removed)
	}
	if got := coord.InFlight(); got != 0 {
		t.Fatalf("InFlight=%d, want released", got)
	}
}

// A file's discount never exceeds its size, even when its last block is
// only partly used.
func TestBudgetDiscountsNoMoreThanAResumedFilesSize(t *testing.T) {
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "budget-tiny", pieceLen, []fixtureSpec{{Path: "a.bin", Length: pieceLen}})
	cfg, cacheDir := budgetConfig(t, fx, nil)
	if allocatedBytes(t, seedCache(t, cacheDir, "tiny.part", 1)) == 0 {
		t.Skip("filesystem stores tiny files inline")
	}
	coord := mustCoord(t, 1<<40, 0, 0)
	cfg.Budget = coord
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := coord.InFlight(); got != cfg.Capacity-1 {
		t.Fatalf("InFlight=%d, want Capacity-1", got)
	}
}
