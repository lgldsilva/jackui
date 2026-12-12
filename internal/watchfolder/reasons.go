// Package watchfolder adds the .torrent/.magnet files dropped into a watched
// folder (issue #392): <root>/torrents/<alias>/[<modifiers|sub-folders>/]<file>.
// The first folder is an alias (configured: a local download base or a Drive
// destination); "_"-prefixed folders are modifiers (_paused), the other
// folders become a sub-folder at the destination. A stable file is claimed
// by an atomic rename into _processing/, recorded in a ledger (dedup by
// infohash + destination), added as a WHOLE torrent, then moved to
// _done/<date>/ or _failed/ (with <name>.error.txt).
//
// Extension point (Phase 3, not implemented): when an item has no explicit
// sub-folder, a category function may pick one (e.g. the title classifier).
// It would plug in where Route.Subdir is read in Worker.addLocal/addDrive.
package watchfolder

// Reason is a fixed failure/outcome code: the only thing written to the
// ledger, the .error.txt sidecar and notifications (never an error's text,
// which could quote the document or a tracker URL).
type Reason string

const (
	ReasonTooLarge            Reason = "too_large"
	ReasonInvalidTorrent      Reason = "invalid_torrent"
	ReasonInvalidMagnet       Reason = "invalid_magnet"
	ReasonBadFileName         Reason = "bad_file_name"
	ReasonUnreadable          Reason = "unreadable"
	ReasonBadFolderName       Reason = "bad_folder_name"
	ReasonUnknownAlias        Reason = "unknown_alias"
	ReasonModifierUnsupported Reason = "modifier_unsupported"
	ReasonDestinationInvalid  Reason = "destination_invalid"
	ReasonDriveDisabled       Reason = "drive_disabled"
	ReasonDriveNotAllowed     Reason = "drive_not_allowed"
	ReasonDrivePrivateRemote  Reason = "drive_private_remote"
	ReasonDriveMetainfoLarge  Reason = "drive_metainfo_too_large"
	ReasonDriveUnavailable    Reason = "drive_unavailable"
	ReasonDriveUnknownNode    Reason = "drive_unknown_node"
	ReasonDriveOtherNode      Reason = "drive_other_node"
	ReasonDriveTooManyFiles   Reason = "drive_too_many_files"
	ReasonDriveNothing        Reason = "drive_nothing_to_publish"
	ReasonDriveRefused        Reason = "drive_refused"
	ReasonDriveGaveUp         Reason = "drive_gave_up"
	ReasonDiscarded           Reason = "discarded"
)

var allReasons = []Reason{ReasonTooLarge, ReasonInvalidTorrent, ReasonInvalidMagnet, ReasonBadFileName, ReasonUnreadable,
	ReasonBadFolderName, ReasonUnknownAlias, ReasonModifierUnsupported, ReasonDestinationInvalid,
	ReasonDriveDisabled, ReasonDriveNotAllowed, ReasonDrivePrivateRemote, ReasonDriveMetainfoLarge,
	ReasonDriveUnavailable, ReasonDriveUnknownNode, ReasonDriveOtherNode, ReasonDriveTooManyFiles,
	ReasonDriveNothing, ReasonDriveRefused, ReasonDriveGaveUp, ReasonDiscarded}

var reasonMessages = map[Reason]string{
	ReasonTooLarge:            "The .torrent file is larger than the 64 MiB limit.",
	ReasonInvalidTorrent:      "The file is not a valid .torrent.",
	ReasonInvalidMagnet:       "The .magnet file must hold exactly one magnet link with a BitTorrent v1 infohash.",
	ReasonBadFileName:         "The file name is too long (over 200 bytes) or has invalid characters.",
	ReasonUnreadable:          "The server is not allowed to read the file (check its permissions).",
	ReasonBadFolderName:       "A folder name is invalid (ASCII letters, digits, spaces and common punctuation only, at most 128 bytes, at most 8 levels).",
	ReasonUnknownAlias:        "The first folder is not a configured destination.",
	ReasonModifierUnsupported: "Unknown _ folder (modifier): use _paused, _review or _seed.",
	ReasonDestinationInvalid:  "The configured local destination is not available to the owner.",
	ReasonDriveDisabled:       "Drive publication is not enabled on this server.",
	ReasonDriveNotAllowed:     "The owner is not allowed to publish to this Drive destination.",
	ReasonDrivePrivateRemote:  "Private torrents are not sent to another node or published from this node.",
	ReasonDriveMetainfoLarge:  "The .torrent is larger than the 8 MiB Drive publication limit.",
	ReasonDriveUnavailable:    "The torrent's metadata could not be fetched.",
	ReasonDriveUnknownNode:    "The configured Drive node is not available.",
	ReasonDriveOtherNode:      "This torrent is already being published to that destination from another node.",
	ReasonDriveTooManyFiles:   "The torrent has more files than Drive publication accepts (65,536).",
	ReasonDriveNothing:        "The torrent has no non-empty file to publish.",
	ReasonDriveRefused:        "Drive publication refused this torrent.",
	ReasonDriveGaveUp:         "Drive publication kept failing; gave up after repeated attempts.",
	ReasonDiscarded:           "Discarded from Downloads before it started.",
}

// Message is the fixed English sentence for the reason.
func (r Reason) Message() string {
	if m, ok := reasonMessages[r]; ok {
		return m
	}
	return "The item could not be added."
}

// itemError is a failure of the item itself: it goes to _failed/ and is
// not retried. Any other error is infrastructure and leaves the file in
// _processing/ for the next scan.
type itemError struct{ reason Reason }

func (e itemError) Error() string { return "watchfolder: " + string(e.reason) }

func fail(r Reason) error { return itemError{reason: r} }
