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

func (c layoutCompletion) Get(k metainfo.PieceKey) (storage.Completion, error) { return c.of(k).Get(k) }

func (c layoutCompletion) Set(k metainfo.PieceKey, complete g.Option[bool]) error {
	return c.of(k).Set(k, complete)
}

func (c layoutCompletion) Close() error { return c.durable.Close() }
