package watchfolder

import (
	"context"
	"io/fs"
	"log"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

const (
	maxWalkDepth     = maxSubFolders + 2 // deeper items are seen (and failed), deeper still ignored
	maxVisitsPerScan = 20000
	maxProcDepth     = maxWalkDepth + 2
)

// fileSig is what must not change between two scans for a file to count as
// completely written (a share may show it while it is still being copied).
type fileSig struct {
	size  int64
	mtime time.Time
}

// job is a claimed file in _processing.
type job struct {
	path  string // relative to torrents/
	token string
	route Route
}

// orderJobs puts local items first: a slow Drive batch never holds up a
// local download behind it.
func orderJobs(jobs []job, aliases map[string]Alias) []job {
	slices.SortStableFunc(jobs, func(a, b job) int {
		return boolRank(aliases[a.route.Alias].drive()) - boolRank(aliases[b.route.Alias].drive())
	})
	return jobs
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// walker is one scan's walk state.
type walker struct {
	root   *os.Root
	seen   map[string]fileSig
	ready  []string
	visits int
}

// discover walks every alias folder, claims the files that were stable
// since the previous scan (at most maxClaimsPerScan) and fails at once the
// ones whose location is invalid. Anything else under torrents/ is left
// alone.
func (w *Worker) discover(ctx context.Context, root *os.Root, owner int) []job {
	wk := &walker{root: root, seen: map[string]fileSig{}}
	names := make([]string, 0, len(w.cfg.Aliases))
	for n := range w.cfg.Aliases {
		names = append(names, n)
	}
	slices.Sort(names)
	w.rotation++
	for i := range names {
		name := names[(i+w.rotation)%len(names)]
		if fi, err := root.Lstat(name); err != nil || !fi.IsDir() {
			w.logOnce("alias:"+name, "watchfolder: alias folder %q is missing or not a folder", name)
			continue
		}
		w.walk(wk, name, 0)
	}
	if wk.visits >= maxVisitsPerScan {
		w.logOnce("visits", "watchfolder: more than %d entries under the aliases; the rest waits", maxVisitsPerScan)
	}
	w.carryOver(wk)
	ready := wk.ready
	var jobs []job
	for _, rel := range ready {
		if len(jobs) >= maxClaimsPerScan || ctx.Err() != nil {
			break
		}
		delete(wk.seen, rel) // claimed or failed: it leaves the folder either way
		if j, ok := w.take(ctx, root, rel, owner); ok {
			jobs = append(jobs, j)
		}
	}
	w.stable = wk.seen
	return jobs
}

// carryOver keeps, after a walk cut short by the visit cap, the earlier
// sightings of files this walk did not reach, so a file seen only in
// alternate scans still becomes stable (bounded at twice the cap).
func (w *Worker) carryOver(wk *walker) {
	if wk.visits < maxVisitsPerScan {
		return
	}
	for rel, sig := range w.stable {
		if len(wk.seen) >= 2*maxVisitsPerScan {
			return
		}
		if _, ok := wk.seen[rel]; !ok {
			wk.seen[rel] = sig
		}
	}
}

// walk lists dir (never following a symlink) and records candidates.
func (w *Worker) walk(wk *walker, dir string, depth int) {
	f, err := wk.root.Open(dir)
	if err != nil {
		return
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return
	}
	for _, e := range entries {
		if wk.visits >= maxVisitsPerScan {
			return
		}
		wk.visits++
		rel := path.Join(dir, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			continue
		case e.IsDir():
			if depth < maxWalkDepth && !systemFolder(e.Name()) {
				w.walk(wk, rel, depth+1)
			}
		case e.Type().IsRegular() && candidateName(e.Name()):
			w.observe(wk, rel)
		}
	}
}

// systemFolder names folders a share or NAS keeps for itself (recycle
// bins, thumbnails, snapshots): never walked, never a destination.
func systemFolder(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "#")
}

// observe records rel's signature; it is ready when unchanged since the
// previous scan.
func (w *Worker) observe(wk *walker, rel string) {
	fi, err := wk.root.Lstat(rel)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return
	}
	sig := fileSig{size: fi.Size(), mtime: fi.ModTime()}
	wk.seen[rel] = sig
	if prev, ok := w.stable[rel]; ok && prev == sig {
		wk.ready = append(wk.ready, rel)
	}
}

// take claims a ready file, or fails it in place when its location makes
// it invalid (bad name, unsupported modifier).
func (w *Worker) take(ctx context.Context, root *os.Root, rel string, owner int) (job, bool) {
	r, _ := parseRoute(rel)
	reason := r.Reason
	if reason == "" && r.Paused && w.cfg.Aliases[r.Alias].drive() {
		reason = ReasonModifierUnsupported // Phase 2: held Drive publications
	}
	token := newToken()
	if reason != "" {
		w.failInPlace(ctx, root, rel, r, reason, token, owner)
		return job{}, false
	}
	p, err := claim(root, r, token)
	if err != nil {
		log.Printf("watchfolder: claim %q: %v", rel, err)
		return job{}, false
	}
	return job{path: p, token: token, route: r}, true
}

// recover lists what _processing holds: files claimed by an earlier scan
// that did not finish (crash, restart, infrastructure error).
func (w *Worker) recover(root *os.Root) []job {
	var jobs []job
	var visit func(dir string, depth int)
	visit = func(dir string, depth int) {
		f, err := root.Open(dir)
		if err != nil {
			return
		}
		entries, _ := f.ReadDir(-1)
		_ = f.Close()
		for _, e := range entries {
			rel := path.Join(dir, e.Name())
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				// Only a swap between walk and claim puts one here: drop the
				// link itself (never its target).
				_ = root.Remove(rel)
			case e.IsDir() && depth < maxProcDepth:
				visit(rel, depth+1)
			case e.Type().IsRegular():
				if j, ok := procJob(rel); ok {
					jobs = append(jobs, j)
				} else {
					w.logOnce("proc:"+rel, "watchfolder: leaving unexpected file %q in _processing alone", rel)
				}
			}
		}
	}
	visit(dirProcessing, 0)
	return jobs
}

// procJob rebuilds the job of a claimed file from its mirrored path.
func procJob(rel string) (job, bool) {
	m := tokenName.FindStringSubmatch(path.Base(rel))
	if m == nil {
		return job{}, false
	}
	orig := strings.TrimPrefix(path.Join(path.Dir(rel), m[2]), dirProcessing+"/")
	r, ok := parseRoute(orig)
	if !ok {
		return job{}, false
	}
	return job{path: rel, token: m[1], route: r}, true
}
