package publicationseed

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// The reasons a candidate cannot be seeded yet, recorded (short) in the
// intent's seed_error and retried on the next tick.
var (
	errInvalidSource = errors.New("invalid publication source")
	errUnsafeName    = errors.New("unsafe file name or seed path")
	errMissing       = errors.New("file not found on the Drive mount")
	errSize          = errors.New("file on the Drive mount has the wrong size")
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

// seedFile is the published copy's path under the destination's seed_path:
// the Drive file is named after the intent's display_name. It refuses a name
// that is not one plain path component, a path escaping seedPath, and
// anything but a regular file (a symlink could point out of the mount) of
// exactly size bytes.
func seedFile(seedPath, name string, size int64) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || !filepath.IsAbs(seedPath) {
		return "", errUnsafeName
	}
	root := filepath.Clean(seedPath)
	p := filepath.Join(root, name)
	if filepath.Dir(p) != root {
		return "", errUnsafeName
	}
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", errMissing
	}
	if st.Size() != size {
		return "", errSize
	}
	return p, nil
}
