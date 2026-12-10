// Command atrestctl recovers an encrypted mount without the JackUI server.
//
// It is the documented offline path: the operator supplies the mount scope key
// (exported by the admin before disaster, or kept with the master key) and the
// tool rewrites the protected tree as plaintext under --out, byte for byte.
//
// The key is read from --scope-key (base64 of 32 bytes) or ATREST_SCOPE_KEY.
// It is never logged or included in errors. export-key derives it from the
// sealed value in the database and the master key (docs/ENCRYPTED_MOUNTS.md,
// "Recovery runbook") and prints it on purpose, for escrow.
package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "atrestctl:", err)
		os.Exit(1)
	}
}

// run is the testable entry point.
func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: atrestctl decrypt|verify --scope-key <base64> --in <dir> [--out <dir>] | export-key --mount <name> [--sealed <base64>]")
	}
	cmd := args[0]
	if cmd == "export-key" {
		return exportKey(args[1:], os.Stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "encrypted mount root")
	out := fs.String("out", "", "plaintext output directory (decrypt only)")
	keyFlag := fs.String("scope-key", "", "mount scope key, base64 of 32 bytes (or ATREST_SCOPE_KEY)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *in == "" {
		return errors.New("--in is required")
	}
	key, err := decodeKey(*keyFlag)
	if err != nil {
		return err
	}
	switch cmd {
	case "decrypt":
		if *out == "" {
			return errors.New("--out is required for decrypt")
		}
		if rel, rerr := filepath.Rel(*in, *out); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return errors.New("--out must not be inside --in")
		}
		stats, err := decryptMount(*in, *out, key, false)
		if err == nil {
			fmt.Fprintf(stdout, "recovered %d files (%d bytes)\n", stats.files, stats.bytes)
		}
		return err
	case "verify":
		stats, err := decryptMount(*in, "", key, true)
		if err == nil {
			fmt.Fprintf(stdout, "verified %d files (%d bytes)\n", stats.files, stats.bytes)
		}
		return err
	default:
		return fmt.Errorf("unknown command %q (want decrypt, verify or export-key)", cmd)
	}
}

// decodeKey reads the scope key from the flag or ATREST_SCOPE_KEY.
func decodeKey(flagValue string) ([]byte, error) {
	raw := strings.TrimSpace(flagValue)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("ATREST_SCOPE_KEY"))
	}
	if raw == "" {
		return nil, errors.New("--scope-key (or ATREST_SCOPE_KEY) is required")
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(key) != atrest.KeySize {
		return nil, errors.New("scope key must be base64 of exactly 32 bytes")
	}
	return key, nil
}

// stats reports what the run processed.
type stats struct {
	files int
	bytes int64
}

// decryptMount walks the protected namespace and writes plaintext (or only
// verifies it, when verifyOnly). Legacy plaintext entries are copied as-is so a
// partially migrated mount recovers completely.
func decryptMount(root, out string, key []byte, verifyOnly bool) (stats, error) {
	ns, err := atrestfs.OpenExisting(root, key)
	if err != nil {
		return stats{}, err
	}
	if !verifyOnly {
		if err := os.MkdirAll(out, 0o755); err != nil {
			return stats{}, err
		}
	}
	var st stats
	if err := walk(ns, "", out, key, verifyOnly, &st); err != nil {
		return st, err
	}
	return st, nil
}

// walker carries the per-run state of one decryptMount recursion.
type walker struct {
	ns         *atrestfs.Namespace
	key        []byte
	verifyOnly bool
	st         *stats
}

// walk recurses through one directory, decrypting every entry.
func walk(ns *atrestfs.Namespace, rel, out string, key []byte, verifyOnly bool, st *stats) error {
	w := walker{ns: ns, key: key, verifyOnly: verifyOnly, st: st}
	return w.dir(rel, out)
}

func (w walker) dir(rel, out string) error {
	entries, err := w.ns.List(rel)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := e.Name
		if rel != "" {
			child = filepath.ToSlash(filepath.Join(rel, e.Name))
		}
		target := filepath.Join(out, filepath.FromSlash(e.Name))
		if e.IsDir {
			if err := w.mkdir(target); err != nil {
				return err
			}
			err = w.dir(child, target)
		} else {
			err = w.file(child, target)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", child, err)
		}
	}
	return nil
}

// mkdir creates the output directory, unless only verifying.
func (w walker) mkdir(target string) error {
	if w.verifyOnly {
		return nil
	}
	return os.MkdirAll(target, 0o755)
}

// file copies one regular entry; symlinks/devices are never followed or copied.
func (w walker) file(child, target string) error {
	if disk, derr := w.ns.Resolve(child); derr == nil {
		if st, serr := os.Lstat(disk); serr != nil || !st.Mode().IsRegular() {
			return nil
		}
	}
	n, err := copyEntry(w.ns, child, target, w.key, w.verifyOnly)
	if err != nil {
		return err
	}
	w.st.files++
	w.st.bytes += n
	return nil
}

// copyPlain copies a legacy plaintext file (or discards it in verify mode).
func copyPlain(src io.Reader, dst string, verifyOnly bool) (int64, error) {
	if verifyOnly {
		return io.Copy(io.Discard, src)
	}
	return writeOut(src, dst)
}

func copyEntry(ns *atrestfs.Namespace, rel, dst string, key []byte, verifyOnly bool) (int64, error) {
	f, err := openRegularEntry(ns, rel)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	reader, closeReader, err := entryReader(f, key)
	if err != nil {
		return 0, err
	}
	defer closeReader()
	return copyPlain(reader, dst, verifyOnly)
}

// openRegularEntry resolves rel and opens it, refusing non-regular entries.
func openRegularEntry(ns *atrestfs.Namespace, rel string) (*os.File, error) {
	disk, err := ns.Resolve(rel)
	if err != nil {
		return nil, err
	}
	st, serr := os.Lstat(disk)
	if serr != nil {
		return nil, serr
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("skipping non-regular entry %q", rel)
	}
	return os.Open(disk)
}

// entryReader returns the plaintext view of f: the file itself for a legacy
// plaintext entry, or a decrypting reader for a fully sealed container. The
// returned close func must run before f is closed.
func entryReader(f *os.File, key []byte) (io.Reader, func(), error) {
	noop := func() {
		// A plaintext entry has no decrypting reader to release.
	}
	raw := make([]byte, atrest.HeaderSize)
	n, rerr := io.ReadFull(io.NewSectionReader(f, 0, atrest.HeaderSize), raw)
	// Legacy plaintext files are shorter than a header and have no magic.
	if n < len(atrest.Magic) || !atrest.IsEncrypted(raw[:n]) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, noop, err
		}
		return f, noop, nil
	}
	if rerr != nil {
		return nil, noop, fmt.Errorf("damaged container: %w", rerr)
	}
	rs, err := sealedContainerReader(f, raw, key)
	if err != nil {
		return nil, noop, err
	}
	return rs, func() { _ = rs.Close() }, nil
}

// sealedContainerReader opens a decrypting reader over a container whose
// header is raw, refusing one with unsealed units.
func sealedContainerReader(f *os.File, raw, key []byte) (*atrest.ReadSeeker, error) {
	hdr, perr := atrest.ParseHeader(raw)
	if perr != nil {
		return nil, perr
	}
	sealed, serr := atrest.UnitsSealed(f, hdr)
	if serr != nil {
		return nil, serr
	}
	if !sealed {
		return nil, errors.New("container has unsealed units (incomplete data)")
	}
	fileKey, kerr := atrest.UnwrapFileKey(raw, key)
	if kerr != nil {
		return nil, kerr
	}
	return atrest.NewReadSeeker(f, hdr, fileKey, nil), nil
}

// writeOut streams reader to dst atomically and returns the byte count.
func writeOut(reader io.Reader, dst string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".atrestctl-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	buf := make([]byte, 1<<20)
	var total int64
	for {
		n, rerr := reader.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()
				return total, werr
			}
			total += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return total, rerr
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return total, err
	}
	if err := tmp.Close(); err != nil {
		return total, err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return total, err
	}
	return total, nil
}
