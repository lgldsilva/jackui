package local

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// listDirConcurrency bounds concurrent subdirectory inspections (inspectDir +
// isFolderLocked) during a single List call — speeds up rclone/FUSE mounts by
// overlapping round-trips without flooding the mount daemon.
const listDirConcurrency = 8

// List returns directory entries at relPath inside the given mount.
// Files are flagged isPlayable when extension matches a known video/audio type.
func (b *Browser) List(mountName, relPath string) ([]Entry, error) {
	return b.ListContext(context.Background(), mountName, relPath)
}

// ListContext is List bound to a request: a cancelled ctx stops the listing
// between entries and returns ctx.Err().
func (b *Browser) ListContext(ctx context.Context, mountName, relPath string) ([]Entry, error) {
	abs, err := b.ResolvePath(mountName, relPath)
	if err != nil {
		return nil, err
	}
	key := abs + "\x00" + strings.TrimPrefix(filepath.Clean("/"+relPath), "/")
	var generation uint64
	if b.listCache != nil {
		cached, ok, gen := b.listCache.get(key)
		if ok {
			return cached, nil
		}
		generation = gen
	}
	entries, err := b.list(newListScan(ctx, os.ReadDir), mountName, relPath)
	if err != nil {
		return nil, err
	}
	if b.listCache != nil {
		b.listCache.set(key, abs, entries, generation)
	}
	return entries, nil
}

func (b *Browser) list(scan *listScan, mountName, relPath string) ([]Entry, error) {
	abs, err := b.ResolvePath(mountName, relPath)
	if err != nil {
		return nil, err
	}
	if b.MountEncrypted(mountName) {
		return b.listEncrypted(abs, relPath)
	}

	stat, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("not a directory")
	}

	dirEntries, err := scan.readDir(abs)
	if err != nil {
		return nil, err
	}

	// Clean relPath used as prefix for entry.Path
	prefix := filepath.Clean("/" + relPath)
	prefix = strings.TrimPrefix(prefix, "/")

	out, err := scan.buildEntries(abs, prefix, dirEntries)
	if err != nil {
		return nil, err
	}

	// Directories first, then files; alphabetical within each group.
	sort.SliceStable(out, func(i, j int) bool { return lessEntry(out[i], out[j]) })

	return out, nil
}

// listEncrypted lists an encrypted directory through the namespace: plaintext
// names, plaintext sizes and the same playable flags as a plaintext mount.
func (b *Browser) listEncrypted(abs, relPath string) ([]Entry, error) {
	c := b.cryptoImpl()
	if c == nil {
		return nil, ErrEncryptionUnavailable
	}
	cryptEntries, err := c.List(abs)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimPrefix(filepath.Clean("/"+relPath), "/")
	out := make([]Entry, 0, len(cryptEntries))
	for _, ce := range cryptEntries {
		if strings.HasPrefix(ce.Name, ".") {
			continue
		}
		out = append(out, Entry{
			Name:       ce.Name,
			Path:       entryPath(prefix, ce.Name),
			IsDir:      ce.IsDir,
			Size:       ce.Size,
			IsPlayable: !ce.IsDir && IsPlayable(ce.Name),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return lessEntry(out[i], out[j]) })
	return out, nil
}

func (s *listScan) buildEntries(abs, prefix string, dirEntries []os.DirEntry) ([]Entry, error) {
	out := make([]Entry, 0, len(dirEntries))
	var dirs []os.DirEntry
	for _, de := range dirEntries {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		if de.IsDir() && !strings.HasPrefix(de.Name(), ".") {
			dirs = append(dirs, de)
			continue
		}
		if entry, ok := s.buildEntry(abs, prefix, de); ok {
			out = append(out, entry)
		}
	}
	if len(dirs) == 0 {
		return out, nil
	}
	if len(dirs) == 1 {
		if entry, ok := s.buildEntry(abs, prefix, dirs[0]); ok {
			out = append(out, entry)
		}
		return out, s.ctx.Err()
	}
	dirResults := s.buildDirsConcurrent(abs, prefix, dirs)
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	return append(out, dirResults...), nil
}

func (s *listScan) buildDirsConcurrent(abs, prefix string, dirs []os.DirEntry) []Entry {
	workers := min(listDirConcurrency, len(dirs))
	type slot struct {
		entry Entry
		ok    bool
	}
	results := make([]slot, len(dirs))
	jobs := make(chan int, len(dirs))
	for i := range dirs {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for i := range jobs {
				if s.ctx.Err() != nil {
					return
				}
				e, ok := s.buildEntry(abs, prefix, dirs[i])
				results[i] = slot{entry: e, ok: ok}
			}
		}()
	}
	wg.Wait()

	out := make([]Entry, 0, len(dirs))
	for _, r := range results {
		if r.ok {
			out = append(out, r.entry)
		}
	}
	return out
}

// buildEntry materializes a directory entry, returning ok=false for entries
// that should be skipped (unreadable info or hidden files starting with ".").
func (s *listScan) buildEntry(abs, prefix string, de os.DirEntry) (Entry, bool) {
	info, err := de.Info()
	if err != nil {
		return Entry{}, false
	}
	name := de.Name()
	if strings.HasPrefix(name, ".") {
		return Entry{}, false
	}

	entry := Entry{
		Name:    name,
		Path:    entryPath(prefix, name),
		IsDir:   de.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}
	if !entry.IsDir {
		entry.IsPlayable = IsPlayable(name)
		// A bare anacrolix ".part" is a download still in progress.
		entry.Incomplete = strings.HasSuffix(name, ".part")
		return entry, true
	}
	childAbs := filepath.Join(abs, name)
	entry.ChildCount, entry.Incomplete = s.inspectDir(childAbs)
	entry.Locked = isFolderLocked(childAbs)
	return entry, true
}

// entryPath joins the cleaned relPath prefix with an entry name.
func entryPath(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

// lessEntry orders directories before files, alphabetical within each group.
func lessEntry(a, b Entry) bool {
	if a.IsDir != b.IsDir {
		return a.IsDir
	}
	return strings.ToLower(a.Name) < strings.ToLower(b.Name)
}

var playableExtensions = map[string]bool{
	".mp4":  true,
	".m4v":  true,
	".mkv":  true,
	".avi":  true,
	".mov":  true,
	".wmv":  true,
	".webm": true,
	".flv":  true,
	".mpeg": true,
	".mpg":  true,
	".ts":   true,
	".m2ts": true,
	".mp3":  true,
	".m4a":  true,
	".aac":  true,
	".flac": true,
	".ogg":  true,
	".wav":  true,
	".opus": true,
}

// IsPlayable returns true if the filename's extension is a known video/audio type.
func IsPlayable(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return playableExtensions[ext]
}
