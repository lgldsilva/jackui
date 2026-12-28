package handlers

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ManagerDriveDestinations tells where each Drive destination is mounted
// (publicationdrive.Registry implements it).
type ManagerDriveDestinations interface {
	Destinations(ctx context.Context) ([]publicationdrive.Destination, error)
}

// managerCurtain is the hidden curtain of one listing. Beyond the download
// filter it judges what has no download row of its own: each file of a whole
// torrent, and the Drive copies. A Drive copy is hidden with its torrent, with
// the local file it mirrors, and when its folder is hidden on the Drive mount.
type managerCurtain struct {
	hiddenDownloadFilter
	// hashes are torrents hidden whole through a download row; files are single
	// ones ("<hash>:<index>").
	hashes map[string]bool
	files  map[string]bool
	// roots are the folders of the owner's whole-torrent rows, by hash: where a
	// Drive copy's layout is looked up when the torrent is not live.
	roots map[string][]string
	// mounts are the destinations' folders on disk.
	mounts map[managerDestination]string
}

type managerDestination struct{ account, logical string }

func newManagerCurtain(ctx context.Context, filter hiddenDownloadFilter, dests ManagerDriveDestinations) (*managerCurtain, error) {
	m := &managerCurtain{hiddenDownloadFilter: filter, hashes: map[string]bool{}, files: map[string]bool{},
		roots: map[string][]string{}, mounts: map[managerDestination]string{}}
	if dests == nil || len(filter.prefixes) == 0 {
		return m, nil
	}
	list, err := dests.Destinations(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range list {
		if d.SeedPath != "" {
			m.mounts[managerDestination{d.AccountID, d.LogicalID}] = d.SeedPath
		}
	}
	return m, nil
}

// hidesRow judges a download row and remembers the answer for its Drive copy.
func (m *managerCurtain) hidesRow(d downloads.Download) bool {
	hash := strings.ToLower(d.InfoHash)
	if !m.hides(d) {
		if d.FileIndex == downloads.FileIndexWholeTorrent && d.FilePath != "" {
			m.roots[hash] = append(m.roots[hash], d.FilePath)
		}
		return false
	}
	if d.FileIndex >= 0 {
		m.files[managerFileKey(hash, d.FileIndex)] = true
	} else {
		m.hashes[hash] = true
	}
	return true
}

// visibleFiles drops the files of a whole-torrent row that sit in a hidden
// folder below it (the row itself is not hidden).
func (m *managerCurtain) visibleFiles(d downloads.Download, files []streamer.FileInfo) []streamer.FileInfo {
	if len(m.prefixes) == 0 || d.FilePath == "" {
		return files
	}
	out := make([]streamer.FileInfo, 0, len(files))
	for _, f := range files {
		if m.hidesUnder(d.FilePath, managerLayoutPath(f.Path)) {
			m.files[managerFileKey(strings.ToLower(d.InfoHash), f.Index)] = true
			continue
		}
		out = append(out, f)
	}
	return out
}

func (m *managerCurtain) hidesUnder(root, rel string) bool {
	return m.hidesPath(filepath.Join(root, filepath.FromSlash(rel)))
}

// hidesIntent judges a Drive copy. It runs after every download row was seen.
func (m *managerCurtain) hidesIntent(in publicationintent.Intent) bool {
	hash := strings.ToLower(in.AssetVersion)
	pack, layout := managerPackLayout(in, hash)
	if m.hashes[hash] || curtainHidden(hash, in.DisplayName, m.curtain) || (pack != "" && curtainHidden(hash, pack, m.curtain)) {
		return true
	}
	if index, ok := managerIntentIndex(in); ok && m.files[managerFileKey(hash, index)] {
		return true
	}
	for _, root := range m.roots[hash] {
		if m.hidesUnder(root, layout) {
			return true
		}
	}
	mount := m.mounts[managerDestination{in.TargetAccountID, in.DestinationID}]
	return mount != "" && m.hidesUnder(mount, in.RemoteDir+"/"+in.DisplayName)
}

func managerFileKey(hash string, index int) string { return hash + ":" + strconv.Itoa(index) }

// managerLayoutPath is a torrent file's path below the torrent's own folder,
// which a download may have renamed.
func managerLayoutPath(p string) string {
	if _, rest, ok := strings.Cut(p, "/"); ok {
		return rest
	}
	return p
}

// managerPackLayout splits a pack file's remote folder at the pack's own one,
// "<torrent name> [<hash8>]": the torrent's name, and the file's path below it.
// Folders above it (a private destination's user, a watched sub-folder) are not
// the torrent's.
func managerPackLayout(in publicationintent.Intent, hash string) (pack, layout string) {
	if len(hash) < 8 || in.RemoteDir == "" {
		return "", in.DisplayName
	}
	parts := strings.Split(in.RemoteDir, "/")
	for i, part := range parts {
		if name, ok := strings.CutSuffix(part, " ["+hash[:8]+"]"); ok {
			return name, strings.Join(append(parts[i+1:len(parts):len(parts)], in.DisplayName), "/")
		}
	}
	return "", in.DisplayName
}

// managerIntentIndex reads the file index out of "swarm/<hash>/<index>" or
// "torrent/<hash>/<index>".
func managerIntentIndex(in publicationintent.Intent) (int, bool) {
	index, err := strconv.Atoi(in.SourcePath[strings.LastIndex(in.SourcePath, "/")+1:])
	return index, err == nil
}
