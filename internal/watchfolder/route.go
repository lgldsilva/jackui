package watchfolder

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	modifierPaused   = "_paused"
	modifierReview   = "_review"
	modifierSeed     = "_seed"
	maxFolderBytes   = 128
	maxSubFolders    = 8
	maxFileNameBytes = 200
)

// Route is where a dropped file sits under torrents/: its alias, the
// sub-folders (destination sub-folder) and modifiers in between, and its
// name. Reason is set when the location itself makes the item fail.
type Route struct {
	Alias   string
	Folders []string // every folder after the alias, in order (modifiers included)
	// Modifiers (they combine): Paused adds it paused, Review holds it
	// until the owner confirms (local: paused; Drive: held), Seed keeps
	// it seeding (local: once completed; Drive: from Drive once published).
	Paused, Review, Seed bool
	Name                 string
	Reason               Reason
}

// parseRoute splits rel ("<alias>/.../<name>"); ok is false for a file
// that sits directly in torrents/ (not under any alias).
func parseRoute(rel string) (Route, bool) {
	parts := strings.Split(rel, "/")
	if len(parts) < 2 {
		return Route{}, false
	}
	r := Route{Alias: parts[0], Folders: parts[1 : len(parts)-1], Name: parts[len(parts)-1]}
	if !validFileName(r.Name) {
		r.Reason = ReasonBadFileName
		return r, true
	}
	if len(r.Folders) > maxSubFolders {
		r.Reason = ReasonBadFolderName
		return r, true
	}
	for _, f := range r.Folders {
		if reason := r.folder(f); reason != "" {
			r.Reason = reason
			return r, true
		}
	}
	return r, true
}

func (r *Route) folder(f string) Reason {
	if strings.HasPrefix(f, "_") {
		switch f {
		case modifierPaused:
			r.Paused = true
		case modifierReview:
			r.Review = true
		case modifierSeed:
			r.Seed = true
		default:
			return ReasonModifierUnsupported
		}
		return ""
	}
	if !validFolderName(f) {
		return ReasonBadFolderName
	}
	return ""
}

// held reports whether a Drive drop waits for its owner to start it.
func (r Route) held() bool { return r.Paused || r.Review }

// hold is the ledger's reason for holding it (review wins over paused).
func (r Route) hold() string {
	if r.Review {
		return HoldReview
	}
	return HoldPaused
}

// Subdir is the destination sub-folder: the non-modifier folders, joined.
func (r Route) Subdir() string {
	var out []string
	for _, f := range r.Folders {
		if !strings.HasPrefix(f, "_") {
			out = append(out, f)
		}
	}
	return strings.Join(out, "/")
}

// Modifiers lists the modifier folders, comma-joined (ledger display).
func (r Route) Modifiers() string {
	var out []string
	for _, f := range r.Folders {
		if strings.HasPrefix(f, "_") {
			out = append(out, f)
		}
	}
	return strings.Join(out, ",")
}

// Dir is the route's folder path relative to torrents/.
func (r Route) Dir() string { return path.Join(append([]string{r.Alias}, r.Folders...)...) }

// validFolderName: printable ASCII except the characters Windows/Samba and
// Drive paths cannot carry, no "."/".." and no surrounding spaces.
func validFolderName(f string) bool {
	if f == "" || f == "." || f == ".." || len(f) > maxFolderBytes || strings.TrimSpace(f) != f {
		return false
	}
	for i := 0; i < len(f); i++ {
		c := f[i]
		if c < 0x20 || c > 0x7e || strings.IndexByte(`/\:*?"<>|`, c) >= 0 {
			return false
		}
	}
	return true
}

// validFileName: dropped file names may be any valid UTF-8 (web downloads
// carry accents), without control characters, within maxFileNameBytes so
// the claim prefix and the sidecar suffix still fit NAME_MAX.
func validFileName(n string) bool {
	if n == "" || len(n) > maxFileNameBytes || !utf8.ValidString(n) {
		return false
	}
	return strings.IndexFunc(n, unicode.IsControl) < 0
}

// candidateName reports whether a file name is one the scanner picks up:
// .torrent or .magnet (any case), not hidden and not a temp/partial file.
func candidateName(n string) bool {
	if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "~") || strings.HasSuffix(n, "~") {
		return false
	}
	ext := strings.ToLower(path.Ext(n))
	return (ext == ".torrent" || ext == ".magnet") && len(n) > len(ext)
}
