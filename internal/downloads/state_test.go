package downloads

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

var stateNow = time.Unix(1_800_000_000, 0)

func TestDisplayState_Table(t *testing.T) {
	recent, old := stateNow.Add(-59*time.Second), stateNow.Add(-StalledAfter)
	cases := []struct {
		name string
		in   StateInput
		want State
	}{
		{"nothing known", StateInput{}, StateStopped},
		{"failed", StateInput{Failed: true}, StateError},
		{"file gone", StateInput{Completed: true, Missing: true}, StateMissingFiles},
		{"recheck of a finished file", StateInput{Completed: true, Swarm: streamer.SwarmState{Checking: true}}, StateChecking},
		{"moving", StateInput{Moving: true}, StateMoving},
		{"metadata", StateInput{Downloading: true, Swarm: streamer.SwarmState{FetchingMetadata: true}}, StateFetchingMetadata},
		{"metadata wanted by somebody else", StateInput{Paused: true, Swarm: streamer.SwarmState{FetchingMetadata: true}}, StateStopped},
		{"downloading, not loaded yet", StateInput{Downloading: true}, StateDownloading},
		{"downloading, soft-paused", StateInput{Downloading: true, Swarm: streamer.SwarmState{SoftPaused: true}}, StateStopped},
		{"downloading, idle 59 s", StateInput{Downloading: true, Swarm: streamer.SwarmState{DownIdleSince: recent}}, StateDownloading},
		{"downloading, idle 60 s", StateInput{Downloading: true, Swarm: streamer.SwarmState{DownIdleSince: old}}, StateStalledDownloading},
		{"downloading, only the upload is idle", StateInput{Downloading: true, Swarm: streamer.SwarmState{UpIdleSince: old}}, StateDownloading},
		{"queued", StateInput{Queued: true}, StateQueued},
		{"paused", StateInput{Paused: true}, StateStopped},
		{"completed, not loaded", StateInput{Completed: true, MaySeed: true}, StateCompleted},
		{"seeding", StateInput{Completed: true, MaySeed: true, Swarm: streamer.SwarmState{Seeding: true, UpIdleSince: recent}}, StateSeeding},
		{"seeding, idle 60 s", StateInput{Completed: true, MaySeed: true, Swarm: streamer.SwarmState{Seeding: true, UpIdleSince: old}}, StateStalledUploading},
		{"seeding, only the download is idle", StateInput{Completed: true, MaySeed: true, Swarm: streamer.SwarmState{Seeding: true, DownIdleSince: old}}, StateSeeding},
		{"seed soft-paused", StateInput{Completed: true, MaySeed: true, Swarm: streamer.SwarmState{Seeding: true, SoftPaused: true}}, StateStopped},
		{"seed stopped by the owner, torrent live for another user", StateInput{Completed: true, Swarm: streamer.SwarmState{Seeding: true}}, StateCompleted},
	}
	for _, c := range cases {
		c.in.Now = stateNow
		if got := DisplayState(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// stateRules is an independent statement of the spec: every state in priority
// order with the condition that makes it true.
var stateRules = []struct {
	state State
	holds func(StateInput) bool
}{
	{StateError, func(i StateInput) bool { return i.Failed }},
	{StateMissingFiles, func(i StateInput) bool { return i.Missing }},
	{StateChecking, func(i StateInput) bool { return i.Swarm.Checking }},
	{StateMoving, func(i StateInput) bool { return i.Moving }},
	{StateFetchingMetadata, func(i StateInput) bool { return i.Downloading && i.Swarm.FetchingMetadata }},
	{StateStopped, func(i StateInput) bool {
		running := i.Downloading || (!i.Queued && !i.Paused && i.Completed && i.MaySeed)
		return (running && i.Swarm.SoftPaused) || (!i.Downloading && !i.Queued && (i.Paused || !i.Completed))
	}},
	{StateQueued, func(i StateInput) bool { return i.Queued && !i.Downloading }},
	{StateForced, func(StateInput) bool { return false }},
	{StateDownloading, func(i StateInput) bool { return i.Downloading && !idle60(i.Swarm.DownIdleSince) }},
	{StateStalledDownloading, func(i StateInput) bool { return i.Downloading }},
	{StateSeeding, func(i StateInput) bool { return i.MaySeed && i.Swarm.Seeding && !idle60(i.Swarm.UpIdleSince) }},
	{StateStalledUploading, func(i StateInput) bool { return i.MaySeed && i.Swarm.Seeding }},
	{StateCompleted, func(i StateInput) bool { return i.Completed }},
}

func idle60(since time.Time) bool { return !since.IsZero() && stateNow.Sub(since) >= time.Minute }

// Property over EVERY combination of flags and idle ages (not a sample): the
// result is the first rule that holds, so it is always one known state and no
// higher-priority one is ever skipped.
func TestDisplayState_EveryInputFollowsThePriority(t *testing.T) {
	ages := []time.Time{{}, stateNow, stateNow.Add(-59 * time.Second), stateNow.Add(-time.Minute), stateNow.Add(time.Hour)}
	const flags = 12
	for bits := range 1 << flags {
		b := func(n int) bool { return bits&(1<<n) != 0 }
		in := StateInput{
			Failed: b(0), Missing: b(1), Moving: b(2), Downloading: b(3), Queued: b(4), Paused: b(5),
			Completed: b(6), MaySeed: b(7), Now: stateNow,
			Swarm: streamer.SwarmState{FetchingMetadata: b(8), Checking: b(9), SoftPaused: b(10), Seeding: b(11)},
		}
		for _, down := range ages {
			for _, up := range ages {
				in.Swarm.DownIdleSince, in.Swarm.UpIdleSince = down, up
				if got, want := DisplayState(in), firstRule(in); got != want {
					t.Fatalf("%+v: got %q, want %q", in, got, want)
				}
			}
		}
	}
}

func firstRule(in StateInput) State {
	for _, r := range stateRules {
		if r.holds(in) {
			return r.state
		}
	}
	return "no rule"
}
