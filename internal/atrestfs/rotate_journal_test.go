package atrestfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// journalFixture returns a container's disk path, its journal path and its
// current (old-key) header.
func journalFixture(t *testing.T) (*Namespace, string, string, []byte) {
	t.Helper()
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readHeader(disk)
	if err != nil {
		t.Fatal(err)
	}
	return ns, disk, filepath.Join(filepath.Dir(disk), journalPrefix+filepath.Base(disk)), raw
}

// A torn header (opens with neither key) is restored from the journal, and the
// file key survives under the new key afterwards.
func TestRecoverJournalRestoresATornHeader(t *testing.T) {
	ns, disk, journal, raw := journalFixture(t)
	newKey := newKeyByte(81)
	rewrapped, err := rewrappedHeader(raw, ns.scopeKey, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, rewrapped, 0o600); err != nil { // journal under the NEW key
		t.Fatal(err)
	}
	torn := append([]byte(nil), raw...)
	torn[wrappedKeyByte] ^= 0xff
	if err := writeHeader(disk, torn); err != nil {
		t.Fatal(err)
	}
	if err := recoverJournal(disk, journal, ns.scopeKey, newKey); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal left behind: %v", err)
	}
	after, _ := readHeader(disk)
	if _, err := atrest.UnwrapFileKey(after, newKey); err != nil {
		t.Fatalf("restored header does not open: %v", err)
	}
}

func TestRecoverJournalFailsClosed(t *testing.T) {
	ns, disk, journal, raw := journalFixture(t)
	torn := append([]byte(nil), raw...)
	torn[wrappedKeyByte] ^= 0xff
	if err := writeHeader(disk, torn); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, torn, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverJournal(disk, journal, ns.scopeKey, newKeyByte(82)); !errors.Is(err, atrest.ErrDamage) {
		t.Fatalf("damaged header and journal = %v, want ErrDamage", err)
	}
	if _, err := os.Stat(journal); err != nil {
		t.Fatalf("the only copy of the header was dropped: %v", err)
	}
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(journal, 0o700); err != nil { // unreadable journal
		t.Fatal(err)
	}
	if err := recoverJournal(disk, journal, ns.scopeKey, newKeyByte(82)); err == nil {
		t.Fatal("an unreadable journal was ignored")
	}
}

func TestRewrappedHeaderRefusesANonHeader(t *testing.T) {
	if _, err := rewrappedHeader([]byte("not a header"), newKeyByte(1), newKeyByte(2)); err == nil {
		t.Fatal("garbage rewrapped")
	}
}

// wrappedKeyByte lies inside the sealed file key (the header's tail is
// padding, which no tag covers).
const wrappedKeyByte = 48
