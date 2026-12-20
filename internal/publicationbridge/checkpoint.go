package publicationbridge

import (
	"context"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

// DefaultCheckpointEvery spaces the resume checkpoints of a pass: a resumed
// upload re-reads at most this much (plus what the provider had not yet
// acknowledged) instead of the whole prefix.
const DefaultCheckpointEvery int64 = 64 << 20

// checkpointTimeout bounds each checkpoint write, lookup and cleanup: a slow
// database must not stall the upload it only optimizes.
const checkpointTimeout = 5 * time.Second

// CheckpointStore persists resume checkpoints by origin identity
// (publicationintent.ResumeCheckpointStore in production).
type CheckpointStore interface {
	Save(ctx context.Context, origin publicationintent.OriginIdentity, cp publicationpieces.Checkpoint) error
	Latest(ctx context.Context, origin publicationintent.OriginIdentity, atMost int64) (publicationpieces.Checkpoint, bool, error)
	Forget(ctx context.Context, origin publicationintent.OriginIdentity) error
}

func (s *Stager) checkpointEvery() int64 {
	if s.cfg.CheckpointEvery > 0 {
		return s.cfg.CheckpointEvery
	}
	return DefaultCheckpointEvery
}

func (s *Stager) checkpointAlign() int64 {
	if s.cfg.CheckpointAlign > 0 {
		return s.cfg.CheckpointAlign
	}
	return 0
}

// stagedBody is the proven body plus its Source's lifetime: closing it
// closes the pass first, then the Source, and frees the torrent's slot. With
// a CheckpointStore it is also a publicationintent.ResumableBody: its pass
// records checkpoints as it goes and may start from one. Every checkpoint
// failure only costs the optimization: the pass goes on (or starts at byte
// zero) as it would without a store.
type stagedBody struct {
	*publicationpiecesstream.Body
	release   func()
	ctx       context.Context // the attempt's
	ckpt      CheckpointStore
	every     int64
	align     int64 // when > 0, saved and resumed checkpoints must be multiples of align
	lastSaved int64
	delivered int64 // bytes this body counts as delivered (Read, or a resume)
}

func (b *stagedBody) Read(p []byte) (int, error) {
	if b.ckpt != nil && b.align > 0 && len(p) > 0 {
		if limit := b.checkpointCap(len(p)); limit < len(p) {
			p = p[:limit]
		}
	}
	n, err := b.Body.Read(p)
	b.delivered += int64(n)
	if n > 0 && b.ckpt != nil && b.delivered-b.lastSaved >= b.every && (b.align == 0 || b.delivered%b.align == 0) {
		b.maybeCheckpoint()
	}
	return n, err
}

// checkpointCap trims a Read buffer so delivered lands cleanly on the next
// align-aligned checkpoint offset at or after lastSaved + every.
func (b *stagedBody) checkpointCap(bufLen int) int {
	minOff := b.lastSaved + b.every
	target := ((minOff + b.align - 1) / b.align) * b.align
	if b.delivered >= target {
		target = ((b.delivered / b.align) + 1) * b.align
	}
	if rem := target - b.delivered; rem < int64(bufLen) {
		return int(rem)
	}
	return bufLen
}

// maybeCheckpoint saves the pass's checkpoint once it is every bytes past
// the last one saved (or resumed from).
func (b *stagedBody) maybeCheckpoint() {
	cp, ok := b.Checkpoint()
	if !ok || cp.Offset-b.lastSaved < b.every || (b.align > 0 && cp.Offset%b.align != 0) {
		return
	}
	b.lastSaved = cp.Offset
	ctx, cancel := context.WithTimeout(b.ctx, checkpointTimeout)
	defer cancel()
	if err := b.ckpt.Save(ctx, b.Origin(), cp); err != nil {
		slog.Warn("publication: resume checkpoint not saved", "infohash", b.Origin().InfoHash, "file", b.Origin().FileIndex, "err", err)
	}
}

// ResumeTo implements publicationintent.ResumableBody: the latest stored
// checkpoint at or before offset, when the pass accepts it. A store failure
// or a checkpoint the pass refuses leaves the body at byte zero (0, nil).
func (b *stagedBody) ResumeTo(ctx context.Context, offset int64) (int64, error) {
	if b.ckpt == nil || ctx == nil {
		return 0, nil
	}
	lctx, cancel := context.WithTimeout(ctx, checkpointTimeout)
	defer cancel()
	cp, ok, err := b.ckpt.Latest(lctx, b.Origin(), offset)
	if err != nil {
		slog.Warn("publication: resume checkpoint lookup failed; re-reading the prefix", "infohash", b.Origin().InfoHash, "err", err)
		return 0, nil
	}
	if !ok {
		return 0, nil
	}
	if b.align > 0 && cp.Offset%b.align != 0 {
		slog.Warn("publication: ignoring unaligned resume checkpoint; re-reading the prefix", "infohash", b.Origin().InfoHash, "offset", cp.Offset, "align", b.align)
		return 0, nil
	}
	if err := b.ResumeAt(cp); err != nil {
		slog.Warn("publication: resume checkpoint refused; re-reading the prefix", "infohash", b.Origin().InfoHash, "offset", cp.Offset, "err", err)
		return 0, nil
	}
	b.lastSaved, b.delivered = cp.Offset, cp.Offset
	return cp.Offset, nil
}

func (b *stagedBody) Close() error {
	err := b.Body.Close()
	if b.ckpt != nil {
		if _, done := b.Observed(b.Origin().Length); done {
			// The pass completed: its checkpoints have served their purpose.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), checkpointTimeout)
			if ferr := b.ckpt.Forget(ctx, b.Origin()); ferr != nil {
				slog.Warn("publication: resume checkpoints not forgotten", "infohash", b.Origin().InfoHash, "err", ferr)
			}
			cancel()
		}
	}
	b.release()
	return err
}

var _ publicationintent.ResumableBody = (*stagedBody)(nil)
