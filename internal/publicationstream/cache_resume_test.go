package publicationstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/missinggo/v2/filecache"
	"github.com/anacrolix/torrent/metainfo"
)

// completedPieces lists the cached pieces on disk (file name → size). The
// storage keeps one completed piece per file under <cache>/completed/.
func completedPieces(t *testing.T, cacheDir string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	entries, err := os.ReadDir(filepath.Join(cacheDir, "completed"))
	if err != nil {
		if os.IsNotExist(err) {
			return out
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out[e.Name()] = info.Size()
	}
	return out
}

func samePieces(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestCacheResumeKeepsVerifiedPiecesAndDropsCorruptedOnes is the regression
// for the cached-piece verification at Source start. A new Source (a new
// process) over a populated cache must keep every cached piece whose bytes
// match its hash, so later reads are served from the cache instead of the
// peers, and a client rebuild must not wipe the cache either. A cached piece
// whose bytes were corrupted on disk (same size, wrong content) is dropped.
func TestCacheResumeKeepsVerifiedPiecesAndDropsCorruptedOnes(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	f0 := h.fx.Files[0]
	got := readAll(t, b) // fails the test on anything but a clean EOF
	if int64(len(got)) != f0.Length {
		t.Fatalf("read %d bytes want %d", len(got), f0.Length)
	}
	if err := b.Verify(f0.Length, f0.SHA256); err != nil {
		t.Fatalf("the streamed bytes do not match the fixture digest: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(h.tmp, "cache")
	before := completedPieces(t, cacheDir)
	if int64(len(before))*pieceLen < cacheCap/2 {
		t.Fatalf("only %d cached pieces (%d bytes) after streaming a %d byte file through a %d byte cache", len(before), int64(len(before))*pieceLen, st.Size, cacheCap)
	}
	for name, size := range before {
		if size != pieceLen {
			t.Fatalf("cached piece %s has %d bytes, want %d", name, size, pieceLen)
		}
	}

	// Part 1: a new process keeps every verified piece byte for byte AND
	// serves them with no seeder at all. The seeder is stopped BEFORE the
	// reopen, so the Source's only peer is a dead loopback port: a byte read
	// below can only have come from the cache, and a cache miss would wait
	// for a peer that no longer exists (bounded by the reader's context).
	seed.stop()
	s2 := h.source(t, seed.addr, nil)
	after := completedPieces(t, cacheDir)
	if !samePieces(after, before) {
		t.Fatalf("starting a Source over the cache changed the cached pieces: %d before, %d after", len(before), len(after))
	}
	if got := s2.torrent.BytesCompleted(); got < int64(len(before))*pieceLen {
		t.Fatalf("torrent reports %d completed bytes, want ≥ %d (cached pieces not recognised)", got, int64(len(before))*pieceLen)
	}
	// Piece files are named by their v1 hash: map them to piece indexes.
	mi, err := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	cached := map[int]bool{}
	for i, n := 0, info.NumPieces(); i < n; i++ {
		h := info.Piece(i).V1Hash()
		if _, ok := after[hex.EncodeToString(h.UnwrapPtr()[:])]; ok {
			cached[i] = true
		}
	}
	if len(cached) != len(after) {
		t.Fatalf("mapped %d of %d cached piece files to piece indexes", len(cached), len(after))
	}
	readCachedPieceWithoutSeeder(t, s2, h, cached)
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}

	// Part 2: one corrupted piece (same size, wrong bytes) is dropped, the
	// others survive.
	names := make([]string, 0, len(before))
	for name := range before {
		names = append(names, name)
	}
	sort.Strings(names)
	bad := filepath.Join(cacheDir, "completed", names[0])
	if err := os.WriteFile(bad, bytes.Repeat([]byte{0xff}, int(pieceLen)), 0o600); err != nil {
		t.Fatal(err)
	}
	s3 := h.source(t, seed.addr, nil)
	defer s3.Close()
	after = completedPieces(t, cacheDir)
	want := len(before) - 1
	if _, kept := after[names[0]]; kept || len(after) != want {
		t.Fatalf("corrupted piece kept=%v, %d cached pieces after start, want %d", kept, len(after), want)
	}
	for _, name := range names[1:] {
		if after[name] != before[name] {
			t.Fatalf("piece %s changed: %d bytes, want %d", name, after[name], before[name])
		}
	}
	if got := s3.torrent.BytesCompleted(); got < int64(want)*pieceLen {
		t.Fatalf("torrent reports %d completed bytes after dropping one piece, want ≥ %d", got, int64(want)*pieceLen)
	}

	// Part 3: a client rebuild (stall recovery over the same storage) must not
	// wipe the cache either.
	if installed, err := s3.rebuild(s3.ctx); err != nil || !installed {
		t.Fatalf("rebuild over the populated cache: installed=%v err=%v", installed, err)
	}
	if got := completedPieces(t, cacheDir); !samePieces(got, after) {
		t.Fatalf("rebuilding the client changed the cached pieces: %d before, %d after", len(after), len(got))
	}
}

// readCachedPieceWithoutSeeder rereads one cached piece of file 0 through the
// Source's own torrent reader, with a bounded context, and compares the bytes
// with the fixture. The caller must have made sure no seeder is reachable: a
// cache miss then ends with the context's error instead of passing.
func readCachedPieceWithoutSeeder(t *testing.T, s *Source, h *harness, cached map[int]bool) {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	f0 := s.torrent.Files()[0]
	// The highest cached piece that lies entirely inside file 0.
	pick, off, length := -1, int64(-1), int64(0)
	for i, n := 0, info.NumPieces(); i < n; i++ {
		mp := info.Piece(i)
		if cached[i] && mp.Offset() >= 0 && mp.Offset()+mp.Length() <= f0.Length() {
			pick, off, length = i, mp.Offset(), mp.Length()
		}
	}
	if pick < 0 {
		t.Fatal("no cached piece lies inside file 0")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := f0.NewReader()
	r.SetContext(ctx)
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatalf("reading cached piece %d at offset %d without a seeder: %v (the cached bytes are not served)", pick, off, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	want := fixtureBytes(t, h, h.fx.Files[0])[off : off+length]
	if !bytes.Equal(buf, want) {
		t.Fatalf("cached piece %d (offset %d, %d bytes) served bytes that differ from the fixture", pick, off, length)
	}
	t.Logf("piece %d at offset %d (%d bytes) served from the cache with the seeder stopped", pick, off, length)
}

// TestNewRefusesAPreexistingCacheAboveCapacityBeforeRehashing is the
// regression for the oversized pre-existing cache. NewCache indexes the
// directory with no limit and SetCapacity only moves the limit, so a cache
// holding more than the configured Capacity (an operator lowered it between
// runs) used to be accepted and re-hashed whole, then trimmed by the next
// write. New now fails closed before the client starts: nothing is re-hashed
// (a corrupted cached piece is still there, untouched), nothing is deleted,
// and the same cache opens again as soon as Capacity covers it. The
// precondition is measured on the filecache index New itself reads, not on
// the directory's physical size.
func TestNewRefusesAPreexistingCacheAboveCapacityBeforeRehashing(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	readAll(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(h.tmp, "cache")
	before := completedPieces(t, cacheDir)
	names := make([]string, 0, len(before))
	for name := range before {
		names = append(names, name)
	}
	sort.Strings(names)
	// One cached piece corrupted on disk (same size, wrong bytes): a re-hash
	// would drop it, so its survival is the proof that the refused New
	// re-hashed nothing. The snapshot carries every entry's content hash, so
	// a same-size overwrite or a change anywhere outside completed/ — which
	// the piece list above could not see — is caught too.
	bad := filepath.Join(cacheDir, "completed", names[0])
	if err := os.WriteFile(bad, bytes.Repeat([]byte{0xff}, int(pieceLen)), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupted := completedPieces(t, cacheDir)
	// Precondition: the corrupted bytes are in place — same size, a content
	// hash different from the piece the first pass left on disk.
	tree := dirSnapshot(t, cacheDir)
	rel := filepath.Join("completed", names[0])
	if tree[rel].size != pieceLen {
		t.Fatalf("precondition: the corrupted piece %s is not on disk as written: %+v", names[0], tree[rel])
	}
	wantSum := sha256.Sum256(bytes.Repeat([]byte{0xff}, int(pieceLen)))
	if tree[rel].sha256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("precondition: the corrupted piece %s does not hold the bytes written: %+v", names[0], tree[rel])
	}

	const smaller = cacheCap / 4
	fc, err := filecache.NewCache(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if filled := fc.Info().Filled; filled <= smaller {
		t.Fatalf("precondition: the cache index holds %d bytes, want more than %d", filled, smaller)
	}

	refused, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: cacheDir, Capacity: smaller, Peers: []string{seed.addr}})
	if refused != nil {
		_ = refused.Close()
		t.Fatal("New accepted a pre-existing cache above the configured capacity")
	}
	if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "above the configured capacity") {
		t.Fatalf("New err=%v want ErrAdmission naming the oversized cache", err)
	}
	if got := completedPieces(t, cacheDir); !samePieces(got, corrupted) || len(got) != len(corrupted) {
		t.Fatalf("the refused New changed the cache: %d pieces before (one corrupted), %d after", len(corrupted), len(got))
	}
	// Every entry, by type, size and content hash: the corrupted piece is
	// still the corrupted bytes, and nothing outside completed/ changed.
	assertUntouched(t, "cache dir after the refusal for excess capacity", cacheDir, tree)
	if _, err := os.Stat(bad); err != nil {
		t.Fatalf("the corrupted cached piece was deleted or dropped by the refused New: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "completed", names[len(names)-1])); err != nil {
		t.Fatalf("a healthy cached piece was deleted by the refused New: %v", err)
	}

	// Nothing was lost by the refusal: with Capacity covering it again, the
	// same cache opens, re-hashes, and drops exactly the corrupted piece.
	s2 := h.source(t, seed.addr, nil)
	defer s2.Close()
	after := completedPieces(t, cacheDir)
	if _, kept := after[names[0]]; kept || len(after) != len(before)-1 {
		t.Fatalf("after the refusal: corrupted piece kept=%v, %d cached pieces, want %d", kept, len(after), len(before)-1)
	}
	for _, name := range names[1:] {
		if after[name] != before[name] {
			t.Fatalf("piece %s changed: %d bytes, want %d", name, after[name], before[name])
		}
	}
	if got := s2.torrent.BytesCompleted(); got < int64(len(before)-1)*pieceLen {
		t.Fatalf("torrent reports %d completed bytes, want ≥ %d", got, int64(len(before)-1)*pieceLen)
	}
}

// snapEntry is one entry of a directory snapshot: its type, its size and,
// for a regular file, the SHA-256 of its content, so an overwrite of the
// same size or a newly created directory is seen as a change.
type snapEntry struct {
	kind   string // "dir", "file", or the entry's mode for anything else
	size   int64
	sha256 string
}

// dirSnapshot lists EVERY entry under root (relative path → type, size and
// content hash), so a test can prove a refused New left a directory exactly
// as found: no removal, no same-size overwrite, no directory created.
func dirSnapshot(t *testing.T, root string) map[string]snapEntry {
	t.Helper()
	out := map[string]snapEntry{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		e := snapEntry{kind: d.Type().String(), size: fi.Size()}
		switch {
		case d.IsDir():
			e.kind = "dir"
		case d.Type().IsRegular():
			e.kind = "file"
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			e.sha256 = hex.EncodeToString(sum[:])
		}
		out[rel] = e
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sameSnapshot reports whether two snapshots agree on every entry.
func sameSnapshot(a, b map[string]snapEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// assertUntouched fails the test when root's tree differs from want.
func assertUntouched(t *testing.T, what, root string, want map[string]snapEntry) {
	t.Helper()
	got := dirSnapshot(t, root)
	if sameSnapshot(got, want) {
		return
	}
	for k, v := range got {
		if w, ok := want[k]; !ok || w != v {
			t.Logf("%s: %s changed: now %+v, was %+v", what, k, v, w)
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			t.Logf("%s: %s removed", what, k)
		}
	}
	t.Fatalf("%s changed: %d entries before, %d after", what, len(want), len(got))
}

// TestNewRefusesACacheDirReachedThroughASymlink is the regression for the
// link bypass of the pre-existing-cache check. The filecache scan does not
// follow a symlink: given a link to an 8 MiB cache it accounted the link
// (4 KiB), and New accepted the oversized cache at a quarter of its capacity.
// A CacheDir with a link anywhere on its path — the final component or an
// ancestor — is now refused before anything opens the cache, whatever the
// capacity; the refusal removes nothing from the target directory; and the
// real path still opens.
func TestNewRefusesACacheDirReachedThroughASymlink(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	readAll(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(h.tmp, "cache")
	before := dirSnapshot(t, cacheDir)
	if int64(len(completedPieces(t, cacheDir)))*pieceLen < cacheCap/2 {
		t.Fatalf("precondition: only %d cached pieces after streaming", len(completedPieces(t, cacheDir)))
	}
	link := filepath.Join(h.tmp, "cache-link") // the final component is a link
	if err := os.Symlink(cacheDir, link); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(h.tmp, "root-link") // an ancestor is a link
	if err := os.Symlink(h.tmp, rootLink); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"final component is a link", link},
		{"ancestor is a link", filepath.Join(rootLink, "cache")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The oversized cache at a quarter of its capacity is the bypass
			// itself; at full capacity the only reason left to refuse is the
			// link. Both must be refused, naming the link.
			for _, capacity := range []int64{cacheCap / 4, cacheCap} {
				refused, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: tc.dir, Capacity: capacity, Peers: []string{seed.addr}})
				if refused != nil {
					_ = refused.Close()
					t.Fatalf("New accepted %s through a link (capacity %d)", tc.dir, capacity)
				}
				if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "symbolic link") {
					t.Fatalf("New(%s, capacity %d) err=%v want ErrAdmission naming the symbolic link", tc.dir, capacity, err)
				}
				// After EVERY refusal: types, sizes and content hashes unchanged.
				assertUntouched(t, "cache dir after a refused New", cacheDir, before)
			}
		})
	}
	// Control: the real path, at full capacity, still opens over the same cache.
	s2 := h.source(t, seed.addr, nil)
	defer s2.Close()
	assertUntouched(t, "cache dir after opening the real path", cacheDir, before)
}

// TestNewValidatesTheCacheDirBeforeCreatingAnything is the regression for
// the ORDER of the checks: MkdirAll used to run on the RAW path before the
// link check, so a missing destination under a symlinked ancestor was
// created inside the link's target and only then refused, and ".." was
// cleaned by filepath.Abs after creation had used the uncleaned path. Now a
// CacheDir containing ".." is refused outright, the existing prefix of the
// path is inspected before anything is created, and a refusal creates
// nothing anywhere.
func TestNewValidatesTheCacheDirBeforeCreatingAnything(t *testing.T) {
	h := newHarness(t, standardSpecs)
	dead := deadLoopbackAddr(t)
	t.Run("missing destination under a linked ancestor", func(t *testing.T) {
		target := realTempDir(t)
		before := dirSnapshot(t, target)
		link := filepath.Join(h.tmp, "root-link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(link, "created", "cache") // none of it exists
		s, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: dir, Capacity: cacheCap, Peers: []string{dead}})
		if s != nil {
			_ = s.Close()
			t.Fatal("New accepted a missing cache dir under a symlinked ancestor")
		}
		if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("New err=%v want ErrAdmission naming the symbolic link", err)
		}
		// Nothing was created in the link's target.
		assertUntouched(t, "link target after a refused New", target, before)
		if _, err := os.Stat(filepath.Join(target, "created")); !os.IsNotExist(err) {
			t.Fatalf("the refused New created directories in the link target (stat err=%v)", err)
		}
	})
	t.Run("dot-dot in the path", func(t *testing.T) {
		before := dirSnapshot(t, h.tmp)
		// Built by hand: filepath.Join would clean the ".." away.
		dir := h.tmp + string(filepath.Separator) + "x" + string(filepath.Separator) + ".." + string(filepath.Separator) + "cache"
		if !hasDotDot(dir) {
			t.Fatal("test fixture: the path carries no .. element")
		}
		s, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: dir, Capacity: cacheCap, Peers: []string{dead}})
		if s != nil {
			_ = s.Close()
			t.Fatal("New accepted a cache dir containing ..")
		}
		if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "..") {
			t.Fatalf("New err=%v want ErrAdmission naming the .. element", err)
		}
		assertUntouched(t, "tmp after a refused .. path", h.tmp, before)
	})
	t.Run("control: a missing destination under a real path is created", func(t *testing.T) {
		dir := filepath.Join(realTempDir(t), "created", "cache")
		s, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: dir, Capacity: cacheCap, Peers: []string{dead}})
		if err != nil {
			t.Fatalf("New refused a plain missing cache dir: %v", err)
		}
		defer s.Close()
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Fatalf("cache dir not created as a 0700 directory: fi=%v err=%v", fi, err)
		}
		if s.cfg.CacheDir != dir {
			t.Fatalf("source uses %q, want the validated path %q", s.cfg.CacheDir, dir)
		}
	})
}

// TestNewRefusesSymlinksInsideThePreexistingCache is the regression for the
// links INSIDE the cache tree: the filecache scan does not follow a link (its
// content escapes the capacity check) while the storage opens pieces through
// it (a piece rejected by the re-hash could be deleted outside the cache).
// A link anywhere inside the pre-existing tree — a linked file among the
// pieces, a linked subdirectory — is refused before the cache is handed to
// the dependency, whatever the capacity; the cache and the link's target are
// left exactly as found; and without the link the same cache opens.
func TestNewRefusesSymlinksInsideThePreexistingCache(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	readAll(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(h.tmp, "cache")
	clean := dirSnapshot(t, cacheDir)
	// The link's target lives outside the cache and must never be touched.
	outside := realTempDir(t)
	if err := os.WriteFile(filepath.Join(outside, "piece-copy"), bytes.Repeat([]byte{0x5a}, int(pieceLen)), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideBefore := dirSnapshot(t, outside)
	for _, tc := range []struct {
		name string
		link string
		to   string
	}{
		{"linked file among the pieces", filepath.Join(cacheDir, "completed", "zz-outside"), filepath.Join(outside, "piece-copy")},
		{"linked subdirectory", filepath.Join(cacheDir, "extra-dir"), outside},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Symlink(tc.to, tc.link); err != nil {
				t.Fatal(err)
			}
			withLink := dirSnapshot(t, cacheDir)
			for _, capacity := range []int64{cacheCap / 4, cacheCap} {
				refused, err := New(context.Background(), Config{Metainfo: h.fx.Metainfo, CacheDir: cacheDir, Capacity: capacity, Peers: []string{seed.addr}})
				if refused != nil {
					_ = refused.Close()
					t.Fatalf("New accepted a cache tree containing the link %s (capacity %d)", tc.link, capacity)
				}
				if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "symbolic link") {
					t.Fatalf("New(capacity %d) err=%v want ErrAdmission naming the symbolic link inside the cache", capacity, err)
				}
				// After EVERY refusal: the cache and the link's target unchanged.
				assertUntouched(t, "cache dir after a refused New", cacheDir, withLink)
				assertUntouched(t, "link target after a refused New", outside, outsideBefore)
			}
			if err := os.Remove(tc.link); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Without the links the same cache opens again.
	s2 := h.source(t, seed.addr, nil)
	defer s2.Close()
	assertUntouched(t, "cache dir after opening without links", cacheDir, clean)
}

// TestNewRefusesAnInvalidCapacityOrReadaheadBeforeTouchingTheCache is the
// regression for the ORDER of the capacity/readahead validation. It used to
// run only AFTER startClient, i.e. after the cache was opened and re-hashed:
// with a cache holding at most Capacity bytes (so the oversized-cache check
// passed) and a Readahead below one piece, New re-hashed the pieces, DROPPED a
// corrupted one, and only then refused the config. Now the check is made on
// the metainfo's piece length before anything is created, opened or hashed:
// the cache — corrupted piece included — is left exactly as found, a missing
// cache directory is not created, and a valid config over the same cache
// still opens and drops exactly the corrupted piece.
func TestNewRefusesAnInvalidCapacityOrReadaheadBeforeTouchingTheCache(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	readAll(t, b)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(h.tmp, "cache")
	before := completedPieces(t, cacheDir)
	names := make([]string, 0, len(before))
	for name := range before {
		names = append(names, name)
	}
	sort.Strings(names)
	bad := filepath.Join(cacheDir, "completed", names[0])
	if err := os.WriteFile(bad, bytes.Repeat([]byte{0xff}, int(pieceLen)), 0o600); err != nil {
		t.Fatal(err)
	}
	tree := dirSnapshot(t, cacheDir)

	// Precondition for the ORDER asserted below: the cache holds more than
	// the largest Capacity the two lowering cases use (lowered), so the
	// oversized-cache refusal WOULD apply to them — the negative assertion
	// ("not above the configured capacity") is what proves the moved
	// validation runs first. Measured on the filecache index New itself
	// reads, not on the directory's physical size.
	const lowered = 4 * pieceLen
	fc, err := filecache.NewCache(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if filled := fc.Info().Filled; filled <= lowered {
		t.Fatalf("precondition: the cache index holds %d bytes, want more than %d", filled, lowered)
	}

	// Every config below is invalid only in Capacity/Readahead. For the three
	// that keep cacheCap, the oversized-cache refusal is NOT what stops it
	// (the cache holds ≤ cacheCap); for the two that lower Capacity below
	// what the cache holds, that refusal would ALSO apply — but the moved
	// validation runs before the cache is even looked at, so the error names
	// the Capacity/Readahead rule and never the oversized cache. Each case
	// isolates ONE rule: "below four pieces" sets Readahead = one piece so
	// the readahead rule does not fire first (with the default Readahead of
	// zero it would, and the test would stay green without the four-piece
	// check).
	cases := []struct {
		name    string
		mutate  func(*Config)
		want    string
		notWant string
	}{
		{"readahead below one piece", func(c *Config) { c.Readahead = pieceLen - 1 }, "readahead must be ≥ one piece", ""},
		{"negative readahead", func(c *Config) { c.Readahead = -pieceLen }, "readahead must be ≥ one piece", ""},
		{"capacity below two readaheads", func(c *Config) { c.Capacity = lowered; c.Readahead = 3 * pieceLen }, "2× readahead", "above the configured capacity"},
		{"capacity below four pieces", func(c *Config) { c.Capacity = lowered - 1; c.Readahead = pieceLen }, "≥ 4 pieces", "above the configured capacity"},
		{"readahead whose double overflows", func(c *Config) { c.Readahead = math.MaxInt64/2 + 1 }, "2× readahead", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Metainfo: h.fx.Metainfo, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{seed.addr}}
			tc.mutate(&cfg)
			refused, err := New(context.Background(), cfg)
			if refused != nil {
				_ = refused.Close()
				t.Fatalf("New accepted an invalid Capacity/Readahead config")
			}
			if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New err=%v want ErrAdmission mentioning %q", err, tc.want)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Fatalf("New err=%v: the oversized-cache refusal fired before the Capacity/Readahead rule", err)
			}
			// Types, sizes and content hashes of EVERY entry unchanged: the
			// corrupted piece was not dropped and nothing was rewritten.
			assertUntouched(t, "cache dir after a refused New", cacheDir, tree)
		})
	}

	// A missing cache directory is not created for an invalid config either.
	t.Run("missing cache dir is not created", func(t *testing.T) {
		parent := realTempDir(t)
		parentBefore := dirSnapshot(t, parent)
		dir := filepath.Join(parent, "created", "cache")
		cfg := Config{Metainfo: h.fx.Metainfo, CacheDir: dir, Capacity: cacheCap, Peers: []string{seed.addr}, Readahead: pieceLen - 1}
		refused, err := New(context.Background(), cfg)
		if refused != nil {
			_ = refused.Close()
			t.Fatal("New accepted an invalid Readahead with a missing cache dir")
		}
		if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "readahead must be ≥ one piece") {
			t.Fatalf("New err=%v want ErrAdmission naming the readahead", err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("the refused New created the cache dir (stat err=%v)", err)
		}
		assertUntouched(t, "parent after a refused New", parent, parentBefore)
	})

	// Production behaviour with a valid config is unchanged: the same cache
	// opens, re-hashes, and drops exactly the corrupted piece (the whole
	// tree is the snapshot minus that one file).
	s2 := h.source(t, seed.addr, nil)
	defer s2.Close()
	want := make(map[string]snapEntry, len(tree)-1)
	for k, v := range tree {
		if k != filepath.Join("completed", names[0]) {
			want[k] = v
		}
	}
	assertUntouched(t, "cache dir after opening with a valid config", cacheDir, want)
	if got := s2.torrent.BytesCompleted(); got < int64(len(before)-1)*pieceLen {
		t.Fatalf("torrent reports %d completed bytes, want ≥ %d", got, int64(len(before)-1)*pieceLen)
	}
}

// TestNewAdmitsCapacityEqualToTwiceReadahead pins the ACCEPTANCE side of the
// boundary through New itself, with an empty cache directory and a dead
// loopback peer: nothing is streamed and nothing large is allocated, the
// capacity is only a bound. Capacity == 2×Readahead (with four pieces) is
// admitted and the configured Readahead is the one the Source reports; one
// byte more of Readahead is refused naming the 2× rule, and the refusal
// leaves the empty cache directory as found.
func TestNewAdmitsCapacityEqualToTwiceReadahead(t *testing.T) {
	h := newHarness(t, standardSpecs)
	dead := deadLoopbackAddr(t)
	cfg := Config{Metainfo: h.fx.Metainfo, CacheDir: filepath.Join(realTempDir(t), "cache"), Capacity: 4 * pieceLen, Readahead: 2 * pieceLen, Peers: []string{dead}}
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New refused Capacity == 2×Readahead over an empty cache: %v", err)
	}
	// Close is idempotent: the cleanup guarantees the client is released even
	// when an assertion below fails; the explicit Close before the snapshot
	// still runs first.
	t.Cleanup(func() { _ = s.Close() })
	if got := s.Readahead(); got != 2*pieceLen {
		t.Fatalf("readahead=%d want the configured %d", got, 2*pieceLen)
	}
	if got := s.Stats().CacheCapacity; got != 4*pieceLen {
		t.Fatalf("cache capacity=%d want %d", got, 4*pieceLen)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	empty := dirSnapshot(t, cfg.CacheDir)

	// One byte past the boundary: refused, nothing touched.
	over := cfg
	over.Readahead = 2*pieceLen + 1
	refused, err := New(context.Background(), over)
	if refused != nil {
		_ = refused.Close()
		t.Fatal("New accepted Readahead > Capacity/2")
	}
	if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "2× readahead") {
		t.Fatalf("New err=%v want ErrAdmission naming the 2× readahead rule", err)
	}
	assertUntouched(t, "empty cache dir after a refused New", cfg.CacheDir, empty)
}

// TestEffectiveReadaheadBoundaries is the static check of the Capacity /
// Readahead arithmetic at the representable limits, where no real cache can
// go: equality is admitted on both rules (Capacity == 2×Readahead and
// Capacity == 4 pieces), one unit past it is refused, and no input makes an
// overflow skip a rule (a Readahead whose double wraps negative, a piece
// length near MaxInt64).
func TestEffectiveReadaheadBoundaries(t *testing.T) {
	const maxI = int64(math.MaxInt64)
	bigPiece := maxI / 4 // 4× it is representable; MaxInt64/4+1 would not be
	cases := []struct {
		name             string
		capacity, ra, pc int64
		wantRA           int64  // when admitted
		wantErr          string // substring of the refusal; empty = admitted
	}{
		{"default readahead rounds Capacity/4 down to whole pieces", 8*miB + 4, 0, pieceLen, 2 * miB, ""},
		{"default readahead at the representable maximum", maxI, 0, 1, maxI / 4, ""},
		{"capacity equal to two readaheads and four pieces", 4 * pieceLen, 2 * pieceLen, pieceLen, 2 * pieceLen, ""},
		{"capacity equal to two readaheads at the representable maximum", maxI - 1, (maxI - 1) / 2, maxI / 8, (maxI - 1) / 2, ""},
		{"max capacity with half of it as readahead", maxI, maxI / 2, bigPiece, maxI / 2, ""},
		// Capacity holds four pieces (so the four-piece rule passes) and
		// readahead is one byte past Capacity/2: only the 2× rule refuses.
		{"one byte below two readaheads", 4*pieceLen + 1, 2*pieceLen + 1, pieceLen, 0, "2× readahead"},
		{"one byte below two readaheads at the representable maximum", maxI - 2, (maxI - 1) / 2, maxI / 8, 0, "2× readahead"},
		{"readahead above half the max capacity", maxI, maxI/2 + 1, 1, 0, "2× readahead"},
		{"readahead whose double wraps negative", maxI, maxI/2 + 1, bigPiece, 0, "2× readahead"},
		{"readahead above the capacity", maxI, maxI, bigPiece, 0, "2× readahead"},
		{"capacity exactly four pieces", 4 * pieceLen, pieceLen, pieceLen, pieceLen, ""},
		{"one byte below four pieces", 4*pieceLen - 1, pieceLen, pieceLen, 0, "≥ 4 pieces"},
		// Four pieces of this length are not representable. Readahead is given
		// explicitly (one piece, and ≤ Capacity/2): with the default of zero it
		// would round to zero and the readahead rule would refuse first.
		{"four pieces of the biggest piece are not representable", maxI, bigPiece + 1, bigPiece + 1, 0, "≥ 4 pieces"},
		{"readahead one byte below a piece", 8 * miB, pieceLen - 1, pieceLen, 0, "readahead must be ≥ one piece"},
		{"negative readahead", 8 * miB, -1, pieceLen, 0, "readahead must be ≥ one piece"},
		{"zero capacity", 0, 0, pieceLen, 0, "capacity"},
		{"negative capacity", -1, 0, pieceLen, 0, "capacity"},
		{"non-positive piece length", 8 * miB, 0, 0, 0, "piece"},
		{"negative piece length", 8 * miB, 0, -pieceLen, 0, "piece"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ra, err := effectiveReadahead(tc.capacity, tc.ra, tc.pc)
			if tc.wantErr == "" {
				if err != nil || ra != tc.wantRA {
					t.Fatalf("effectiveReadahead(%d, %d, %d) = %d, %v; want %d, nil", tc.capacity, tc.ra, tc.pc, ra, err, tc.wantRA)
				}
				return
			}
			if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("effectiveReadahead(%d, %d, %d) = %d, %v; want ErrAdmission mentioning %q", tc.capacity, tc.ra, tc.pc, ra, err, tc.wantErr)
			}
		})
	}
}
