package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/vault"
)

// scopeLookup is the slice of vault.Store the resolver needs; a seam keeps the
// mount-matching logic testable without Postgres.
type scopeLookup interface {
	Scope(ctx context.Context, mountName string) (vault.Scope, []byte, error)
}

// atrestStorageResolver answers the downloads worker's question "does this
// destination belong to an encrypted mount?" and, if so, builds the storage
// override with the mount's key and its name namespace.
type atrestStorageResolver struct {
	lookup scopeLookup
	mounts func() []config.ExternalMount
	// held reports whether a plaintext path belongs to someone other than an
	// in-flight download of the given torrent (downloads.Store.PathHeld). nil:
	// stale containers are never replaced.
	held func(ctx context.Context, infoHash, path string) (bool, error)

	mu     sync.Mutex
	scoped map[string]*scopedNamespace // by mount name
	fenced map[string]time.Time        // mounts being re-keyed (rotationRunner) → when fenced
}

// ErrMountRotating refuses every at-rest access to a mount whose scope key is
// being rotated: its tree holds a mix of both keys until the job completes.
var ErrMountRotating = fmt.Errorf("%w; try again when the rotation completes", local.ErrMountRekeying)

// Block refuses every NEW access to the mount (namespace opens) but leaves a
// namespace already handed out working: a refused rotation must not break the
// migration or completion move that made it refuse. It reports whether the
// mount was already fenced.
func (r *atrestStorageResolver) Block(mount string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, already := r.fenced[mount]
	if !already {
		r.fenced[mount] = time.Now()
	}
	return already
}

// Fence blocks the mount and retires its cached namespace: Retire waits for
// any index/name change in flight through it, and every later one — from a
// holder that opened the namespace before the fence, such as a long upload, a
// download sink or a migration — fails closed. Only a rotation that really
// began (or one found in the database) fences.
func (r *atrestStorageResolver) Fence(mount string) {
	r.Block(mount)
	r.mu.Lock()
	cached := r.scoped[mount]
	delete(r.scoped, mount)
	r.mu.Unlock()
	if cached != nil {
		cached.ns.Retire()
	}
}

// RetireIfLoadedBefore retires and drops the mount's cached namespace when its
// key was read before t (a rotation that completed at t on another instance):
// the next access re-reads the current key.
func (r *atrestStorageResolver) RetireIfLoadedBefore(mount string, t time.Time) {
	r.mu.Lock()
	cached := r.scoped[mount]
	if cached == nil || !cached.loadedAt.Before(t) {
		r.mu.Unlock()
		return
	}
	delete(r.scoped, mount)
	r.mu.Unlock()
	cached.ns.Retire()
}

// Fenced lists the mounts fenced on this instance, with when each was fenced.
func (r *atrestStorageResolver) Fenced() map[string]time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]time.Time, len(r.fenced))
	for m, at := range r.fenced {
		out[m] = at
	}
	return out
}

// Unblock lifts a Block that led nowhere (a refused rotation): the key did
// not change, so the cached namespace stays — the one its holders (the
// migration or move that caused the refusal) still use. Dropping it would let
// the next access open a SECOND namespace on the same root, and two instances
// race each other's index updates.
func (r *atrestStorageResolver) Unblock(mount string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.fenced, mount)
}

// Unfence lifts the fence after a rotation; the next access re-reads the
// (new) scope key. Any namespace still cached is retired, never just dropped,
// so a single live namespace per mount holds.
func (r *atrestStorageResolver) Unfence(mount string) {
	r.mu.Lock()
	delete(r.fenced, mount)
	cached := r.scoped[mount]
	delete(r.scoped, mount)
	r.mu.Unlock()
	if cached != nil {
		cached.ns.Retire()
	}
}

// scopedNamespace caches one mount's namespace and scope key. The key freezes at
// first use; a rotation fences the mount (Fence drops the cache) and Unfence
// makes the next access re-read the rotated key.
type scopedNamespace struct {
	ns       *atrestfs.Namespace
	key      []byte
	loadedAt time.Time // when the key was read (Sweep drops one older than a completed rotation)
}

func newAtRestStorageResolver(lookup scopeLookup, mounts func() []config.ExternalMount) *atrestStorageResolver {
	return &atrestStorageResolver{lookup: lookup, mounts: mounts, scoped: map[string]*scopedNamespace{}, fenced: map[string]time.Time{}}
}

// EncryptedStorage implements downloads.EncryptionResolver: nil,nil means the
// destination is plaintext; an encrypted one gets the at-rest adapter spec
// (scope key + name layout) so the download is sealed from the first piece
// (direct-to-destination). A scope that cannot be opened fails the download.
func (r *atrestStorageResolver) EncryptedStorage(baseDir string) (*streamer.EncryptedDownloadStorage, error) {
	m, ok := encryptedMountFor(r.mounts(), baseDir)
	if !ok {
		return nil, nil
	}
	scoped, err := r.namespace(m)
	if err != nil {
		return nil, err
	}
	layout := func(abs string, dir bool) (string, error) {
		rel, err := mountRel(m, abs)
		if err != nil {
			return "", err
		}
		if dir {
			return scoped.ns.EnsureDir(rel)
		}
		return scoped.ns.EnsureFile(rel)
	}
	return &streamer.EncryptedDownloadStorage{
		ScopeKey: scoped.key, Layout: layout, Root: filepath.Clean(m.Path), Replaceable: r.replaceable,
	}, nil
}

// replaceable is the adapter's policy for an abandoned partial container (the
// adapter never offers a fully sealed one): it is replaced only when no
// completed download and no other torrent's active row holds its plaintext
// path. A store error or a missing store keeps it (fail closed).
func (r *atrestStorageResolver) replaceable(infoHash, plainAbs string) bool {
	if r.held == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	held, err := r.held(ctx, infoHash, plainAbs)
	return err == nil && !held
}

// NamespaceFor returns the mount's namespace and scope key (creating/opening
// both on first use). Used by the migration runner.
func (r *atrestStorageResolver) NamespaceFor(mountName string) (*atrestfs.Namespace, []byte, config.ExternalMount, error) {
	m, ok := encryptedMountByName(r.mounts(), mountName)
	if !ok {
		return nil, nil, config.ExternalMount{}, fmt.Errorf("mount %q is not configured as encrypted", mountName)
	}
	scoped, err := r.namespace(m)
	if err != nil {
		return nil, nil, config.ExternalMount{}, err
	}
	return scoped.ns, scoped.key, m, nil
}

// EncryptedSeedLayout implements streamer.EncryptedSeedLayout: it resolves the
// torrent's plaintext paths inside one encrypted mount and returns the existing
// containers for seeding. false means "not encrypted" or "cannot resolve", and
// the streamer then refuses to seed rather than rebuilding plaintext storage.
func (r *atrestStorageResolver) EncryptedSeedLayout(plain map[int]string) (string, []byte, map[int]string, bool) {
	var mount config.ExternalMount
	for _, p := range plain {
		if m, ok := encryptedMountFor(r.mounts(), p); ok {
			mount = m
			break
		}
	}
	if mount.Name == "" {
		return "", nil, nil, false
	}
	scoped, err := r.namespace(mount)
	if err != nil {
		return "", nil, nil, false
	}
	containers := make(map[int]string, len(plain))
	for i, p := range plain {
		rel, rerr := filepath.Rel(filepath.Clean(mount.Path), filepath.Clean(p))
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			continue
		}
		disk, derr := scoped.ns.Resolve(rel)
		if derr != nil {
			continue // adapter refuses the torrent (no plaintext fallback)
		}
		containers[i] = disk
	}
	return mount.Path, scoped.key, containers, true
}

// namespace opens (once) the mount's protected name namespace.
func (r *atrestStorageResolver) namespace(m config.ExternalMount) (*scopedNamespace, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, fenced := r.fenced[m.Name]; fenced {
		return nil, ErrMountRotating
	}
	if s, ok := r.scoped[m.Name]; ok {
		return s, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, key, err := r.lookup.Scope(ctx, m.Name)
	if err != nil {
		return nil, err
	}
	ns, err := atrestfs.Open(m.Path, key)
	if err != nil {
		return nil, err
	}
	s := &scopedNamespace{ns: ns, key: key, loadedAt: time.Now()}
	r.scoped[m.Name] = s
	return s, nil
}

// encryptedMountFor returns the encrypted mount containing path, deepest match
// first (nested mounts win). Path matching is component-aware: "/mnt/media2" is
// not inside "/mnt/media".
func encryptedMountFor(mounts []config.ExternalMount, path string) (config.ExternalMount, bool) {
	clean := filepath.Clean(path)
	var best config.ExternalMount
	bestLen := -1
	for _, m := range mounts {
		if !m.Encrypt {
			continue
		}
		root := filepath.Clean(m.Path)
		if clean != root && !strings.HasPrefix(clean, root+string(os.PathSeparator)) {
			continue
		}
		if len(root) > bestLen {
			best, bestLen = m, len(root)
		}
	}
	return best, bestLen >= 0
}
