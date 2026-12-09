package publicationseed

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// The reasons a request is not seeding (yet), recorded in the intent's
// seed_error and retried on the next tick.
var (
	errInvalidSource     = errors.New("invalid publication source")
	errUnsafeName        = errors.New("unsafe file name or seed path")
	errMissing           = errors.New("file not found on the Drive mount")
	errSize              = errors.New("file on the Drive mount has the wrong size")
	errMountUnavailable  = errors.New("drive copy unavailable — mount missing?")
	errNoMetadata        = errors.New("torrent metadata not available yet")
	errMultiFile         = errors.New("seeding from Drive supports single-file torrents only")
	errPackIncomplete    = errors.New("waiting for every file of the pack to be verified before seeding from Drive")
	errDuplicateSeedName = errors.New("pack files share a name on the Drive mount; seeding from Drive needs distinct file names for now")
	errExisting          = errors.New("a download of this file already exists")
	errNotSeedable       = errors.New("the destination can no longer be seeded from")
	errOwnDownload       = errors.New("you already have this file downloaded; seed it from Downloads")
	errRecordSeed        = errors.New("could not record the seed")
	errInUse             = errors.New("the torrent is in use; seeding from Drive starts when it is released")
	errSeedRemoved       = errors.New("the seed's download was removed")
	errSeedStopped       = errors.New("the seed was stopped from Downloads")
)

const swarmPrefix = "swarm/"

// parseSource reads "swarm/<infohash>/<fileIndex>", the source path of a
// direct publication.
func parseSource(sourcePath string) (metainfo.Hash, int, error) {
	parts := strings.Split(strings.TrimPrefix(sourcePath, swarmPrefix), "/")
	if !strings.HasPrefix(sourcePath, swarmPrefix) || len(parts) != 2 || len(parts[0]) != 40 {
		return metainfo.Hash{}, 0, errInvalidSource
	}
	var h metainfo.Hash
	if err := h.FromHexString(parts[0]); err != nil {
		return metainfo.Hash{}, 0, errInvalidSource
	}
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 0 {
		return metainfo.Hash{}, 0, errInvalidSource
	}
	return h, idx, nil
}

type statFunc func(string) (os.FileInfo, error)

// seedFile is the published copy's path under the destination's seed_path:
// the Drive file is named after the intent's display_name. It refuses a name
// that is not one plain path component, a path escaping seedPath, and
// anything but a regular file (lstat: a symlink could point out of the
// mount) of exactly size bytes.
func seedFile(seedPath, name string, size int64, lstat statFunc) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || !filepath.IsAbs(seedPath) {
		return "", errUnsafeName
	}
	root := filepath.Clean(seedPath)
	p := filepath.Join(root, name)
	if filepath.Dir(p) != root {
		return "", errUnsafeName
	}
	if err := checkFile(p, size, lstat); err != nil {
		return "", err
	}
	return p, nil
}

// checkFile requires a regular file of exactly size bytes at p.
func checkFile(p string, size int64, lstat statFunc) error {
	st, err := lstat(p)
	switch {
	case errors.Is(err, boundedfs.ErrTimeout):
		return errMountUnavailable
	case err != nil || !st.Mode().IsRegular():
		return errMissing
	case st.Size() != size:
		return errSize
	}
	return nil
}
