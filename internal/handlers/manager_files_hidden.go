package handlers

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ManagerDriveDestinations tells where each Drive destination is mounted
// (publicationdrive.Registry implements it).
type ManagerDriveDestinations interface {
	Destinations(ctx context.Context) ([]publicationdrive.Destination, error)
}

// ManagerKnownTorrents answers what is on record about torrents that need not be
// live (see ManagerKnown).
type ManagerKnownTorrents interface {
	Names(ctx context.Context, hashes []string) (map[string]string, error)
	GetBatch(ctx context.Context, hashes []string) map[string]*streamer.CachedMeta
}

// managerCurtain is the hidden curtain of one listing. Beyond the download
// filter it judges what has no download row of its own: each file of a whole
// torrent, and the Drive copies. A Drive copy is hidden with its torrent, with
// the local file it mirrors, and when its folder is hidden on the Drive mount.
type managerCurtain struct {
	hiddenDownloadFilter
	known ManagerKnownTorrents
	// hashes are torrents hidden whole; files are single ones ("<hash>:<index>"),
	// false when judged visible.
	hashes, files map[string]bool
	// roots are the folders of the owner's whole torrents holding a hidden
	// folder whose files were not judged yet (the torrent is not live).
	roots map[string]string
	// learned are the hashes learn already looked up; named those whose name is
	// on record, already judged by it.
	learned, named map[string]bool
	// labelled are torrents whose download carries a hidden name that is still
	// the label it was added with: it counts only until the real one is known.
	labelled map[string]bool
	// remote are the hidden names as Drive has them, cleaned and shortened.
	remote map[string]bool
	// mounts are the destinations' folders on disk.
	mounts map[managerDestination]string
}

type managerDestination struct{ account, logical string }

func newManagerCurtain(ctx context.Context, filter hiddenDownloadFilter, dests ManagerDriveDestinations, known ManagerKnownTorrents) (*managerCurtain, error) {
	m := &managerCurtain{hiddenDownloadFilter: filter, known: known, hashes: map[string]bool{}, files: map[string]bool{},
		roots: map[string]string{}, learned: map[string]bool{}, named: map[string]bool{}, labelled: map[string]bool{}, mounts: map[managerDestination]string{}, remote: map[string]bool{}}
	for name := range filter.curtain.Names {
		for _, n := range publicationrequest.RemoteNames(name) {
			m.remote[strings.ToLower(n)] = true
		}
	}
	delete(m.remote, "")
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

// hidesRow judges a download row and remembers the answer for its Drive copies:
// a row hidden by what the torrent is hides all of them, one hidden by where its
// file sits hides that file's.
func (m *managerCurtain) hidesRow(d downloads.Download) bool {
	hash := strings.ToLower(d.InfoHash)
	if d.KeepSeeding {
		d.Name = "" // a Drive seed is named after its file, not the torrent
	}
	// The label a download was added with becomes the torrent's real name on the
	// way to completion. An absolute path proves nothing: clients used to send
	// them. A row linked to a file that was already there may keep its label too.
	resolved := !d.Linked && d.Status == downloads.StatusCompleted
	switch {
	case d.Name != "" && resolved:
		m.named[hash] = true
	case curtainHidden("", d.Name, m.curtain):
		m.labelled[hash] = true
		d.Name = ""
		if !m.hides(d) {
			return true
		}
	}
	switch {
	case !m.hides(d):
		if d.FileIndex == downloads.FileIndexWholeTorrent && m.hidesBelow(d.FilePath) {
			m.roots[hash] = d.FilePath
		}
		return false
	case d.KeepSeeding && !m.curtain.Hashes[hash]:
		// Its path is one Drive copy, judged by its own destination: the same
		// file may be visible at another.
	case d.FileIndex >= 0 && !curtainHidden(hash, d.Name, m.curtain):
		m.files[managerFileKey(hash, d.FileIndex)] = true
	default:
		m.hashes[hash] = true
	}
	return true
}

// visibleFiles drops the files of a whole-torrent row that sit in a hidden
// folder below it (the row itself is not hidden).
func (m *managerCurtain) visibleFiles(hash string, info *streamer.TorrentInfo) []streamer.FileInfo {
	root, ok := m.roots[hash]
	if !ok {
		return info.Files
	}
	delete(m.roots, hash) // judged here, nothing left to look up
	out := make([]streamer.FileInfo, 0, len(info.Files))
	for _, f := range info.Files {
		if !m.judgeFile(managerFileKey(hash, f.Index), root, info.Name, f.Path) {
			out = append(out, f)
		}
	}
	return out
}

// judgeFile looks a torrent's file up below root, where the download keeps it.
// One with no valid place there is hidden: it cannot be told.
func (m *managerCurtain) judgeFile(key, root, torrentName, path string) bool {
	onDisk, err := downloads.TorrentFilePath(root, torrentName, path)
	hidden := err != nil || m.hidesPath(onDisk)
	m.files[key] = m.files[key] || hidden // another row may hide it already
	return hidden
}

// learn looks up, once per torrent, what hidesIntent needs and the publications
// do not carry: the torrent's name, for a favourite hidden by name alone, and
// its files, for a hidden folder inside a torrent that is not live. A Drive
// folder cannot clear one: names are cleaned there and deep paths shortened. A
// pack folder with a hidden name does tell, about every copy of the torrent, so
// all of the owner's publications are learned before any is judged.
func (m *managerCurtain) learn(ctx context.Context, page []publicationintent.Intent) error {
	var fresh, inside []string
	for _, in := range page {
		hash := strings.ToLower(in.AssetVersion)
		if m.hiddenPackFolder(hash, in.RemoteDir) {
			m.hashes[hash] = true
		}
		if m.learned[hash] {
			continue
		}
		m.learned[hash] = true
		fresh = append(fresh, hash)
		if m.roots[hash] != "" {
			inside = append(inside, hash)
		}
	}
	m.learnFiles(ctx, inside)
	if m.known == nil || len(m.curtain.Names) == 0 || len(fresh) == 0 {
		return nil
	}
	names, err := m.known.Names(ctx, fresh)
	for hash, name := range names {
		m.named[hash] = true
		// "": there is a record, but it cannot be read.
		if name == "" || curtainHidden(hash, name, m.curtain) {
			m.hashes[hash] = true
		}
	}
	return err
}

// learnFiles hides a torrent whole when its files are not on record: which of
// them sit in the hidden folder is then unknown.
func (m *managerCurtain) learnFiles(ctx context.Context, hashes []string) {
	var metas map[string]*streamer.CachedMeta
	if m.known != nil && len(hashes) > 0 {
		metas = m.known.GetBatch(ctx, hashes)
	}
	for _, hash := range hashes {
		meta := metas[hash]
		if meta == nil || meta.Name == "" { // the paths cannot be told without the name
			m.hashes[hash] = true
			continue
		}
		for _, f := range meta.Files {
			m.judgeFile(managerFileKey(hash, f.Index), m.roots[hash], meta.Name, f.Path)
		}
	}
}

// hidesIntent judges a Drive copy, after every download row was seen and learn
// ran for all of the owner's.
func (m *managerCurtain) hidesIntent(in publicationintent.Intent) bool {
	hash := strings.ToLower(in.AssetVersion)
	if m.hashes[hash] || m.curtain.Hashes[hash] || (!m.named[hash] && (m.labelled[hash] || m.hidesByFileName(hash, in))) {
		return true
	}
	// "swarm/<hash>/<index>" or "torrent/<hash>/<index>".
	index := in.SourcePath[strings.LastIndex(in.SourcePath, "/")+1:]
	hidden, judged := m.files[hash+":"+index]
	if hidden || (!judged && m.roots[hash] != "") {
		return true // or its torrent holds a hidden folder and it was not found there
	}
	mount := m.mounts[managerDestination{in.TargetAccountID, in.DestinationID}]
	return mount != "" && m.hidesPath(filepath.Join(mount, filepath.FromSlash(in.RemoteDir), in.DisplayName))
}

// hidesByFileName judges the file's name on Drive, which is also the torrent's
// when it has a single one: it counts while the torrent's own is not on record.
func (m *managerCurtain) hidesByFileName(hash string, in publicationintent.Intent) bool {
	return m.remote[strings.ToLower(in.DisplayName)] || curtainHidden(hash, in.DisplayName, m.curtain)
}

// hiddenPackFolder tells a pack folder, "<torrent name> [<hash8>]", with a hidden
// name. The server made it from the torrent's real name.
func (m *managerCurtain) hiddenPackFolder(hash, dir string) bool {
	if len(hash) < 8 || len(m.curtain.Names) == 0 {
		return false
	}
	for part := range strings.SplitSeq(dir, "/") {
		if name, ok := strings.CutSuffix(part, " ["+hash[:8]+"]"); ok &&
			(m.remote[strings.ToLower(name)] || curtainHidden(hash, name, m.curtain)) {
			return true // a folder the user chose above may end the same way
		}
	}
	return false
}

func managerFileKey(hash string, index int) string { return hash + ":" + strconv.Itoa(index) }
