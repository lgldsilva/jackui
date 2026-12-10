package atrestfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func newKeyByte(b byte) []byte { return bytes.Repeat([]byte{b}, atrest.KeySize) }

// rotationTree builds a namespace with nested protected directories, sealed
// containers, an adopted legacy directory and a legacy plaintext file.
func rotationTree(t *testing.T) (*Namespace, string, map[string][]byte) {
	t.Helper()
	ns, root := testNamespace(t)
	want := map[string][]byte{}
	for i, rel := range []string{"a.bin", "alice/Movies/Heat/heat.mkv", "alice/Movies/x.bin", "bob/b.bin", "bob/deep/er/z.bin"} {
		data := bytes.Repeat([]byte{byte(i + 1)}, 1000+i*7)
		sealedContainer(t, ns, rel, data)
		want[rel] = data
	}
	if err := os.MkdirAll(filepath.Join(root, "Legacy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.EnsureDir("Legacy"); err != nil { // adopts in place
		t.Fatal(err)
	}
	sealedContainer(t, ns, "Legacy/in.bin", []byte("inside an adopted dir"))
	want["Legacy/in.bin"] = []byte("inside an adopted dir")
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte("legacy plaintext"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ns, root, want
}

// sealedContainer writes data as a finished container at rel.
func sealedContainer(t *testing.T, ns *Namespace, rel string, data []byte) {
	t.Helper()
	disk, err := ns.EnsureFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, err := atrest.Create(f, int64(len(data)), ns.scopeKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// readThrough opens rel under key and returns its plaintext.
func readThrough(t *testing.T, root string, key []byte, rel string) []byte {
	t.Helper()
	ns, err := OpenExisting(root, key)
	if err != nil {
		t.Fatalf("open namespace: %v", err)
	}
	disk, err := ns.Resolve(rel)
	if err != nil {
		t.Fatalf("resolve %s: %v", rel, err)
	}
	f, err := os.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(f, raw); err != nil {
		t.Fatal(err)
	}
	h, err := atrest.ParseHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	fk, err := atrest.UnwrapFileKey(raw, key)
	if err != nil {
		t.Fatalf("unwrap %s: %v", rel, err)
	}
	out := make([]byte, h.PlaintextSize)
	if _, err := atrest.NewReader(f, h, fk).ReadAt(out, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("read %s: %v", rel, err)
	}
	return out
}

// assertRotated proves the whole tree opens with newKey and not with oldKey.
func assertRotated(t *testing.T, root string, oldKey, newKey []byte, want map[string][]byte) {
	t.Helper()
	for rel, data := range want {
		if got := readThrough(t, root, newKey, rel); !bytes.Equal(got, data) {
			t.Fatalf("%s: content changed", rel)
		}
	}
	if _, err := OpenExisting(root, oldKey); err == nil {
		t.Fatal("the old key still opens the root")
	}
	ns, err := OpenExisting(root, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "plain.txt")); err != nil || string(b) != "legacy plaintext" {
		t.Fatalf("legacy plaintext touched: %q %v", b, err)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	sort.Strings(names)
	if want := []string{"Legacy", "a.bin", "alice", "bob", "plain.txt"}; len(names) != len(want) {
		t.Fatalf("root listing = %v", names)
	}
	assertNoJournals(t, root)
}

func assertNoJournals(t *testing.T, root string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && hasTempPrefix(d.Name()) {
			t.Fatalf("leftover %s", p)
		}
		return nil
	})
}

func TestRotationRewritesEverythingButContent(t *testing.T) {
	ns, root, want := rotationTree(t)
	oldKey := append([]byte(nil), ns.scopeKey...)
	newKey := newKeyByte(0x42)
	rot, err := NewRotation(root, oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	total, err := rot.CountFiles(context.Background())
	if err != nil || total != int64(len(want)) {
		t.Fatalf("CountFiles = %d, %v; want %d", total, err, len(want))
	}
	var visited []string
	rot.OnFile = func(rel string) { visited = append(visited, rel) }
	if err := rot.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(visited) != len(want) {
		t.Fatalf("visited %d files, want %d", len(visited), len(want))
	}
	assertRotated(t, root, oldKey, newKey, want)
	// A second run is a no-op (the root marker already opens with the new key).
	visited = nil
	if err := rot.Run(context.Background()); err != nil || len(visited) != 0 {
		t.Fatalf("second run: visited %d, %v", len(visited), err)
	}
}

// TestRotationResumesFromEveryInterruptionPoint stops the rotation after k
// files for every k, then resumes it with a fresh Rotation (a restart), and
// proves the tree always ends fully rotated with identical content.
func TestRotationResumesFromEveryInterruptionPoint(t *testing.T) {
	_, _, want := rotationTree(t)
	for k := 1; k <= len(want); k++ {
		ns, root, _ := rotationTree(t)
		oldKey := append([]byte(nil), ns.scopeKey...)
		newKey := newKeyByte(0x42)
		ctx, cancel := context.WithCancel(context.Background())
		first, err := NewRotation(root, oldKey, newKey)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		first.OnFile = func(string) {
			if n++; n == k {
				cancel()
			}
		}
		if err := first.Run(ctx); k < len(want) && !errors.Is(err, context.Canceled) {
			t.Fatalf("k=%d: interrupted run err = %v", k, err)
		}
		cancel()
		resumed, err := NewRotation(root, oldKey, newKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := resumed.Run(context.Background()); err != nil {
			t.Fatalf("k=%d: resume: %v", k, err)
		}
		assertRotated(t, root, oldKey, newKey, want)
	}
}

// renamedForRotation moves rel's container to its new-key name, the state a
// rotation reaches before it rewraps headers, and returns the new disk path.
func renamedForRotation(t *testing.T, ns *Namespace, rot *Rotation, rel string) string {
	t.Helper()
	disk, err := ns.Resolve(rel)
	if err != nil {
		t.Fatal(err)
	}
	dirID, _, err := ns.readMetaLocked(filepath.Dir(disk))
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(filepath.Dir(disk), atrest.DiskName(rot.newNames, dirID, filepath.Base(rel)))
	if err := os.Rename(disk, moved); err != nil {
		t.Fatal(err)
	}
	return moved
}

func TestRotationRepairsATornHeaderFromItsJournal(t *testing.T) {
	ns, root, want := rotationTree(t)
	oldKey := append([]byte(nil), ns.scopeKey...)
	newKey := newKeyByte(0x42)
	rot, err := NewRotation(root, oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	// Crash after the entry was renamed, the journal written, and mid-way
	// through the header write.
	disk := renamedForRotation(t, ns, rot, "a.bin")
	original, err := readHeader(disk)
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(filepath.Dir(disk), journalPrefix+filepath.Base(disk))
	if err := writeAtomic(journal, original); err != nil {
		t.Fatal(err)
	}
	torn := append([]byte(nil), original...)
	for i := 40; i < 100; i++ {
		torn[i] ^= 0xff
	}
	if err := writeHeader(disk, torn); err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertRotated(t, root, oldKey, newKey, want)
}

func TestRotationDropsAStaleJournal(t *testing.T) {
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readHeader(disk)
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(filepath.Dir(disk), journalPrefix+filepath.Base(disk))
	if err := writeAtomic(journal, raw); err != nil {
		t.Fatal(err)
	}
	if err := rewrapHeader(disk, ns.scopeKey, newKeyByte(0x42)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale journal kept: %v", err)
	}
}

func TestRotationFailsClosed(t *testing.T) {
	ns, root, _ := rotationTree(t)
	oldKey := append([]byte(nil), ns.scopeKey...)
	newKey := newKeyByte(0x42)
	if _, err := NewRotation(root, oldKey, oldKey); err == nil {
		t.Fatal("same key accepted")
	}
	if _, err := NewRotation(root, oldKey[:5], newKey); err == nil {
		t.Fatal("short key accepted")
	}
	wrong, err := NewRotation(root, newKeyByte(0x09), newKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.Run(context.Background()); err == nil {
		t.Fatal("rotation with the wrong old key succeeded")
	}
	empty, err := NewRotation(t.TempDir(), oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := empty.Run(context.Background()); err == nil {
		t.Fatal("rotation of an unmarked directory succeeded")
	}
	// A conflicting new name blocks rather than overwrites.
	rot, err := NewRotation(root, oldKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	dirID, _, err := ns.readMetaLocked(root)
	if err != nil {
		t.Fatal(err)
	}
	clash := filepath.Join(root, atrest.DiskName(rot.newNames, dirID, "a.bin"))
	if err := os.WriteFile(clash, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); !errors.Is(err, ErrRotateConflict) {
		t.Fatalf("conflict: err = %v", err)
	}
}

func TestRotationJournalAndHeaderBothDamaged(t *testing.T) {
	ns, root, _ := rotationTree(t)
	rot, err := NewRotation(root, ns.scopeKey, newKeyByte(0x42))
	if err != nil {
		t.Fatal(err)
	}
	disk := renamedForRotation(t, ns, rot, "a.bin")
	journal := filepath.Join(filepath.Dir(disk), journalPrefix+filepath.Base(disk))
	garbage := bytes.Repeat([]byte{7}, atrest.HeaderSize)
	copy(garbage, atrest.Magic)
	if err := writeAtomic(journal, garbage); err != nil {
		t.Fatal(err)
	}
	if err := writeHeader(disk, garbage); err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); !errors.Is(err, atrest.ErrDamage) {
		t.Fatalf("err = %v, want ErrDamage", err)
	}
}

func TestReclaimKeepsRotationJournals(t *testing.T) {
	_, root, _ := rotationTree(t)
	journal := filepath.Join(root, journalPrefix+"abc")
	if err := os.WriteFile(journal, []byte("j"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tempName.MatchString(filepath.Base(journal)) || stagingName.MatchString(filepath.Base(journal)) {
		t.Fatal("the boot reclaim would delete a rotation journal")
	}
}
