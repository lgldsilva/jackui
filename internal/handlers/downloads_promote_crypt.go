package handlers

import (
	"context"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/downloads"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// prepareEncryptedPlan is promotePreparePlan's tail when either end is an
// encrypted mount. Every existence check and the target directory go through
// the name layer: os.MkdirAll there would create a PLAINTEXT directory name
// inside the protected tree, and os.Stat cannot see a sealed file. The plan
// carries no srcInfo, which routes runPromotePlan to the crypto transfer.
func prepareEncryptedPlan(o *promoteOpts, d *downloads.Download, src, dst, targetDir string) (*promotePlan, error) {
	if _, err := o.b.StatPath(dst); err == nil && !hasPendingPromoteIntent(o.pending, src, dst) {
		return nil, fmt.Errorf("destination already exists: %s", dst)
	}
	if _, err := o.b.StatPath(src); err != nil {
		return nil, errors.New("source file does not exist")
	}
	if err := o.b.MkdirPath(targetDir); err != nil {
		return nil, lh.PublicFSError(o.b, err, targetDir)
	}
	files, bytes := lh.CountTreeFor(o.b, src)
	return &promotePlan{d: d, src: src, dst: dst, files: files, bytes: bytes}, nil
}

// movePromotePlan copies a plan: the crypto transfer for a plan prepared by
// prepareEncryptedPlan (no srcInfo), the plain move otherwise.
func movePromotePlan(o *promoteOpts, p *promotePlan, job *transfer.Job) error {
	if p.srcInfo == nil && o.b != nil {
		ctx := context.Background()
		if job != nil {
			ctx = job.Context()
		}
		return lh.PublicFSError(o.b, lh.TransferPathJob(ctx, o.b, p.src, p.dst, job), p.src, p.dst)
	}
	return lh.MovePathJob(p.src, p.dst, p.srcInfo, job, p.files, p.bytes)
}
