package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// TransferPathJob moves src to dst (file or directory) and lets the
// DESTINATION's encryption setting decide the transform (spec: "the
// destination's encryption setting governs"):
//
//   - both plaintext: the existing rename / metered copy (MovePathJob);
//   - both inside the SAME encrypted mount: a namespace rename — no content or
//     descendant name is rewritten;
//   - anything else (plaintext → encrypted, encrypted → plaintext, one
//     encrypted mount → another): the source is read through its own view and
//     written through the destination's (sealed or plain), each file verified
//     by SHA-256 before the source is removed. Ciphertext never lands in a
//     plaintext mount and plaintext never lands in an encrypted one.
//
// Unlike MovePathJob it never falls back to os.Rename across an encryption
// boundary, which on the same filesystem would silently carry plaintext names
// and bytes into an encrypted mount.
func TransferPathJob(ctx context.Context, b *lb.Browser, src, dst string, job *transfer.Job) error {
	srcMount, srcEnc := b.EncryptedMountOf(src)
	dstMount, dstEnc := b.EncryptedMountOf(dst)
	if !srcEnc && !dstEnc {
		st, err := os.Stat(src)
		if err != nil {
			return err
		}
		files, total := CountTree(src)
		return MovePathJob(src, dst, st, job, files, total)
	}
	if srcEnc && dstEnc && srcMount == dstMount {
		err := b.RenameEncrypted(src, dst)
		if err == nil {
			files, total := CountTreeFor(b, dst)
			reportInstantMove(job, files, total)
			return nil
		}
		// A legacy (not yet migrated) entry keeps its plaintext name on disk;
		// renaming it in place would hide it from the migration, so it is
		// sealed into its new protected name instead.
		if !errors.Is(err, lb.ErrRenameNeedsCopy) {
			return err
		}
	}
	return cryptMover{b: b, job: job, made: &createdEntries{}}.move(ctx, src, dst)
}

// CountTreeFor is CountTree through the layer that owns path, so an encrypted
// source reports plaintext sizes (and is counted at all: its plaintext path
// does not exist on disk).
func CountTreeFor(b *lb.Browser, path string) (files int, total int64) {
	if _, enc := b.EncryptedMountOf(path); !enc {
		return CountTree(path)
	}
	info, err := b.StatPath(path)
	if err != nil {
		return 0, 0
	}
	if !info.IsDir {
		return 1, info.Size
	}
	entries, err := b.ListPath(path)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		f, n := CountTreeFor(b, filepath.Join(path, e.Name))
		files += f
		total += n
	}
	return files, total
}

// cryptMover copies across an encryption boundary and removes the source only
// after every file was verified at the destination.
type cryptMover struct {
	b    *lb.Browser
	job  *transfer.Job
	made *createdEntries
}

// createdEntries records what one move wrote, so a failed move can undo
// exactly that and nothing someone else put next to it meanwhile.
type createdEntries struct {
	files []string
	dirs  []string // in creation order (parents first)
}

// undo removes the files this move wrote, then the directories it created,
// deepest first, each only if it is empty by then.
func (c *createdEntries) undo(b *lb.Browser) {
	for _, f := range c.files {
		_ = b.RemovePath(f)
	}
	for i := len(c.dirs) - 1; i >= 0; i-- {
		if entries, err := b.ListPath(c.dirs[i]); err == nil && len(entries) == 0 {
			_ = b.RemovePath(c.dirs[i])
		}
	}
}

func (m cryptMover) move(ctx context.Context, src, dst string) error {
	info, err := m.b.StatPath(src)
	if err != nil {
		return err
	}
	if info.IsDir {
		err = m.copyTree(ctx, src, dst)
	} else {
		err = m.copyFile(ctx, src, dst)
	}
	if err != nil {
		// Drop what this move wrote so a retry is not refused as a collision;
		// anything that existed before (a resumed transfer) or that someone
		// else added meanwhile stays. The source is intact.
		m.made.undo(m.b)
		return err
	}
	return m.b.RemovePath(src)
}

func (m cryptMover) copyTree(ctx context.Context, src, dst string) error {
	if err := refuseSymlinkSource(m.b, src); err != nil {
		return err
	}
	_, preErr := m.b.StatPath(dst)
	if err := m.b.MkdirPath(dst); err != nil {
		return err
	}
	if errors.Is(preErr, fs.ErrNotExist) {
		m.made.dirs = append(m.made.dirs, dst)
	}
	entries, err := m.b.ListPath(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		s, d := filepath.Join(src, e.Name), filepath.Join(dst, e.Name)
		if e.IsDir {
			err = m.copyTree(ctx, s, d)
		} else {
			err = m.copyFile(ctx, s, d)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copyFile streams src's plaintext into a new dst and re-reads dst through
// its own view to prove the bytes match before the source may go.
func (m cryptMover) copyFile(ctx context.Context, src, dst string) error {
	if err := refuseSymlinkSource(m.b, src); err != nil {
		return err
	}
	in, size, err := m.b.OpenPath(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	h := sha256.New()
	err = m.b.CreateFromReader(ctx, dst, lb.SealSource{R: io.TeeReader(in, h), Size: size, OnBytes: m.job.AddBytesFunc()})
	if errors.Is(err, fs.ErrExist) {
		// Both writers refuse before reading a byte, so in is still at 0.
		return m.resumeExisting(in, dst, size)
	}
	if err != nil {
		return err
	}
	m.made.files = append(m.made.files, dst)
	if err := verifyPathSum(m.b, dst, h.Sum(nil)); err != nil {
		return err
	}
	m.job.FileDone()
	return nil
}

// resumeExisting handles a destination file that is already there: an
// interrupted transfer that sealed (or wrote) it before the crash. It counts
// as done only when its content hashes equal to the source; anything else is a
// real conflict and the source is kept.
func (m cryptMover) resumeExisting(in io.Reader, dst string, size int64) error {
	h := sha256.New()
	if _, err := io.Copy(h, in); err != nil {
		return err
	}
	if err := verifyPathSum(m.b, dst, h.Sum(nil)); err != nil {
		if errors.Is(err, errTransferMismatch) {
			return fmt.Errorf("%w: %s", fs.ErrExist, filepath.Base(dst))
		}
		return err
	}
	m.job.AddSkipped(size)
	m.job.FileDone()
	return nil
}

// errTransferMismatch reports a destination whose content differs from what
// was read from the source; the destination is dropped and the source kept.
var errTransferMismatch = errors.New("transfer verification failed: destination differs from the source")

func verifyPathSum(b *lb.Browser, abs string, want []byte) error {
	rc, _, err := b.OpenPath(abs)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return err
	}
	if !bytes.Equal(h.Sum(nil), want) {
		return errTransferMismatch
	}
	return nil
}

// abortIfEncryptionUnavailable answers 503 when one of mounts is encrypted but
// this node has no key store wired (an edge, or a missing master key): the
// write endpoints fail closed there, like the text editor, instead of falling
// through to a raw-path error.
func abortIfEncryptionUnavailable(c *gin.Context, b *lb.Browser, mounts ...string) bool {
	if b.CanWriteEncrypted() {
		return false
	}
	for _, m := range mounts {
		if m != "" && b.MountEncrypted(m) {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, msgEncryptionUnavailable)
			return true
		}
	}
	return false
}

// encryptedMountName names the encrypted mount holding abs ("" when none).
func encryptedMountName(b *lb.Browser, abs string) string {
	name, _ := b.EncryptedMountOf(abs)
	return name
}

// errSymlinkSource refuses a plaintext symbolic link as a copy source: its
// target may lie outside the mount, and sealing it would import that content
// while the link itself is deleted with the source.
var errSymlinkSource = errors.New("symbolic links cannot be moved across an encryption boundary")

func refuseSymlinkSource(b *lb.Browser, src string) error {
	if _, enc := b.EncryptedMountOf(src); enc {
		return nil
	}
	if fi, err := os.Lstat(src); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return errSymlinkSource
	}
	return nil
}
