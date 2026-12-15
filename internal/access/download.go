package access

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

// DownloadAllowed checks the current account and live mounts at execution
// time. A torrent may create arbitrary descendants after metadata arrives, so a
// download stays inside a private root, except in the *arr tree (arr), where the
// common-folder rules decide (download_common.go). What cannot be decided is
// refused: the worker tries again by itself.
func (s *Service) DownloadAllowed(ctx context.Context, uid int, base, subdir string, arr bool) bool {
	ok, _ := s.destination(ctx, destinationAsk{uid: uid, base: base, subdir: subdir, arr: arr})
	return ok
}

// DestinationAllowed is the same answer for a request still being served: an
// error means "could not tell", so the caller can say so instead of refusing.
func (s *Service) DestinationAllowed(ctx context.Context, uid int, base, subdir string) (bool, error) {
	return s.destination(ctx, destinationAsk{uid: uid, base: base, subdir: subdir})
}

type destinationAsk struct {
	uid          int
	base, subdir string
	arr          bool
}

func (s *Service) destination(ctx context.Context, a destinationAsk) (bool, error) {
	// The cached state: an inactive policy must not turn a database blip into
	// a refused download.
	st, err := s.State(ctx)
	if err != nil || !st.Active {
		return err == nil, err
	}
	sub, err := loadSubject(ctx, s.DB, a.uid)
	if err != nil {
		return false, err
	}
	perms := Effective(sub.subject, true)
	if !perms[Downloads] || !validFolderPath(a.subdir) || a.arr && !usesArr(perms) {
		return false, nil
	}
	if a.base == "" {
		return !a.arr && a.subdir == "", nil
	}
	var username string
	err = s.DB.QueryRowContext(ctx, `SELECT username FROM users WHERE id=$1`, a.uid).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // deleted since the subject was read
	}
	if err != nil {
		return false, err
	}
	if a.arr {
		return s.arrDestination(ctx, a, username)
	}
	return s.privateDestination(username, a.base, a.subdir), nil
}

func (s *Service) arrDestination(ctx context.Context, a destinationAsk, username string) (bool, error) {
	if !filepath.IsAbs(a.base) || filepath.Clean(a.base) != a.base {
		return false, nil
	}
	return s.commonDestination(ctx, commonWrite{uid: a.uid, username: username, target: filepath.Join(a.base, a.subdir)})
}

func (s *Service) privateDestination(username, base, subdir string) bool {
	if s.Browser == nil || !filepath.IsAbs(base) || filepath.Clean(base) != base || username == "" || !validFolderPath(username) || strings.Contains(username, "/") {
		return false
	}
	target := filepath.Join(base, subdir)
	for _, m := range s.Browser.MountsFor(username) {
		if m.UserSubpath && withinPersonalRoot(s.Browser, m.Name, username, target) {
			return true
		}
	}
	if s.DownloadDir == "" {
		return false
	}
	// The default root is private only while no configured mount exposes it:
	// a mount at, above or below it brings an audience and rules of its own.
	personal := filepath.Join(s.DownloadDir, username)
	for _, m := range s.Browser.Config() {
		if overlaps(personal, m.Path) {
			return false
		}
	}
	defaultRoot := local.NewBrowser([]config.ExternalMount{{Name: "default", Path: s.DownloadDir, UserSubpath: true}})
	return withinPersonalRoot(defaultRoot, "default", username, target)
}

func withinPersonalRoot(b *local.Browser, mount, user, target string) bool {
	root, err := b.JoinPathFor(mount, "", user)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	if rel == "." {
		rel = ""
	}
	return SafeLocalPath(b, user, mount, rel)
}

func pathWithin(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

// overlaps reports whether one path is the other or sits inside it, as
// written or once the links along the way are followed.
func overlaps(a, b string) bool {
	a, b = absPath(a), absPath(b) // a mount may be configured relative to the working directory
	if pathWithin(a, b) || pathWithin(b, a) {
		return true
	}
	a, b = realPath(a), realPath(b)
	return pathWithin(a, b) || pathWithin(b, a)
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// realPath follows the links of the part of p that exists; the rest is kept
// as written (a personal folder is often created by the first download).
func realPath(p string) string {
	rest := ""
	for cur := p; ; cur = filepath.Dir(cur) {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest)
		}
		if cur == filepath.Dir(cur) {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
	}
}
