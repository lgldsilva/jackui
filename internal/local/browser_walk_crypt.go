package local

import (
	"errors"
	"path/filepath"
	"strings"
)

// walkEncrypted is Walk for an encrypted mount: it descends through the name
// layer, so entries carry plaintext names, mount-relative plaintext paths and
// plaintext sizes — never the protected on-disk names or ciphertext lengths.
// Hidden entries are skipped exactly like the plaintext walk.
func (b *Browser) walkEncrypted(abs, relPath string, mediaOnly bool) ([]Entry, error) {
	c := b.cryptoImpl()
	if c == nil {
		return nil, ErrEncryptionUnavailable
	}
	prefix := strings.TrimPrefix(filepath.Clean("/"+relPath), "/")
	if prefix != "" {
		st, err := c.Stat(abs)
		if err != nil {
			return nil, err
		}
		if !st.IsDir {
			return nil, errors.New(errNotADirectory)
		}
	}
	var out []Entry
	entries, err := c.List(abs)
	if err != nil {
		return nil, err
	}
	walkCryptEntries(c, abs, prefix, entries, func(e Entry) {
		if !mediaOnly || e.IsPlayable {
			out = append(out, e)
		}
	})
	return out, nil
}

// walkCryptEntries hands every visible file of one listed encrypted directory
// to emit and recurses into its subdirectories. Like the plaintext walk, an
// unreadable (damaged) subdirectory is skipped instead of failing the scan.
func walkCryptEntries(c MountCrypto, abs, prefix string, entries []CryptoEntry, emit func(Entry)) {
	for _, ce := range entries {
		if strings.HasPrefix(ce.Name, ".") {
			continue
		}
		if ce.IsDir {
			sub := filepath.Join(abs, ce.Name)
			if children, err := c.List(sub); err == nil {
				walkCryptEntries(c, sub, entryPath(prefix, ce.Name), children, emit)
			}
			continue
		}
		emit(Entry{
			Name:       ce.Name,
			Path:       entryPath(prefix, ce.Name),
			Size:       ce.Size,
			IsPlayable: IsPlayable(ce.Name),
		})
	}
}
