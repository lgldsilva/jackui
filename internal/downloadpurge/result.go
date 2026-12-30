package downloadpurge

import (
	"errors"
	"os"
	"syscall"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// Why files of a removed row were left in place.
var (
	errNotOwnCopy     = errors.New("archived, linked or seeded from a published copy")
	errNotPlaced      = errors.New("the download worker did not put data there")
	errNoMetainfo     = errors.New("no metainfo tells which files are the torrent's")
	errOutsideRoots   = errors.New("outside the download roots")
	errDrivePath      = errors.New("part of a published Drive copy")
	errThroughSymlink = errors.New("reached through a symlink")
	errOtherFile      = errors.New("not the torrent's file: the size differs")
	errPromoted       = errors.New("part of the shared library")
	errLive           = errors.New("the torrent is still active")
	errDataInUse      = errors.New("another download uses these files")
	errReplaced       = errors.New("the file was replaced meanwhile")
	errPublishing     = errors.New("a publication still reads this file")
	errMoving         = errors.New("a move not finished yet needs this file")
	errUnknownUse     = errors.New("cannot tell whether another download uses these files")
	errDiffers        = errors.New("not the torrent's file: the content differs")
	errUnverified     = errors.New("nothing proves that the file is the torrent's")
	errNotOurs        = errors.New("another file, with a name the torrent could have used")
	errUnresolved     = errors.New("which file the download is was never settled")
	errDriveUnknown   = errors.New("cannot tell where the published Drive copies are")
	errInterrupted    = errors.New("the server is going down")
	errFavorite       = errors.New("another user has the torrent among the favourites")
	errBusy           = errors.New("the torrent client did not hold still")
	errOffline        = errors.New("the mount does not answer or is empty")
	errHardLink       = errors.New("the file has other names on the disk")
	errCacheOnly      = errors.New("the copy that stays may be in the piece cache")
	errRemoving       = errors.New("downloads are being removed right now")
	errTooLong        = errors.New("whether something uses the file took too long to tell")
)

// ErrUnsettled: the disk stopped answering while RemoveCopy was deleting the file.
var ErrUnsettled = errors.New("the disk does not tell whether the file was deleted")

// Reason is a stable code for why files stayed; it carries no path.
type Reason string

const (
	ReasonArchived   Reason = "archived"
	ReasonLinked     Reason = "linked"
	ReasonDriveCopy  Reason = "drive_copy"
	ReasonNotPlaced  Reason = "not_placed"
	ReasonNoMetainfo Reason = "no_metainfo"
	ReasonOutside    Reason = "outside_roots"
	ReasonSymlink    Reason = "symlink"
	ReasonOtherFile  Reason = "other_file"
	ReasonPromoted   Reason = "promoted"
	ReasonActive     Reason = "active"
	ReasonInUse      Reason = "in_use"
	ReasonPublishing Reason = "publishing"
	ReasonMoving     Reason = "moving"
	ReasonUnknownUse Reason = "unknown_use"
	ReasonOffline    Reason = "offline"
	ReasonReadOnly   Reason = "read_only"
	ReasonDiffers    Reason = "content_differs"
	ReasonUnverified Reason = "unverified"
	ReasonUnresolved Reason = "unresolved"
	ReasonDriveBlind Reason = "drive_unknown"
	ReasonStopped    Reason = "interrupted"
	ReasonFavorite   Reason = "favorite"
	ReasonHardLink   Reason = "hard_link"  // this and the next two: only RemoveCopy
	ReasonCacheOnly  Reason = "cache_only" // the copy that stays
	ReasonRemoving   Reason = "removing"
	ReasonUnsettled  Reason = "unsettled" // only RemoveCopy: it may be gone
	ReasonFailed     Reason = "failed"    // the disk or the database refused; the log says how
)

var reasons = []struct {
	err  error
	code Reason
}{
	{errNotPlaced, ReasonNotPlaced}, {errNoMetainfo, ReasonNoMetainfo}, {errOutsideRoots, ReasonOutside},
	{errDiffers, ReasonDiffers}, {errUnverified, ReasonUnverified}, {errNotOurs, ReasonOtherFile}, {errUnresolved, ReasonUnresolved},
	{errDriveUnknown, ReasonDriveBlind}, {errInterrupted, ReasonStopped}, {errDrivePath, ReasonDriveCopy}, {errThroughSymlink, ReasonSymlink}, {errOtherFile, ReasonOtherFile},
	{errReplaced, ReasonOtherFile}, {errPromoted, ReasonPromoted}, {errLive, ReasonActive}, {errDataInUse, ReasonInUse},
	{errPublishing, ReasonPublishing}, {errMoving, ReasonMoving}, {errUnknownUse, ReasonUnknownUse}, {errTooLong, ReasonUnknownUse}, {ErrUnsettled, ReasonUnsettled},
	{errFavorite, ReasonFavorite}, {errBusy, ReasonActive}, {errOffline, ReasonOffline}, {boundedfs.ErrTimeout, ReasonOffline}, {syscall.ENOTCONN, ReasonOffline}, {syscall.ESTALE, ReasonOffline},
	{errHardLink, ReasonHardLink}, {errCacheOnly, ReasonCacheOnly}, {errRemoving, ReasonRemoving},
	{syscall.EROFS, ReasonReadOnly}, {os.ErrPermission, ReasonReadOnly},
}

func reasonOf(d downloads.Download, err error) Reason {
	if errors.Is(err, errNotOwnCopy) {
		switch {
		case d.KeepSeeding:
			return ReasonDriveCopy
		case d.Linked:
			return ReasonLinked
		}
		return ReasonArchived
	}
	for _, r := range reasons {
		if errors.Is(err, r.err) {
			return r.code
		}
	}
	return ReasonFailed
}

// Kept counts the files that stayed for one reason; zero means the row was
// refused as a whole, without counting its files.
type Kept struct {
	Reason Reason `json:"reason"`
	Files  int    `json:"files"`
}

// Result is what became of the files of one removed row.
type Result struct {
	Row     downloads.Download
	Deleted int
	Kept    []Kept
	Err     error // the first reason, in full: for the log only
}

func (r *Result) note(err error) {
	if r.Err == nil {
		r.Err = err
	}
}

func (r *Result) keep(files int, err error) {
	r.note(err)
	r.Kept = addKept(r.Kept, Kept{reasonOf(r.Row, err), files})
}

// addKept adds k to the entry of the same reason, or a new one.
func addKept(all []Kept, k Kept) []Kept {
	for i := range all {
		if all[i].Reason == k.Reason {
			all[i].Files += k.Files
			return all
		}
	}
	return append(all, k)
}
