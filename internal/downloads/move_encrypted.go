package downloads

import (
	"context"
	"fmt"
)

// EncryptedSink seals completed cache files into an encrypted mount
// (cache-then-move). dst is always the LOGICAL plaintext path the row records;
// the sink maps it to protected names, so nothing plaintext ever lands in the
// mount. Implemented by the boot wiring over the at-rest namespace.
type EncryptedSink interface {
	// Seal encrypts src into dst (stage, verify, commit) and removes src. It is
	// idempotent: a container already committed with src's bytes is kept.
	Seal(ctx context.Context, src, dst string, onBytes func(int64)) error
	// Sealed reports whether dst already resolves to a committed container.
	Sealed(dst string) bool
}

// encryptedSink returns the sink for a destination directory, or nil for a
// plaintext one. A resolver error is returned as is: callers fail closed rather
// than write plaintext into what may be an encrypted mount.
func (w *Worker) encryptedSink(destDir string) (EncryptedSink, error) {
	w.mu.Lock()
	r := w.encrypt
	w.mu.Unlock()
	if r == nil || destDir == "" {
		return nil, nil
	}
	return r.EncryptedSink(destDir)
}

// plaintextDestination reports whether files may be handled as plain files at
// path. An unresolvable destination counts as encrypted (fail closed).
func (w *Worker) plaintextDestination(path string) bool {
	sink, err := w.encryptedSink(path)
	return err == nil && sink == nil
}

// renameAllowed gates the post-completion AI rename. It works on plain paths
// (MkdirAll + move), which inside an encrypted mount would create plaintext
// directory names, so encrypted destinations keep their torrent name for now.
func (w *Worker) renameAllowed(dst string) bool { return w.plaintextDestination(dst) }

// placement puts completed cache files under destDir: a plain move, or a seal
// when sink is set.
type placement struct {
	sink                          EncryptedSink
	dataDir, destDir, torrentName string
}

// tree places every torrent-relative path, keeping the in-torrent structure.
// Same contract as the plain move: idempotent, stops between files on cancel.
func (p placement) tree(ctx context.Context, relPaths []string, onBytes func(int64), onFileDone func()) error {
	for _, rel := range relPaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		placed, err := p.entry(ctx, rel, onBytes)
		if err != nil {
			return err
		}
		if placed && onFileDone != nil {
			onFileDone()
		}
	}
	return nil
}

// entry places one torrent-relative file. placed=false only for a BEP 47 pad.
func (p placement) entry(ctx context.Context, rel string, onBytes func(int64)) (bool, error) {
	if p.sink == nil {
		return moveTreeEntry(ctx, p.dataDir, p.destDir, p.torrentName, rel, onBytes)
	}
	if isPadPath(p.torrentName, rel) {
		return false, nil
	}
	dst, err := wholeTorrentDest(p.destDir, p.torrentName, rel)
	if err != nil {
		return false, err
	}
	if err := sealEntry(ctx, p.sink, p.dataDir, rel, dst, onBytes); err != nil {
		return false, err
	}
	return true, nil
}

// sealEntry seals the cache copy of rel (final name or leftover .part) into
// dst. With no cache copy, a container already committed at dst is a previous
// attempt that finished: success, like the plain move's "already moved".
func sealEntry(ctx context.Context, sink EncryptedSink, dataDir, rel, dst string, onBytes func(int64)) error {
	src := resolveCompletedSrc(dataDir, rel)
	if src == "" {
		if sink.Sealed(dst) {
			return nil
		}
		return fmt.Errorf("completed file not found in %s for %q", dataDir, rel)
	}
	if err := sink.Seal(ctx, src, dst, onBytes); err != nil {
		return fmt.Errorf("seal %q: %w", rel, err)
	}
	return nil
}
