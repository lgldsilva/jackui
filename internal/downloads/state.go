package downloads

import (
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// State is the one display state of a torrent in the transfers list. It is
// derived on every read and never stored; Download.Status stays the queue's own
// lifecycle.
type State string

// States, highest priority first.
const (
	StateError              State = "error"
	StateMissingFiles       State = "missingFiles"
	StateChecking           State = "checking"
	StateMoving             State = "moving"
	StateFetchingMetadata   State = "fetchingMetadata"
	StateStopped            State = "stopped"
	StateQueued             State = "queued"
	StateForced             State = "forced" // reserved: force start does not exist yet, never returned
	StateDownloading        State = "downloading"
	StateStalledDownloading State = "stalledDownloading"
	StateSeeding            State = "seeding"
	StateStalledUploading   State = "stalledUploading"
	StateCompleted          State = "completed"
)

// StalledAfter is how long an active torrent must move no bytes in its
// direction (down while downloading, up while seeding) to count as stalled.
const StalledAfter = 60 * time.Second

// StateInput is everything DisplayState looks at. The row flags say "at least
// one row of the torrent is …": a single-file download sets exactly one of the
// status flags, a multi-file torrent may set several (see AssignDisplayStates).
type StateInput struct {
	Failed      bool
	Missing     bool // a completed row's file is gone from disk
	Moving      bool
	Downloading bool
	Queued      bool
	Paused      bool
	Completed   bool
	// MaySeed: some completed row was not stopped by its owner.
	MaySeed bool

	Swarm streamer.SwarmState
	Now   time.Time
}

// DisplayState computes a torrent's display state. Pure: the clock comes in
// through the input.
//
// A torrent is ONE unit, as for the scheduler: while any of its files
// downloads, or else waits in the queue, the paused or finished siblings do not
// make it stopped or completed. Only problems (error, missing files) and
// torrent-wide work (checking, moving) outrank that activity.
func DisplayState(in StateInput) State {
	switch {
	case in.Failed:
		return StateError
	case in.Missing:
		return StateMissingFiles
	case in.Swarm.Checking:
		return StateChecking
	case in.Moving:
		return StateMoving
	case in.Downloading:
		return downloadingState(in)
	case in.Queued:
		return StateQueued
	case in.Paused:
		return StateStopped
	case in.Completed:
		return completedState(in)
	default:
		return StateStopped // no known status: nothing runs for it
	}
}

func downloadingState(in StateInput) State {
	switch {
	case in.Swarm.FetchingMetadata:
		return StateFetchingMetadata
	case in.Swarm.SoftPaused:
		return StateStopped
	case stalled(in.Swarm.DownIdleSince, in.Now):
		return StateStalledDownloading
	default:
		return StateDownloading
	}
}

func completedState(in StateInput) State {
	switch {
	case !in.MaySeed:
		return StateCompleted
	case in.Swarm.SoftPaused:
		return StateStopped
	case !in.Swarm.Seeding:
		return StateCompleted
	case stalled(in.Swarm.UpIdleSince, in.Now):
		return StateStalledUploading
	default:
		return StateSeeding
	}
}

func stalled(idleSince, now time.Time) bool {
	return !idleSince.IsZero() && now.Sub(idleSince) >= StalledAfter
}
