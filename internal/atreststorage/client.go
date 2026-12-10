// Package atreststorage plugs internal/atrest into anacrolix/torrent's storage
// seam, so a torrent download writes ciphertext from the first piece instead of
// landing plaintext on an encrypted mount and encrypting it later.
//
// One Client serves one encrypted scope (a mount). Its Spec supplies the same
// path functions the plaintext download storage uses, so the on-disk layout is
// byte-identical to what the downloads worker computes for its completion
// destination — the move-on-completion stays a no-op, as it does for
// downloadstorage.go.
//
// Writes merge into atrest's unit buffers; MarkComplete seals the units a piece
// covers and fsyncs before reporting success, so a piece is never complete
// before its bytes are durable. Reads go through the decrypted view, which is
// what lets seeding, integrity checks and playback-before-completion work on
// encrypted files.
package atreststorage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// Errors are exported so callers can distinguish "misconfigured" from
// "damaged file" and fail closed with an actionable message.
var (
	// ErrScopeKey reports a spec without a usable 32-byte scope key.
	ErrScopeKey = errors.New("atreststorage: scope key must be 32 bytes")
	// ErrLayout reports a file path that would leave the torrent directory.
	ErrLayout = errors.New("atreststorage: file path escapes the torrent directory")
	// ErrSizeMismatch reports a container whose header does not match the
	// torrent file it is supposed to hold: the mount was altered or the wrong
	// scope key was used.
	ErrSizeMismatch = errors.New("atreststorage: container does not match the torrent file")
	// ErrClosed reports a read, write or completion that reached a torrent
	// whose storage was already closed (the engine's hasher can race Close).
	ErrClosed = errors.New("atreststorage: torrent storage is closed")
)

// Spec describes one encrypted client.
type Spec struct {
	// BaseDir is the parent directory already resolved by the downloads worker
	// (downloadDir/<username> or sharedDir/<category>), WITHOUT the torrent-name
	// segment; TorrentDir appends it after metadata resolves the real name.
	BaseDir string
	// TorrentDir computes the per-torrent directory. It must be the SAME
	// function the plaintext storage uses, or completion paths diverge.
	TorrentDir storage.TorrentDirFilePathMaker
	// FilePath computes each file's path relative to the torrent directory.
	FilePath storage.FilePathMaker
	// ScopeKey is the mount's scope key. Every container in this client is
	// sealed with the file key it wraps.
	ScopeKey []byte
	// Completion persists piece state. nil uses an in-memory map, which forces
	// a full rehash on every restart.
	Completion storage.PieceCompletion
	// Layout maps a plaintext absolute path (dir=true for a directory) to the
	// protected on-disk path and creates the parents. nil keeps the plaintext
	// layout (unencrypted-name mounts and tests).
	Layout func(abs string, dir bool) (string, error)
	// LayoutRoot is the directory every Layout-mapped path must stay inside
	// (the encrypted mount's root). Protected names replace every plaintext
	// segment, BaseDir's own included, so a mapped path is NOT under BaseDir;
	// containment and the symlink walk are checked against this root instead.
	// Empty means BaseDir (a Layout that keeps the plaintext prefix).
	LayoutRoot string
	// SeedPaths maps a torrent file index to an EXISTING container on disk. It is
	// the relocated-seeding mode: no directory is created and no Layout runs;
	// every path must already exist under BaseDir. Piece data is verified and
	// read from the containers, never written (the caller locks writes with
	// readOnlyClient).
	SeedPaths map[int]string
	// Replaceable is asked, with the torrent's info hash (hex) and a file's
	// PLAINTEXT absolute path, whether an abandoned partial container at its
	// protected name (unreadable under this scope, or of another size and not
	// fully sealed) may be replaced by a fresh one. The owner answers false
	// for a path a completed download or another torrent's active row holds.
	// nil (and relocated seeding, always) keeps the fail-closed refusal; a
	// fully sealed container is never offered.
	Replaceable func(infoHash, plainAbs string) bool
}

// Client implements storage.ClientImpl for one encrypted scope.
type Client struct{ spec Spec }

// NewClient validates the spec and fills the defaults.
func NewClient(spec Spec) (*Client, error) {
	if len(spec.ScopeKey) != atrest.KeySize {
		return nil, fmt.Errorf("%w: %d bytes", ErrScopeKey, len(spec.ScopeKey))
	}
	if spec.TorrentDir == nil {
		spec.TorrentDir = func(baseDir string, info *metainfo.Info, _ metainfo.Hash) string {
			return filepath.Join(baseDir, safeTorrentName(info.BestName()))
		}
	}
	if spec.FilePath == nil {
		spec.FilePath = func(o storage.FilePathMakerOpts) string {
			parts := o.File.BestPath()
			if len(parts) == 0 {
				return o.Info.BestName()
			}
			return filepath.Join(parts...)
		}
	}
	if spec.LayoutRoot != "" && spec.LayoutRoot != spec.BaseDir && !withinDir(spec.LayoutRoot, spec.BaseDir) {
		return nil, fmt.Errorf("%w: base %q is outside layout root %q", ErrLayout, spec.BaseDir, spec.LayoutRoot)
	}
	if spec.Completion == nil {
		spec.Completion = storage.NewMapPieceCompletion()
	}
	return &Client{spec: spec}, nil
}

// root is the containment root for on-disk paths: the layout root when the
// names are mapped, BaseDir otherwise.
func (c *Client) root() string {
	if c.spec.Layout != nil && c.spec.LayoutRoot != "" {
		return c.spec.LayoutRoot
	}
	return c.spec.BaseDir
}

// OpenTorrent resolves every file path once and returns the torrent storage.
// Paths are validated before any file is created.
func (c *Client) OpenTorrent(_ context.Context, info *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	plainDir, dir, err := c.torrentDir(info, hash)
	if err != nil {
		return storage.TorrentImpl{}, err
	}
	files := info.UpvertedFiles()
	t := &torrent{
		hash:       hash,
		dir:        dir,
		index:      info.FileSegmentsIndex(),
		key:        c.spec.ScopeKey,
		completion: c.spec.Completion,
		paths:      make([]string, 0, len(files)),
		plain:      make([]string, 0, len(files)),
		sizes:      make([]int64, 0, len(files)),
		handles:    make(map[int]*fileHandle, len(files)),
		ckey:       completionKey(hash, c.spec.ScopeKey),
		present:    map[int]bool{},
		base:       c.root(),
		replace:    c.replacePolicy(),
	}
	for i := range files {
		plain, full, err := c.filePath(plainDir, dir, info, i, &files[i])
		if err != nil {
			return storage.TorrentImpl{}, err
		}
		t.paths = append(t.paths, full)
		t.plain = append(t.plain, plain)
		t.sizes = append(t.sizes, files[i].Length)
	}
	// Empty files still need their container, or the mount would hide them from
	// listings and from a later resume that expects the same layout.
	if err := t.ensureEmptyFiles(); err != nil {
		_ = t.close()
		return storage.TorrentImpl{}, err
	}
	return storage.TorrentImpl{
		Piece: t.piece,
		PieceWithHash: func(p metainfo.Piece, _ g.Option[[]byte]) storage.PieceImpl {
			return t.piece(p)
		},
		Close:        t.close,
		CloseWriters: t.closeWriters,
	}, nil
}

// torrentDir resolves and validates the torrent's root directory, returning
// its plaintext path and its on-disk (mapped) path.
func (c *Client) torrentDir(info *metainfo.Info, hash metainfo.Hash) (plain, dir string, err error) {
	plain = c.spec.TorrentDir(c.spec.BaseDir, info, hash)
	if len(c.spec.SeedPaths) > 0 {
		// Relocated seeding: paths are already-protected containers from the
		// downloads DB, rooted directly at BaseDir (the mount root).
		plain = c.spec.BaseDir
	} else if !withinDir(c.spec.BaseDir, plain) {
		// A custom maker over untrusted metainfo must not root the torrent
		// outside the configured base, through ".." or an absolute segment.
		return "", "", fmt.Errorf("%w: torrent dir %q", ErrLayout, plain)
	}
	dir = plain
	if c.spec.Layout != nil {
		if dir, err = c.mapLayout(plain, true); err != nil {
			return "", "", err
		}
	}
	if err := rejectSymlinkedComponents(c.root(), dir); err != nil {
		return "", "", err
	}
	return plain, dir, nil
}

// mapLayout maps one plaintext path through Layout and keeps it in the root.
func (c *Client) mapLayout(plain string, isDir bool) (string, error) {
	mapped, err := c.spec.Layout(plain, isDir)
	if err != nil {
		return "", err
	}
	if !withinDir(c.root(), mapped) {
		return "", fmt.Errorf("%w: mapped path %q", ErrLayout, mapped)
	}
	return mapped, nil
}

// filePath resolves and validates file i, returning its plaintext path and its
// on-disk path: its seed path when relocated seeding, otherwise the maker's
// path under the PLAINTEXT torrent dir, mapped through Layout when set (the
// layout maps whole plaintext paths; joining onto the already-protected dir
// would feed it digests as if they were names).
func (c *Client) filePath(plainDir, dir string, info *metainfo.Info, i int, file *metainfo.FileInfo) (string, string, error) {
	if len(c.spec.SeedPaths) > 0 {
		disk, ok := c.spec.SeedPaths[i]
		if !ok || disk == "" {
			return "", "", fmt.Errorf("%w: file %d has no seed path", ErrLayout, i)
		}
		if !withinDir(c.spec.BaseDir, disk) {
			return "", "", fmt.Errorf("%w: seed path %q", ErrLayout, disk)
		}
		return disk, disk, nil
	}
	rel := c.spec.FilePath(storage.FilePathMakerOpts{Info: info, File: file})
	plain := filepath.Join(plainDir, rel)
	if !withinDir(plainDir, plain) {
		return "", "", fmt.Errorf("%w: %q", ErrLayout, rel)
	}
	full := filepath.Join(dir, rel)
	if c.spec.Layout != nil {
		mapped, err := c.mapLayout(plain, false)
		if err != nil {
			return "", "", err
		}
		full = mapped
	}
	if err := rejectSymlinkedComponents(c.root(), full); err != nil {
		return "", "", err
	}
	return plain, full, nil
}

// safeTorrentName keeps an untrusted torrent name a single harmless path
// segment for the default directory maker. Custom makers are validated again by
// OpenTorrent, so this is defence in depth, not the only guard.
func safeTorrentName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "torrent"
	}
	return name
}

// rejectSymlinkedComponents refuses a layout whose existing components resolve
// through a symlink, matching anacrolix's own checkTorrentFileLinks. Missing
// components are fine: they are created under the validated parent.
func rejectSymlinkedComponents(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." {
		return nil
	}
	cur := base
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		cur = filepath.Join(cur, part)
		st, statErr := os.Lstat(cur)
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return fmt.Errorf("%w: %v", ErrLayout, statErr)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q", ErrLayout, cur)
		}
	}
	return nil
}

// withinDir reports whether sub is a strict descendant of dir. A torrent file
// must never be the torrent directory itself or escape through "..".
func withinDir(dir, sub string) bool {
	rel, err := filepath.Rel(dir, sub)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
