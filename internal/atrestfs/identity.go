package atrestfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// ErrNoIdentity reports an entry that has no sealed identity yet: a legacy
// plaintext file (not migrated) or a plaintext directory that was never
// adopted. Shares bind to identities, so such an entry cannot be shared.
var ErrNoIdentity = errors.New("atrestfs: entry has no encrypted identity")

// ItemIdentity is the stable identity of one entry plus the identities of the
// directories above it, nearest parent first and the mount root last. A share
// on any of them covers the entry. Legacy directories without a marker have no
// identity and are left out of Ancestors.
type ItemIdentity struct {
	IsDir     bool
	ID        [16]byte
	Ancestors [][16]byte
}

// Identity resolves rel and returns its identity: the directory marker's id for
// a directory, the container header's file id for a file. It reads only the
// sealed metadata and the header's clear identity field, never content.
func (n *Namespace) Identity(rel string) (ItemIdentity, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return ItemIdentity{}, ErrRetired
	}
	clean, err := cleanRel(rel)
	if err != nil {
		return ItemIdentity{}, err
	}
	rootID, _, err := n.readMetaLocked(n.root)
	if err != nil {
		return ItemIdentity{}, err
	}
	chain := [][16]byte{rootID}
	cur := n.root
	parts := splitRel(clean)
	for i, part := range parts {
		var st os.FileInfo
		if cur, st, err = n.stepLocked(cur, part); err != nil {
			return ItemIdentity{}, err
		}
		if st.Mode().IsRegular() && i == len(parts)-1 {
			return n.fileIdentityLocked(cur, chain)
		}
		if !st.IsDir() {
			return ItemIdentity{}, fmt.Errorf("%w: %s is not a directory", fs.ErrInvalid, part)
		}
		id, _, err := n.readMetaLocked(cur)
		if err != nil {
			return ItemIdentity{}, err
		}
		chain = append(chain, id)
	}
	return dirIdentity(chain)
}

// stepLocked resolves one existing component under dir, contained by the
// mount root, and lstats it (never following a link).
func (n *Namespace) stepLocked(dir, part string) (string, os.FileInfo, error) {
	next, err := n.childDiskNameLocked(dir, part, true)
	if err != nil {
		return "", nil, err
	}
	cur := filepath.Join(dir, next)
	if _, err := ensureUnder(n.root, cur); err != nil {
		return "", nil, err
	}
	st, err := os.Lstat(cur)
	if err != nil {
		return "", nil, err
	}
	return cur, st, nil
}

// dirIdentity turns the walked chain (root first) into a directory identity.
func dirIdentity(chain [][16]byte) (ItemIdentity, error) {
	self := chain[len(chain)-1]
	if self == ([16]byte{}) {
		return ItemIdentity{}, ErrNoIdentity
	}
	return ItemIdentity{IsDir: true, ID: self, Ancestors: ancestorsOf(chain[:len(chain)-1])}, nil
}

// fileIdentityLocked reads the clear file id from a container header. A
// regular file is required: a component that turned into anything else after
// the Lstat is refused rather than followed.
func (n *Namespace) fileIdentityLocked(disk string, chain [][16]byte) (ItemIdentity, error) {
	f, err := os.Open(disk) // #nosec G304 -- disk was resolved under the root and checked for symlinks
	if err != nil {
		return ItemIdentity{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return ItemIdentity{}, err
	}
	if !st.Mode().IsRegular() {
		return ItemIdentity{}, fmt.Errorf("%w: not a regular file", fs.ErrInvalid)
	}
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(f, raw); err != nil {
		return ItemIdentity{}, ErrNoIdentity // shorter than a header: plaintext
	}
	h, err := atrest.ParseHeader(raw)
	if errors.Is(err, atrest.ErrNotEncrypted) {
		return ItemIdentity{}, ErrNoIdentity
	}
	if err != nil {
		return ItemIdentity{}, err
	}
	return ItemIdentity{ID: h.FileID, Ancestors: ancestorsOf(chain)}, nil
}

// ancestorsOf reverses the chain (nearest first) and drops legacy zero ids.
func ancestorsOf(chain [][16]byte) [][16]byte {
	out := make([][16]byte, 0, len(chain))
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i] != ([16]byte{}) {
			out = append(out, chain[i])
		}
	}
	return out
}
