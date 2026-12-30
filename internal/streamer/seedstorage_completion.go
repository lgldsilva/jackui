package streamer

import (
	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// layoutCompletion keeps the verdict of a piece in the shared database only when
// every byte of it lives in relocated files. The verdict says nothing about where
// the data was, and a file's place changes: once its finished copy is deleted,
// the torrent reads it from the piece cache, where a player may have left a file
// of the right size full of holes. The other pieces are remembered for as long as
// the torrent is loaded, so their data is hashed before it is trusted.
type layoutCompletion struct {
	durable storage.PieceCompletion
	session storage.PieceCompletion
	settled []bool // by piece: wholly relocated
	// A twin borrows the original's verdicts but can only override them locally.
	seed   metainfo.Hash
	repair *seedRepair
}

func newLayoutCompletion(info *metainfo.Info, relocated *fileIndexSet, durable storage.PieceCompletion) layoutCompletion {
	settled := lockedPieces(info, relocated)
	for i := range borderRanges(info, relocated, settled) {
		settled[i] = false
	}
	return layoutCompletion{durable: durable, session: storage.NewMapPieceCompletion(), settled: settled}
}

func (c layoutCompletion) of(k metainfo.PieceKey) storage.PieceCompletion {
	if k.Index >= 0 && k.Index < len(c.settled) && c.settled[k.Index] {
		return c.durable
	}
	return c.session
}

func (c layoutCompletion) Get(k metainfo.PieceKey) (storage.Completion, error) {
	if !c.seed.IsZero() {
		if local, err := c.session.Get(k); local.Ok || err != nil {
			return local, err
		}
		k.InfoHash = c.seed
	}
	return c.of(k).Get(k)
}

// Set saves a verdict at once. The shared database holds a completed piece in
// memory until a Checkpoint, and a killed process would read a whole Drive pack
// again. Checkpoint is called here, not exposed: anacrolix would fsync the
// piece's files before each one (see Persistent).
func (c layoutCompletion) Set(k metainfo.PieceKey, complete g.Option[bool]) error {
	if !c.seed.IsZero() {
		// A cleared verdict must not fall back to the seed's positive one.
		return c.session.Set(k, g.Some(complete.Ok && complete.Value))
	}
	store := c.of(k)
	if err := store.Set(k, complete); err != nil {
		return err
	}
	if c.repair != nil && k.Index >= 0 && k.Index < len(c.settled) && c.settled[k.Index] {
		c.repair.record(k.Index, complete.Ok && !complete.Value)
	}
	if cp, ok := store.(storage.PieceCompletionCheckpointer); ok {
		return cp.Checkpoint([]metainfo.PieceKey{k})
	}
	return nil
}

// Persistent only tells anacrolix whether to fsync a piece's files before its
// verdict counts. Nothing here needs it: a saved verdict is about files that are
// never written, often on a Drive mount, and the others are not saved.
func (c layoutCompletion) Persistent() bool { return false }

func (c layoutCompletion) Close() error {
	if !c.seed.IsZero() {
		return c.session.Close()
	}
	return c.durable.Close()
}
