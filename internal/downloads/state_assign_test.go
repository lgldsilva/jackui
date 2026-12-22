package downloads

import (
	"math/rand"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func notMissing(Download) bool { return false }

func idleSwarm(string) streamer.SwarmState { return streamer.SwarmState{} }

func rowsOf(statuses ...string) []Download {
	out := make([]Download, len(statuses))
	for i, st := range statuses {
		out[i] = Download{ID: i + 1, UserID: 1, InfoHash: "aa", FileIndex: i, Status: st}
	}
	return out
}

func TestAssignDisplayStates_AggregatesTheTorrent(t *testing.T) {
	cases := []struct {
		name     string
		statuses []string
		want     State
	}{
		{"one file", []string{StatusQueued}, StateQueued},
		{"one failed file marks the torrent", []string{StatusDownloading, StatusFailed, StatusCompleted}, StateError},
		{"moving beats downloading", []string{StatusDownloading, StatusMoving}, StateMoving},
		{"a running file beats queued, paused and done ones", []string{StatusPaused, StatusQueued, StatusCompleted, StatusDownloading}, StateDownloading},
		{"a queued file beats paused and done ones", []string{StatusPaused, StatusCompleted, StatusQueued}, StateQueued},
		{"a paused file: the torrent is not complete", []string{StatusCompleted, StatusPaused}, StateStopped},
		{"all done", []string{StatusCompleted, StatusCompleted}, StateCompleted},
		{"unknown status", []string{"whatever"}, StateStopped},
	}
	for _, c := range cases {
		list := rowsOf(c.statuses...)
		AssignDisplayStates(list, notMissing, idleSwarm, stateNow)
		for _, d := range list {
			if d.DisplayState != c.want {
				t.Errorf("%s: row %d = %q, want %q on every row", c.name, d.ID, d.DisplayState, c.want)
			}
		}
	}
}

// Whatever the rows, their order does not matter and all of them agree.
func TestAssignDisplayStates_OrderIndependent(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	all := []string{StatusQueued, StatusDownloading, StatusMoving, StatusCompleted, StatusFailed, StatusPaused}
	missing := func(d Download) bool { return d.ID == 3 }
	for range 500 {
		statuses := make([]string, 1+rng.Intn(6))
		for i := range statuses {
			statuses[i] = all[rng.Intn(len(all))]
		}
		list := rowsOf(statuses...)
		AssignDisplayStates(list, missing, idleSwarm, stateNow)
		want := list[0].DisplayState
		rng.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		AssignDisplayStates(list, missing, idleSwarm, stateNow)
		for _, d := range list {
			if d.DisplayState != want {
				t.Fatalf("%v: got %q after a shuffle, want %q", statuses, d.DisplayState, want)
			}
		}
	}
}

func TestAssignDisplayStates_KeepsTorrentsUsersAndArchiveApart(t *testing.T) {
	at := stateNow
	list := []Download{
		{ID: 1, UserID: 1, InfoHash: "aa", Status: StatusDownloading},
		{ID: 2, UserID: 1, InfoHash: "aa", Status: StatusDownloading, ArchivedAt: &at},
		{ID: 3, UserID: 1, InfoHash: "aa", Status: StatusFailed, ArchivedAt: nil, FileIndex: 9},
		{ID: 4, UserID: 2, InfoHash: "aa", Status: StatusQueued},
		{ID: 5, UserID: 1, InfoHash: "bb", Status: StatusCompleted},
		{ID: 6, UserID: 1, Status: StatusQueued},
		{ID: 7, UserID: 1, Status: StatusPaused},
		{ID: 8, UserID: 1, InfoHash: "cc", Status: StatusQueued, ArchivedAt: &at},
		{ID: 9, UserID: 1, InfoHash: "dd", Status: StatusCompleted, ArchivedAt: &at},
	}
	seeding := func(string) streamer.SwarmState { return streamer.SwarmState{Seeding: true} }
	AssignDisplayStates(list, notMissing, seeding, stateNow)
	want := []State{StateError, StateStopped, StateError, StateQueued, StateSeeding, StateQueued, StateStopped, StateStopped, StateCompleted}
	for i, w := range want {
		if list[i].DisplayState != w {
			t.Errorf("row %d = %q, want %q", list[i].ID, list[i].DisplayState, w)
		}
	}
}

func TestAssignDisplayStates_SeedStoppedRow(t *testing.T) {
	at := stateNow
	seeding := func(string) streamer.SwarmState { return streamer.SwarmState{Seeding: true} }
	list := rowsOf(StatusCompleted, StatusCompleted)
	list[0].SeedStoppedAt, list[1].SeedStoppedAt = &at, &at
	AssignDisplayStates(list, notMissing, seeding, stateNow)
	if list[0].DisplayState != StateCompleted {
		t.Fatalf("every file stopped: %q", list[0].DisplayState)
	}
	list[1].SeedStoppedAt = nil
	AssignDisplayStates(list, notMissing, seeding, stateNow)
	if list[0].DisplayState != StateSeeding {
		t.Fatalf("one file still seeds: %q", list[0].DisplayState)
	}
}

// The list must stay O(unique torrents): one swarm lookup for a 778-file pack.
func TestAssignDisplayStates_OneSwarmLookupPerTorrent(t *testing.T) {
	list := make([]Download, 0, 780)
	for i := range 778 {
		list = append(list, Download{ID: i + 1, UserID: 1, InfoHash: "aa", FileIndex: i, Status: StatusDownloading})
	}
	list = append(list, Download{ID: 900, UserID: 1, InfoHash: "bb", Status: StatusQueued}, Download{ID: 901, UserID: 1, Status: StatusQueued})
	calls := 0
	AssignDisplayStates(list, notMissing, func(string) streamer.SwarmState {
		calls++
		return streamer.SwarmState{DownIdleSince: stateNow.Add(-time.Hour)}
	}, stateNow)
	if calls != 2 {
		t.Fatalf("%d swarm lookups for 2 torrents", calls)
	}
	if list[777].DisplayState != StateStalledDownloading {
		t.Fatalf("last file = %q", list[777].DisplayState)
	}
}
