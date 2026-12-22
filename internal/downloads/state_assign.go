package downloads

import (
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// stateKey identifies the rows that share one display state: the torrent of one
// user (grpKey's rule, so a row without a hash stands alone). Archived rows are
// inactive and listed apart, so they never mix with the torrent's live rows.
type stateKey struct {
	userID, id int
	infoHash   string
	archived   bool
}

func stateKeyOf(d Download) stateKey {
	k := stateKey{userID: d.UserID, infoHash: strings.ToLower(d.InfoHash), archived: d.Archived()}
	if d.InfoHash == "" {
		k.id = d.ID
	}
	return k
}

// AssignDisplayStates sets DisplayState on every row of list, which must hold
// all the rows of each torrent it shows (a list filtered by status would get
// states computed from half a torrent). swarm is asked once per live torrent.
func AssignDisplayStates(list []Download, missing func(Download) bool, swarm func(infoHash string) streamer.SwarmState, now time.Time) {
	inputs := make(map[stateKey]*StateInput)
	for i := range list {
		k := stateKeyOf(list[i])
		in := inputs[k]
		if in == nil {
			in = &StateInput{Now: now}
			if !k.archived && k.infoHash != "" {
				in.Swarm = swarm(k.infoHash)
			}
			inputs[k] = in
		}
		in.addRow(list[i], missing)
	}
	states := make(map[stateKey]State, len(inputs))
	for k, in := range inputs {
		states[k] = DisplayState(*in)
	}
	for i := range list {
		list[i].DisplayState = states[stateKeyOf(list[i])]
	}
}

func (in *StateInput) addRow(d Download, missing func(Download) bool) {
	switch d.Status {
	case StatusFailed:
		in.Failed = true
	case StatusMoving:
		in.Moving = true
	case StatusDownloading:
		// Archiving stops the torrent but keeps the row's status.
		in.Downloading = in.Downloading || !d.Archived()
		in.Paused = in.Paused || d.Archived()
	case StatusQueued:
		in.Queued = in.Queued || !d.Archived()
		in.Paused = in.Paused || d.Archived()
	case StatusPaused:
		in.Paused = true
	case StatusCompleted:
		in.Completed = true
		in.MaySeed = in.MaySeed || (d.SeedStoppedAt == nil && !d.Archived())
		in.Missing = in.Missing || missing(d)
	}
}
