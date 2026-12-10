package handlers

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/downloads"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// reconcileEncryptedPromote resumes a promote into or out of an encrypted
// mount. Every check goes through the name layer: os.Stat cannot see a sealed
// file (the intent would be dropped as "already done") and os.MkdirAll or
// os.Rename would put plaintext names and bytes inside the protected tree.
// Without a usable key store the intent is KEPT for the next boot.
func reconcileEncryptedPromote(base *promoteOpts, pl promotePayload, pt transfer.Pending) {
	b := base.b
	if _, err := b.StatPath(pt.Src); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("transfer reconcile: encrypted promote #%d kept for a later boot: source unavailable", pl.DownloadID)
			return
		}
		if _, dstErr := b.StatPath(pt.Dst); dstErr == nil && pl.DownloadID > 0 {
			_ = base.store.SetFilePath(pendingCtx(), pl.UserID, pl.DownloadID, pt.Dst)
		}
		_ = base.pending.Remove(pendingCtx(), pt.ID)
		return
	}
	if err := b.MkdirPath(filepath.Dir(pt.Dst)); err != nil {
		log.Printf("transfer reconcile: encrypted promote #%d kept for a later boot: destination unavailable", pl.DownloadID)
		return
	}
	d, _ := base.store.Get(pendingCtx(), pl.UserID, pl.DownloadID)
	if d == nil {
		d = &downloads.Download{ID: pl.DownloadID}
	}
	files, bytes := lh.CountTreeFor(b, pt.Src)
	o := &promoteOpts{store: base.store, s: base.s, userID: pl.UserID, keepSeeding: pl.KeepSeeding,
		tracker: base.tracker, pending: base.pending, b: b}
	// No srcInfo: movePromotePlan takes the crypto transfer, which resumes an
	// identical destination file by file and refuses a different one.
	submitReconciledPromote(o, &promotePlan{d: d, src: pt.Src, dst: pt.Dst, files: files, bytes: bytes}, pt.ID)
}
