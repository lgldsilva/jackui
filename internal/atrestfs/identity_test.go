package atrestfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func TestIdentityOfDirectoriesAndFiles(t *testing.T) {
	ns, root := testNamespace(t)
	disk := container(t, ns, "alice/Movies/Heat.mkv", 100, true)

	rootID, err := ns.Identity("")
	if err != nil || !rootID.IsDir || len(rootID.Ancestors) != 0 {
		t.Fatalf("root identity = %+v, %v", rootID, err)
	}
	user, err := ns.Identity("alice")
	if err != nil || !user.IsDir {
		t.Fatalf("user dir identity = %+v, %v", user, err)
	}
	if len(user.Ancestors) != 1 || user.Ancestors[0] != rootID.ID {
		t.Fatalf("user ancestors = %v, want [root]", user.Ancestors)
	}
	movies, err := ns.Identity("alice/Movies")
	if err != nil {
		t.Fatal(err)
	}
	file, err := ns.Identity("alice/Movies/Heat.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if file.IsDir {
		t.Fatal("file reported as a directory")
	}
	want := [][16]byte{movies.ID, user.ID, rootID.ID}
	if len(file.Ancestors) != len(want) {
		t.Fatalf("file ancestors = %d, want %d", len(file.Ancestors), len(want))
	}
	for i := range want {
		if file.Ancestors[i] != want[i] {
			t.Fatalf("ancestor %d mismatch", i)
		}
	}
	raw, err := os.ReadFile(disk)
	if err != nil {
		t.Fatal(err)
	}
	h, err := atrest.ParseHeader(raw)
	if err != nil || h.FileID != file.ID {
		t.Fatalf("file id does not match the header: %v", err)
	}
	_ = root
}

func TestIdentityFollowsRename(t *testing.T) {
	ns, _ := testNamespace(t)
	container(t, ns, "alice/A/x.bin", 10, true)
	before, err := ns.Identity("alice/A")
	if err != nil {
		t.Fatal(err)
	}
	if err := ns.Rename("alice/A", "alice/B"); err != nil {
		t.Fatal(err)
	}
	after, err := ns.Identity("alice/B")
	if err != nil {
		t.Fatal(err)
	}
	if before.ID != after.ID {
		t.Fatal("directory identity changed on rename")
	}
	if _, err := ns.Identity("alice/A"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old path: err = %v, want ErrNotExist", err)
	}
}

func TestIdentityRefusesLegacyAndBadPaths(t *testing.T) {
	ns, root := testNamespace(t)
	if err := os.WriteFile(filepath.Join(root, "legacy.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("legacy.txt"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("short legacy file: err = %v, want ErrNoIdentity", err)
	}
	big := make([]byte, atrest.HeaderSize+10)
	if err := os.WriteFile(filepath.Join(root, "legacy.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("legacy.bin"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("legacy file: err = %v, want ErrNoIdentity", err)
	}
	if err := os.Mkdir(filepath.Join(root, "olddir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("olddir"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("legacy dir: err = %v, want ErrNoIdentity", err)
	}
	if _, err := ns.Identity("../x"); err == nil {
		t.Fatal("traversal accepted")
	}
	if _, err := ns.Identity("legacy.bin/below"); err == nil {
		t.Fatal("a file used as a directory was accepted")
	}
	if _, err := ns.Identity("missing/file"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: err = %v", err)
	}
}

func TestIdentityRefusesSymlinkAndDamagedHeader(t *testing.T) {
	ns, root := testNamespace(t)
	disk := container(t, ns, "a.bin", 10, true)
	raw, err := os.ReadFile(disk)
	if err != nil {
		t.Fatal(err)
	}
	raw[4] = 99 // unknown version
	if err := os.WriteFile(disk, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("a.bin"); err == nil || errors.Is(err, ErrNoIdentity) {
		t.Fatalf("damaged header: err = %v, want a format error", err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("link"); err == nil {
		t.Fatal("symlink component accepted")
	}
}

func TestIdentityFailsClosedOnDamagedMarker(t *testing.T) {
	ns, root := testNamespace(t)
	if _, err := ns.EnsureDir("d"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, atrest.MarkerName), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Identity("d"); err == nil {
		t.Fatal("damaged root marker accepted")
	}
}
