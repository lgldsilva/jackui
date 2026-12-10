package handlers

import (
	"context"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/local"
)

// Flat (single-directory) mutating ops for memCrypto: enough for promote tests.

func (m *memCrypto) relOf(abs string) string {
	rel, _ := filepath.Rel(m.root, abs)
	return filepath.ToSlash(rel)
}

func (m *memCrypto) Stat(abs string) (local.CryptoEntry, error) {
	rel := m.relOf(abs)
	if rel == "." {
		return local.CryptoEntry{IsDir: true}, nil
	}
	data, ok := m.files[rel]
	if !ok {
		return local.CryptoEntry{}, fs.ErrNotExist
	}
	return local.CryptoEntry{Name: filepath.Base(rel), Size: int64(len(data))}, nil
}

func (m *memCrypto) Rename(src, dst string) error {
	data, ok := m.files[m.relOf(src)]
	if !ok {
		return fs.ErrNotExist
	}
	delete(m.files, m.relOf(src))
	m.files[m.relOf(dst)] = data
	return nil
}

func (m *memCrypto) Remove(abs string) error {
	if _, ok := m.files[m.relOf(abs)]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, m.relOf(abs))
	return nil
}

func (m *memCrypto) SealFrom(_ context.Context, abs string, src local.SealSource) error {
	if _, ok := m.files[m.relOf(abs)]; ok {
		return fs.ErrExist
	}
	data, err := io.ReadAll(io.LimitReader(src.R, src.Size))
	if err != nil {
		return err
	}
	m.files[m.relOf(abs)] = data
	return nil
}
