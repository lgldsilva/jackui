package downloadpurge

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/mountcheck"
)

// dataRoot is a download root as configured and with its symlinks resolved.
type dataRoot struct{ path, real string }

// contains goes by names only.
func (d dataRoot) contains(path string) bool {
	return d.path != "" && (within(path, d.path) || within(path, d.real))
}

// dataRoots are the folders torrent data may be deleted from.
type dataRoots struct {
	local            []dataRoot // download root and piece cache
	downloads, cache dataRoot   // of these; zero when unset, as shared
	shared           dataRoot
	perUser          string // real download root when its children are users' folders
	mounted          map[string]mountRoot
	remote           []string // where network disks are mounted
}

func (p *Purger) newDataRoots() dataRoots {
	r := dataRoots{mounted: map[string]mountRoot{}, remote: remoteMounts()}
	for _, dir := range []struct {
		path string
		root *dataRoot
	}{{p.downloadDir, &r.downloads}, {p.dataDir, &r.cache}} {
		if dir.path != "" {
			*dir.root = newDataRoot(dir.path)
			r.local = append(r.local, *dir.root)
		}
	}
	if p.sharedDir != "" {
		r.shared = newDataRoot(p.sharedDir)
	}
	if p.perUser && p.downloadDir != "" {
		r.perUser = r.downloads.real
	}
	return r
}

func newDataRoot(dir string) dataRoot {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	// Bounded first: the shared library may sit on a mount that hangs.
	if _, err := boundedfs.Default.Stat(abs); err != nil {
		return dataRoot{abs, abs}
	}
	real, err := boundedfs.Do(boundedfs.DefaultTimeout, func(context.Context) (string, error) { return filepath.EvalSymlinks(abs) })
	if err != nil {
		real = abs
	}
	return dataRoot{abs, real}
}

// rootFor returns the innermost root d's file at path may be deleted from. The
// shared library is one only for what auto-promote put there: an *arr row's data
// inside the folder the worker froze for it, whatever its category
// was changed to since.
func (r dataRoots) rootFor(d downloads.Download, path string) (best dataRoot, err error) {
	if d.Source == downloads.SourceArr && within(path, filepath.Clean(d.CompletionDest)) && r.promoted(d) {
		return r.shared, nil
	}
	for _, root := range r.local {
		if within(path, root.path) && len(root.path) > len(best.path) {
			best = root
		}
	}
	switch {
	case best.path == "":
		return best, errOutsideRoots
	// Only a library nested in the root tells a promotion apart by position.
	case r.shared.path != "" && r.shared.path != best.path && within(r.shared.path, best.path) && within(path, r.shared.path):
		return best, errPromoted
	}
	return best, nil
}

// promoted reports whether d's frozen folder is one auto-promote makes: directly
// in the library or in a category folder, and neither of these itself.
func (r dataRoots) promoted(d downloads.Download) bool {
	dest, lib := filepath.Clean(d.CompletionDest), r.shared.path
	if lib == "" || dest == downloads.PromoteDir(lib, d.Category) {
		return false
	}
	parent := filepath.Dir(dest)
	return parent == lib || filepath.Dir(parent) == lib
}

// inLibrary reports whether path is in the shared library, by either of its names.
func (r dataRoots) inLibrary(path string) bool { return r.shared.contains(path) }

// inCache reports whether path is in the piece cache, and not in a download folder
// kept inside it.
func (r dataRoots) inCache(path string) bool {
	inside := r.downloads.contains(path) && r.cache.contains(r.downloads.path)
	return r.cache.contains(path) && !inside
}

// cacheName returns path as the cache's layout names it, "" when it is not below
// the cache folder. A folder that is also the download folder is still the cache.
func (r dataRoots) cacheName(path string) string {
	for _, dir := range []string{r.cache.path, r.cache.real} {
		if dir != "" && within(path, dir) {
			rel, _ := filepath.Rel(dir, path)
			return filepath.Join(r.cache.path, rel)
		}
	}
	return ""
}

// inDownloads is the same for the download folder.
func (r dataRoots) inDownloads(path string) bool {
	return r.downloads.contains(path) && !r.inCache(path)
}

// inFolderOf reports whether path is in the user's own part of the download folder:
// all of it when there are no accounts.
func (r dataRoots) inFolderOf(user, path string) bool {
	if r.perUser == "" {
		return true
	}
	return filepath.IsLocal(user) && filepath.Base(user) == user && user != "." &&
		(within(path, filepath.Join(r.downloads.path, user)) || within(path, filepath.Join(r.downloads.real, user)))
}

// container reports whether dir is a root, holds one, or is a user's folder.
func (r *dataRefs) container(dir string) bool {
	return r.roots.holdsRoot(dir, r.drive.roots)
}

func (r dataRoots) holdsRoot(dir string, drive []driveRoot) bool {
	roots := append([]dataRoot{r.shared}, r.local...)
	for _, d := range drive {
		roots = append(roots, d.dataRoot)
	}
	for _, m := range r.mounted {
		roots = append(roots, m.dataRoot)
	}
	for _, root := range roots {
		if root.path != "" && (within(root.path, dir) || within(root.real, dir)) {
			return true
		}
	}
	return r.perUser != "" && filepath.Dir(dir) == r.perUser
}

// Variables only so a test can have a slow disk.
var localStat, localLstat = os.Stat, os.Lstat

// stat and lstat are bounded outside the local roots, where a mount may hang; a
// slow local disk is waited for.
func (r dataRoots) stat(p string) (os.FileInfo, error) {
	if r.isLocal(p) {
		return localStat(p)
	}
	return boundedfs.Default.Stat(p)
}

func (r dataRoots) lstat(p string) (os.FileInfo, error) {
	if r.isLocal(p) {
		return localLstat(p)
	}
	return boundedfs.Default.Lstat(p)
}

// isLocal reports whether p is in a local root, and not on a network disk mounted
// inside it.
func (r dataRoots) isLocal(p string) bool {
	for _, root := range r.local {
		for _, dir := range []string{root.path, root.real} {
			if !within(p, dir) {
				continue
			}
			rel, _ := filepath.Rel(dir, p)
			if real := filepath.Join(root.real, rel); !slices.ContainsFunc(r.remote, func(m string) bool {
				return m != root.real && within(m, root.real) && within(real, m)
			}) {
				return true
			}
		}
	}
	return false
}

// remoteMounts lists where network disks are mounted. A variable only so a test can
// have one.
var remoteMounts = func() (out []string) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	mounts, err := mountcheck.Parse(f)
	if err != nil {
		log.Printf("downloads: which disks are remote is not known: %v", err)
	}
	for _, m := range mounts {
		if remoteFS.MatchString(m.FSType) {
			out = append(out, m.Point)
		}
	}
	return out
}

var remoteFS = regexp.MustCompile(`^(fuse(\..+)?|nfs4?|cifs|smb3?|9p|ceph|glusterfs|davfs)$`)

// within reports whether p is dir or below it (both clean).
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}
