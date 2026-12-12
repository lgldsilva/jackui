package publicationrequest

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

const (
	// maxRemoteDirDepth mirrors publicationdrive's maxPackDepth: a folder
	// chain deeper than this is refused at upload, so packDirUnder folds
	// the directories into a digest before it gets there.
	maxRemoteDirDepth = 32
	// maxSubdirParts bounds a batch sub-folder (the watch folder allows 8).
	maxSubdirParts = 16
)

// ValidSubdir reports whether dir can prefix a pack's Drive folder path:
// "" or '/'-joined components that are each already clean folder names
// (folderComponent leaves them unchanged), at most maxSubdirParts deep.
func ValidSubdir(dir string) bool {
	if dir == "" {
		return true
	}
	parts := strings.Split(dir, "/")
	if len(parts) > maxSubdirParts || !publicationintent.ValidRemoteDir(dir) {
		return false
	}
	for _, p := range parts {
		if p == "" || p != folderComponent(p) || strings.ContainsRune(p, '\\') {
			return false
		}
	}
	return true
}

// packDirUnder is packDir under a (valid) sub-folder prefix. A single-file
// torrent publishes into the prefix itself. When the full path is over the
// schema bound or deeper than maxRemoteDirDepth, the file's directories
// become a digest under "<prefix>/<torrent folder>", so files stay apart.
func packDirUnder(prefix string, info *metainfo.Info, hash metainfo.Hash, index int) string {
	if len(info.Files) == 0 {
		if index != 0 {
			return ""
		}
		return prefix
	}
	if index < 0 || index >= len(info.Files) {
		return ""
	}
	head := packFolderName(info.BestName(), hash)
	if prefix != "" {
		head = prefix + "/" + head
	}
	parts := []string{head}
	if p := info.Files[index].BestPath(); len(p) > 1 {
		for _, c := range p[:len(p)-1] {
			parts = append(parts, folderComponent(c))
		}
	}
	dir := strings.Join(parts, "/")
	if publicationintent.ValidRemoteDir(dir) && strings.Count(dir, "/") < maxRemoteDirDepth {
		return dir
	}
	sum := sha256.Sum256([]byte(dir))
	return head + "/" + hex.EncodeToString(sum[:8])
}
