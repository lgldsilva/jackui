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

// rewrapHeader re-seals one container's file key from oldKey to newKey in
// place. Content units stay untouched (they are sealed with the file key,
// which does not change).
//
// Crash safety: the previous header is first written, fsynced, beside the
// file as a journal; only then is the header overwritten and fsynced, and the
// journal removed. A run that finds a journal and a header that opens with
// neither key (a torn write) restores the journal before retrying, so no
// interruption point can lose the file key.
//
// A file that is not a container (legacy plaintext adopted into an index) is
// left alone.
func rewrapHeader(path string, oldKey, newKey []byte) error {
	journal := filepath.Join(filepath.Dir(path), journalPrefix+filepath.Base(path))
	if err := recoverJournal(path, journal, oldKey, newKey); err != nil {
		return err
	}
	raw, err := readHeader(path)
	if errors.Is(err, atrest.ErrNotEncrypted) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := atrest.UnwrapFileKey(raw, newKey); err == nil {
		return nil // already rotated
	}
	next, err := rewrappedHeader(raw, oldKey, newKey)
	if err != nil {
		return err
	}
	if err := writeAtomic(journal, raw); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	if err := writeHeader(path, next); err != nil {
		return err
	}
	return os.Remove(journal)
}

// rewrappedHeader returns raw with its file key sealed under newKey. Every
// other field (identity, sizes) is preserved, so the content AAD still binds.
func rewrappedHeader(raw, oldKey, newKey []byte) ([]byte, error) {
	h, err := atrest.ParseHeader(raw)
	if err != nil {
		return nil, err
	}
	fileKey, err := atrest.UnwrapFileKey(raw, oldKey)
	if err != nil {
		return nil, fmt.Errorf("header opens with neither key: %w", err)
	}
	defer clear(fileKey[:])
	return atrest.MarshalHeader(h, newKey, fileKey[:])
}

// recoverJournal settles a journal left by an interrupted rewrap: when the
// header opens with either key the journal is stale and removed; otherwise
// the header was torn and the journal (the pre-rewrap header) is restored.
func recoverJournal(path, journal string, oldKey, newKey []byte) error {
	saved, err := os.ReadFile(journal) // #nosec G304 -- fixed name beside a resolved container
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if raw, rerr := readHeader(path); rerr == nil && opensWithEither(raw, oldKey, newKey) {
		return os.Remove(journal)
	}
	if !opensWithEither(saved, oldKey, newKey) {
		return fmt.Errorf("header and its journal open with neither key: %w", atrest.ErrDamage)
	}
	if err := writeHeader(path, saved); err != nil {
		return err
	}
	return os.Remove(journal)
}

func opensWithEither(raw, oldKey, newKey []byte) bool {
	if _, err := atrest.UnwrapFileKey(raw, newKey); err == nil {
		return true
	}
	_, err := atrest.UnwrapFileKey(raw, oldKey)
	return err == nil
}

// readHeader reads the fixed-size header of a regular file. A file shorter
// than a header, or without the container magic, is ErrNotEncrypted.
func readHeader(path string) ([]byte, error) {
	f, err := openNoFollow(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(f, raw); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, atrest.ErrNotEncrypted
		}
		return nil, err
	}
	if !atrest.IsEncrypted(raw) {
		return nil, atrest.ErrNotEncrypted
	}
	return raw, nil
}

// writeHeader overwrites the header in place and fsyncs it.
func writeHeader(path string, raw []byte) error {
	f, err := openNoFollow(path, os.O_WRONLY)
	if err != nil {
		return err
	}
	if _, err := f.WriteAt(raw, 0); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// openNoFollow opens a regular file without following a final symlink.
func openNoFollow(path string, flag int) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", fs.ErrInvalid, filepath.Base(path))
	}
	return os.OpenFile(path, flag, 0) // #nosec G304 -- path resolved inside the namespace, Lstat-checked
}
