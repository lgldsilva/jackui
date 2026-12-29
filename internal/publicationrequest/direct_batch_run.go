package publicationrequest

import (
	"context"
	"errors"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

// BulkIntents is what lets a batch write many intents per round trip
// (publicationintent.Store); an Intents without it is written one by one.
type BulkIntents interface {
	CreateMany(ctx context.Context, ins []publicationintent.Intent) (map[string]publicationintent.Intent, error)
	PackMembers(ctx context.Context, owner int64, k publicationintent.PackKey) ([]publicationintent.Intent, error)
}

// batchRun is one Run's admitted torrent and its running count.
type batchRun struct {
	b      *DirectBatch
	doc    []byte
	docSum [32]byte
	info   *metainfo.Info
	pack   *publicationpiecesstream.PackAdmission
	report func(BatchProgress)
	each   func(publicationintent.Intent)
	// known are the pack's intents that already existed when the run
	// started, by id: a re-run (resuming a batch a restart cut short) then
	// costs no round trip per file already asked for.
	known map[string]publicationintent.Intent
	p     BatchProgress
}

func (r *batchRun) bulk() (BulkIntents, bool) {
	b, ok := r.b.s.cfg.Intents.(BulkIntents)
	return b, ok
}

// packMembers reads the pack's existing intents once; a failure only costs
// speed (each file is then resolved through Create's conflict).
func (r *batchRun) packMembers(ctx context.Context) map[string]publicationintent.Intent {
	known := map[string]publicationintent.Intent{}
	bulk, ok := r.bulk()
	if !ok {
		return known
	}
	members, err := bulk.PackMembers(ctx, r.b.userID, publicationintent.PackKey{InfoHash: r.b.hash.HexString(), AccountID: r.b.req.Account, LogicalID: r.b.req.Logical})
	if err != nil {
		return known
	}
	for _, m := range members {
		known[m.ID] = m
	}
	return known
}

// record counts one file's outcome and reports the progress.
func (r *batchRun) record(index int, in publicationintent.Intent, o outcome, err error) {
	r.p.count(o, err)
	if r.p.Total <= MaxFileResults && o != outcomeCreated {
		r.p.Files = append(r.p.Files, FileResult{Index: index, Folder: in.RemoteDir, Skipped: o == outcomeSkipped, Err: err})
	}
	if r.each != nil && (o == outcomeCreated || o == outcomeExisting) {
		if in.RemoteDir != "" || r.pack.NumFiles() > 1 {
			in.BatchOrder = r.b.seedOrder
		}
		r.each(in)
	}
	notify(r.report, r.p)
}

// chunk handles up to MaxCreateMany files: the ones already known are
// resolved without a write, the others are created together.
func (r *batchRun) chunk(ctx context.Context, indices []int) {
	var fresh []publicationintent.Intent
	for _, index := range indices {
		in, o, err := r.intent(index)
		switch {
		case o != outcomeCreated:
			r.record(index, in, o, err)
		default:
			if have, ok := r.known[in.ID]; ok {
				got, o, err := r.resolveKnown(ctx, in, have)
				r.record(index, got, o, err)
				continue
			}
			fresh = append(fresh, in)
		}
	}
	r.create(ctx, fresh)
}

// intent builds one file's intent; outcomeCreated means "to be created".
// An empty file has no bytes to publish: it is skipped, not refused.
func (r *batchRun) intent(index int) (publicationintent.Intent, outcome, error) {
	b := r.b
	length, ok := r.pack.FileLength(index)
	if !ok {
		return publicationintent.Intent{}, outcomeFailed, ErrNotReady
	}
	if length == 0 {
		return publicationintent.Intent{}, outcomeSkipped, nil
	}
	f, err := r.pack.File(index, length)
	if err != nil {
		return publicationintent.Intent{}, outcomeFailed, ErrSource
	}
	_, name, _ := fileOf(r.info, index)
	t := target{hash: b.hash, doc: r.doc, index: index, size: length, name: name, dir: packDirUnder(b.req.Subdir, r.info, b.hash, index), prefix: swarmSourcePrefix}
	in := intentOf(b.at.node, b.userID, b.req.Account, b.req.Logical, t, f, r.docSum)
	in.TargetNodeID = b.at.targetOf()
	return in, outcomeCreated, nil
}

// resolveKnown is existingDirect for an intent read with the pack: a live
// one asked for on the node it runs on (or automatically) is Existing with
// no further query; anything else (cancelled, failed, another node) goes
// through existingDirect.
func (r *batchRun) resolveKnown(ctx context.Context, in, have publicationintent.Intent) (publicationintent.Intent, outcome, error) {
	at := r.b.at
	if have.OwnerID == r.b.userID && IsSwarmSource(have.SourcePath) && have.State != publicationintent.Failed &&
		(!at.picked || have.SourceNodeID == at.node || have.State == publicationintent.RemoteVerified) {
		return have, outcomeExisting, nil
	}
	return r.existing(ctx, in)
}

func (r *batchRun) existing(ctx context.Context, in publicationintent.Intent) (publicationintent.Intent, outcome, error) {
	if r.b.req.keepsCancelled(in.Origin.FileIndex) {
		have, err := r.b.s.cfg.Intents.Get(ctx, in.ID)
		if err != nil {
			return publicationintent.Intent{}, outcomeFailed, err
		}
		if have.OwnerID == r.b.userID && have.State == publicationintent.Failed && have.Failure == publicationintent.CancelledFailure {
			return publicationintent.Intent{}, outcomeSkipped, nil
		}
	}
	got, err := r.b.s.existingDirect(ctx, r.b.userID, in.ID, r.b.at)
	if err != nil {
		return publicationintent.Intent{}, outcomeFailed, err
	}
	return got, outcomeExisting, nil
}

// create writes the fresh intents in one transaction when it can; when the
// store cannot (no bulk support, or the transaction refused one of them) it
// creates them one by one, so each refusal is counted against its file.
func (r *batchRun) create(ctx context.Context, fresh []publicationintent.Intent) {
	if len(fresh) == 0 {
		return
	}
	if bulk, ok := r.bulk(); ok {
		if created, err := bulk.CreateMany(ctx, fresh); err == nil {
			for _, in := range fresh {
				if out, ok := created[in.ID]; ok {
					r.record(in.Origin.FileIndex, out, outcomeCreated, nil)
				} else {
					got, o, err := r.existing(ctx, in)
					r.record(in.Origin.FileIndex, got, o, err)
				}
			}
			return
		}
	}
	for _, in := range fresh {
		if ctx.Err() != nil {
			return
		}
		got, o, err := r.createOne(ctx, in)
		r.record(in.Origin.FileIndex, got, o, err)
	}
}

func (r *batchRun) createOne(ctx context.Context, in publicationintent.Intent) (publicationintent.Intent, outcome, error) {
	created, err := r.b.s.cfg.Intents.Create(ctx, in)
	switch {
	case errors.Is(err, publicationintent.ErrConflict):
		return r.existing(ctx, in)
	case err != nil:
		return publicationintent.Intent{}, outcomeFailed, folderRefused(err)
	}
	return created, outcomeCreated, nil
}
