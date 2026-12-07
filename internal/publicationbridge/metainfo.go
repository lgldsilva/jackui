package publicationbridge

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

// DirMetainfo reads <Dir>/<infohash hex>.torrent: the layout of the
// streamer's metainfo cache (streamer.MetainfoPath). The file must be a
// regular file (not a link) within publicationpieces.MaxMetainfoBytes; what
// it contains is judged by Admit, not here.
type DirMetainfo struct{ Dir string }

// Metainfo implements MetainfoStore.
func (d DirMetainfo) Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error) {
	if ctx == nil || !filepath.IsAbs(d.Dir) {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(d.Dir, infoHash.HexString()+".torrent")
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoMetainfo, infoHash.HexString())
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > publicationpieces.MaxMetainfoBytes {
		return nil, fmt.Errorf("%w: %s is not a regular file within the metainfo bound", ErrNoMetainfo, infoHash.HexString())
	}
	doc, err := io.ReadAll(io.LimitReader(f, publicationpieces.MaxMetainfoBytes+1))
	if err != nil || int64(len(doc)) > publicationpieces.MaxMetainfoBytes {
		return nil, fmt.Errorf("%w: %s could not be read within the metainfo bound", ErrNoMetainfo, infoHash.HexString())
	}
	return doc, nil
}
