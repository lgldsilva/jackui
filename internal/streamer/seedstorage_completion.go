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
	// as is the hash the verdicts are filed under: a twin shares those of the
	// seed whose files it reads.
	as metainfo.Hash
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
	return c.of(k).Get(c.key(k))
}

func (c layoutCompletion) key(k metainfo.PieceKey) metainfo.PieceKey {
	if !c.as.IsZero() {
		k.InfoHash = c.as
	}
	return k
}

// Set saves a verdict at once. The shared database holds a completed piece in
// memory until a Checkpoint, and a killed process would read a whole Drive pack
// again. Checkpoint is called here, not exposed: anacrolix would fsync the
// piece's files before each one (see Persistent).
func (c layoutCompletion) Set(k metainfo.PieceKey, complete g.Option[bool]) error {
	store := c.of(k)
	k = c.key(k)
	if err := store.Set(k, complete); err != nil {
		return err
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

func (c layoutCompletion) Close() error { return c.durable.Close() }
