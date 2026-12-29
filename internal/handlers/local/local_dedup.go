package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Duplicate detection for the Local Files page: find files whose content looks
// identical even when the names differ, scoped to the current folder
// (recursive). Two cheap, rclone-friendly stages avoid ever downloading a whole
// file (a full read on a Drive/rclone mount = a network fetch of the entire
// object):
//
//  1. Group by byte size — a content match is impossible across sizes, so this
//     free metadata pre-filter discards the vast majority of files.
//  2. Within a size group, fingerprint each file by hashing only its size + the
//     first and last dupSampleBytes (two small RANGED reads the FUSE layer turns
//     into partial fetches), never the middle.
//
// The result is a list of CANDIDATES, not of copies. A file can share size, head
// and tail with another and still differ: an unfinished download is written at
// its final size, with its ends first and a hole in the middle, so it looks just
// like the finished one. Nothing may be deleted on the strength of this
// fingerprint: LocalDuplicatesDelete compares whole files first.
const dupSampleBytes = 64 << 10 // 64 KiB sampled from each end

type dupFile struct {
	Path    string    `json:"path"` // mount-root-relative (the delete endpoint re-validates containment)
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

type dupGroup struct {
	Hash  string    `json:"hash"`
	Size  int64     `json:"size"`
	Files []dupFile `json:"files"`
}

// LocalDuplicates handles GET /api/local/duplicates?mount=&path= — read-only
// scan that returns groups of ≥2 candidate duplicates under the folder. remote
// tells the page that nothing found here can be deleted (see refusedRemote).
func LocalDuplicates(b *lb.Browser, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		if mount == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "missing mount parameter")
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		scoped := ScopePath(b, c, mount, c.Query("path"))
		groups, err := findDuplicates(c.Request.Context(), b, mount, scoped, func(entries []lb.Entry) []lb.Entry {
			// Keep the full scoped Path so fingerprintGroup's ResolvePath lands on
			// the real file (UserSubpath mounts); strip only for the hidden compare.
			entries = filterHiddenLocalScoped(c, s, b, mount, scopeUser(c), entries)
			filtered, _ := filterScopedReads(c, mount, entries)
			return filtered
		})
		if c.IsAborted() {
			return
		}
		if err != nil {
			if os.IsNotExist(err) {
				httpshared.RespondErrorMessage(c, http.StatusNotFound, "path not found")
				return
			}
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"groups": groups, "total": len(groups), "remote": remoteFolder(b, mount, scoped)})
	}
}

func remoteFolder(b *lb.Browser, mount, scoped string) bool {
	abs, err := b.ResolvePath(mount, scoped)
	return err == nil && isRemoteFS(abs)
}

func findDuplicates(ctx context.Context, b *lb.Browser, mount, scopedBase string, filter func([]lb.Entry) []lb.Entry) ([]dupGroup, error) {
	entries, err := b.Walk(mount, scopedBase, false)
	if err != nil {
		return nil, err
	}
	if filter != nil {
		entries = filter(entries)
	}
	groups := []dupGroup{}
	// Pre-filter by size: a content match is impossible across different sizes,
	// so only sizes shared by ≥2 files are worth hashing.
	for size, list := range groupBySize(entries) {
		if len(list) < 2 {
			continue
		}
		for hash, dups := range fingerprintGroup(ctx, b, mount, list) {
			if len(dups) >= 2 {
				groups = append(groups, makeDupGroup(hash, size, dups))
			}
		}
	}
	sortDupGroups(groups)
	return groups, nil
}

// groupBySize buckets files by byte size, skipping empty files (which would all
// "match" trivially).
func groupBySize(entries []lb.Entry) map[int64][]lb.Entry {
	bySize := map[int64][]lb.Entry{}
	for _, e := range entries {
		if e.Size > 0 {
			bySize[e.Size] = append(bySize[e.Size], e)
		}
	}
	return bySize
}

// fingerprintGroup hashes each file in a same-size bucket and groups by
// fingerprint. Unreadable files are skipped; a cancelled context stops early
// (the partial result is still useful for the read-only scan).
func fingerprintGroup(ctx context.Context, b *lb.Browser, mount string, list []lb.Entry) map[string][]lb.Entry {
	byHash := map[string][]lb.Entry{}
	for _, e := range list {
		if ctx.Err() != nil {
			break
		}
		abs, rerr := b.ResolvePath(mount, e.Path)
		if rerr != nil {
			continue
		}
		h, herr := fingerprintFile(abs, e.Size)
		if herr != nil {
			continue
		}
		byHash[h] = append(byHash[h], e)
	}
	return byHash
}

func makeDupGroup(hash string, size int64, dups []lb.Entry) dupGroup {
	g := dupGroup{Hash: hash, Size: size, Files: []dupFile{}}
	for _, e := range dups {
		g.Files = append(g.Files, dupFile{Path: e.Path, Name: e.Name, Size: e.Size, ModTime: e.ModTime})
	}
	sort.Slice(g.Files, func(i, j int) bool { return g.Files[i].Path < g.Files[j].Path })
	return g
}

// sortDupGroups gives a stable order (map iteration is random) so the UI and
// tests see deterministic output.
func sortDupGroups(groups []dupGroup) {
	sort.Slice(groups, func(i, j int) bool {
		if len(groups[i].Files) == 0 || len(groups[j].Files) == 0 {
			return groups[i].Hash < groups[j].Hash
		}
		return groups[i].Files[0].Path < groups[j].Files[0].Path
	})
}

// fingerprintFile hashes size + head + tail WITHOUT reading the middle, so on
// an rclone/Drive mount it costs two small ranged reads instead of downloading
// the whole object. Files at or under 2*dupSampleBytes are hashed whole (they're
// already tiny). The size is folded in so length alone always distinguishes.
func fingerprintFile(abs string, size int64) (string, error) {
	// #nosec G304 -- path validado por Browser.ResolvePath (guarda traversal/symlink) ou derivado de hash/config interna
	f, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	fmt.Fprintf(h, "%d:", size)
	if size <= 2*dupSampleBytes {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	head := make([]byte, dupSampleBytes)
	if _, err := io.ReadFull(f, head); err != nil {
		return "", err
	}
	h.Write(head)
	tail := make([]byte, dupSampleBytes)
	if _, err := f.ReadAt(tail, size-dupSampleBytes); err != nil && err != io.EOF {
		return "", err
	}
	h.Write(tail)
	return hex.EncodeToString(h.Sum(nil)), nil
}
