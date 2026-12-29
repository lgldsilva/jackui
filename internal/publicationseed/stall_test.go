package publicationseed

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

type sentAlert struct {
	user             int
	title, body, url string
	at               time.Time
}

type fakeFeed struct {
	sent            []sentAlert
	now             *time.Time
	readErr, putErr error
	pushErr         error // after the feed row is written
}

func (f *fakeFeed) NotifiedSince(_ context.Context, user int, prefix string, since time.Time) ([]string, error) {
	var out []string
	for _, s := range f.sent {
		if s.user == user && strings.HasPrefix(s.title, prefix) && s.at.After(since) {
			out = append(out, s.title+"\n"+s.body)
		}
	}
	return out, f.readErr
}

func (f *fakeFeed) NotifyUserAt(_ context.Context, user int, title, body, url string) error {
	if f.putErr != nil {
		return f.putErr
	}
	f.sent = append(f.sent, sentAlert{user, title, body, url, *f.now})
	return f.pushErr
}

type stallRig struct {
	watch   *StallWatch
	feed    *fakeFeed
	list    []Stalled
	listErr error
	now     time.Time
	matches bool
}

func newStallRig() *stallRig {
	r := &stallRig{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC), matches: true,
		list: []Stalled{{OwnerID: 7, InfoHash: testHash, AccountID: "a", LogicalID: "l", Name: "Pack [abababab]", Reason: errPackIncomplete.Error()}}}
	r.feed = &fakeFeed{now: &r.now}
	r.watch = r.newWatch()
	return r
}

func (r *stallRig) newWatch() *StallWatch {
	return &StallWatch{List: func(context.Context) ([]Stalled, error) { return r.list, r.listErr }, Notify: r.feed}
}

// run ticks once a minute for d.
func (r *stallRig) run(d time.Duration) {
	for end := r.now.Add(d); r.now.Before(end); r.now = r.now.Add(time.Minute) {
		r.watch.check(context.Background(), r.now, func(metainfo.Hash) bool { return r.matches })
	}
}

func TestStallWatchTellsAfterThreeHoursOnceADay(t *testing.T) {
	r := newStallRig()
	r.run(3 * time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatalf("told before 3 h: %+v", r.feed.sent)
	}
	r.run(11 * time.Minute)
	if len(r.feed.sent) != 1 {
		t.Fatalf("sent = %+v, want one alert", r.feed.sent)
	}
	got := r.feed.sent[0]
	if got.user != 7 || got.title != "Not seeding: Pack [abababab]" || got.url != "/downloads" ||
		!strings.Contains(got.body, errPackIncomplete.Error()) || !strings.Contains(got.body, "3 h") {
		t.Fatalf("alert = %+v", got)
	}
	// Another reason is the same stall.
	r.list[0].Reason = errMountUnavailable.Error()
	r.run(23 * time.Hour)
	if len(r.feed.sent) != 1 {
		t.Fatalf("repeated within a day: %+v", r.feed.sent)
	}
	r.run(2 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatalf("sent = %d, want a daily reminder", len(r.feed.sent))
	}
	// A restarted server counts again but does not repeat the alert.
	r.watch = r.newWatch()
	r.run(5 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatal("a restart repeated the alert")
	}
}

func TestStallWatchStartsOverAfterRecovery(t *testing.T) {
	r := newStallRig()
	stalled := r.list
	r.run(2 * time.Hour)
	r.list = nil
	r.run(20 * time.Minute)
	r.list = stalled
	r.run(2 * time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatalf("told without 3 h in a row: %+v", r.feed.sent)
	}
	// A list that cannot be read is not a recovery.
	r.listErr = errors.New("db down")
	r.run(30 * time.Minute)
	r.listErr = nil
	r.run(41 * time.Minute)
	if len(r.feed.sent) != 1 {
		t.Fatalf("sent = %+v, want one", r.feed.sent)
	}
}

func TestStallWatchOnlyTrackersWithASeedingRule(t *testing.T) {
	r := newStallRig()
	r.matches = false
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatal("told about a tracker without a rule")
	}
	// No metadata on this node: the owner's magnet still names the tracker.
	r.list[0].Domains = []string{"tracker.example"}
	r.watch.HostsMatch = func(h []string) bool { return slices.Contains(h, "tracker.example") }
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 1 {
		t.Fatalf("sent = %+v, want one", r.feed.sent)
	}
	r = newStallRig()
	r.list[0].InfoHash = "not a hash"
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatal("told about an unreadable hash")
	}
}

func TestStallWatchRetriesAFailedAlert(t *testing.T) {
	r := newStallRig()
	r.feed.putErr = errors.New("feed down")
	r.run(4 * time.Hour)
	r.feed.putErr, r.feed.readErr = nil, errors.New("feed unreadable")
	r.run(time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatal("sent without knowing whether it was sent before")
	}
	r.feed.readErr = nil
	r.run(11 * time.Minute)
	if len(r.feed.sent) != 1 {
		t.Fatalf("sent = %+v, want one", r.feed.sent)
	}
}

func TestStalledLabelNamesTheTorrentOnce(t *testing.T) {
	s := Stalled{InfoHash: testHash, Name: "movie.mkv"}
	if got := s.label(); got != "movie.mkv [abababab]" {
		t.Fatalf("label = %q", got)
	}
}

// The reconciler feeds the watch at the end of its tick.
func TestTickChecksStalledSeeds(t *testing.T) {
	r, _, _, sd := newFakes()
	sd.tracker = true
	rig := newStallRig()
	r.Stall = rig.watch
	r.now = func() time.Time { return rig.now }
	r.Tick(context.Background())
	rig.now = rig.now.Add(3 * time.Hour)
	r.Tick(context.Background())
	if len(rig.feed.sent) != 1 {
		t.Fatalf("sent = %+v, want one", rig.feed.sent)
	}
}

func (r *stallRig) add(n int) {
	for i := range n {
		h := strings.Repeat(string(rune('a'+i%6))+string(rune('0'+i%10)), 20)
		r.list = append(r.list, Stalled{OwnerID: 7, InfoHash: h, AccountID: "a", LogicalID: "l", Name: "T" + h[:2], Reason: errMountUnavailable.Error()})
	}
}

// A mount that goes away stops every torrent: one alert, not one each.
func TestStallWatchSendsOneSummary(t *testing.T) {
	r := newStallRig()
	r.add(7)
	r.list = append(r.list, Stalled{OwnerID: 8, InfoHash: testHash, Name: "Other", Reason: "x"})
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatalf("sent = %+v, want one per owner", r.feed.sent)
	}
	i := slices.IndexFunc(r.feed.sent, func(s sentAlert) bool { return s.user == 7 })
	if got := r.feed.sent[i]; got.title != summaryTitle || !strings.Contains(got.body, "8 torrents") || !strings.Contains(got.body, "… and 3 more") {
		t.Fatalf("summary = %+v", got)
	}
	// Two that stall later the same day are news, in a summary of their own.
	r.list = append(r.list, Stalled{OwnerID: 7, InfoHash: strings.Repeat("0a", 20), Name: "N1", Reason: "x"},
		Stalled{OwnerID: 7, InfoHash: strings.Repeat("0b", 20), Name: "N2", Reason: "x"})
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 3 || !strings.Contains(r.feed.sent[2].body, "2 torrents") {
		t.Fatalf("sent = %+v, want the two new ones", r.feed.sent)
	}
	// A restart repeats nothing.
	r.watch = r.newWatch()
	r.run(5 * time.Hour)
	if len(r.feed.sent) != 3 {
		t.Fatalf("a restart repeated a summary: %+v", r.feed.sent[3:])
	}
}

// The feed is trimmed and may be empty again: memory still spaces the alerts.
func TestStallWatchDoesNotRelyOnTheFeedAlone(t *testing.T) {
	r := newStallRig()
	r.run(4 * time.Hour)
	r.feed.sent = nil
	r.run(20 * time.Hour)
	if len(r.feed.sent) != 0 {
		t.Fatal("a trimmed feed repeated the alert")
	}
}

// A restart starts every clock at once: what was told one by one comes due as
// a summary, and the other way around.
func TestStallWatchRemembersEachTorrentAcrossARestart(t *testing.T) {
	torrent := func(b string) Stalled {
		return Stalled{OwnerID: 7, InfoHash: strings.Repeat(b, 20), AccountID: "a", LogicalID: "l", Name: "T" + b, Reason: "x"}
	}
	r := newStallRig()
	r.list = []Stalled{torrent("a1")}
	r.run(time.Hour)
	r.list = append(r.list, torrent("b2"))
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatalf("sent = %+v, want one for each", r.feed.sent)
	}
	r.watch = r.newWatch()
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatalf("a restart repeated them as a summary: %+v", r.feed.sent[2:])
	}
	// A third one is not hidden by what the others were told.
	r = newStallRig()
	r.list = []Stalled{torrent("a1"), torrent("b2")}
	r.run(4 * time.Hour)
	r.list = append(r.list, torrent("c3"))
	r.watch = r.newWatch()
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 2 || !strings.Contains(r.feed.sent[1].title, "Tc3 [c3c3c3c3]") {
		t.Fatalf("sent = %+v, want the third torrent alone", r.feed.sent)
	}
	// Only one of a told summary is still stopped.
	r.list = r.list[:1]
	r.watch = r.newWatch()
	r.run(4 * time.Hour)
	if len(r.feed.sent) != 2 {
		t.Fatalf("repeated one of a summary: %+v", r.feed.sent[2:])
	}
}

// The feed row is written before the push, which may still fail.
func TestStallWatchFeedRowCountsWhenThePushFails(t *testing.T) {
	r := newStallRig()
	r.add(2)
	r.feed.pushErr = errors.New("push down")
	r.run(5 * time.Hour)
	if len(r.feed.sent) != 1 {
		t.Fatalf("sent %d times", len(r.feed.sent))
	}
}

func TestStallDeliveryErrors(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)
	r := newStallRig()
	w := r.watch
	w.Commit = func(context.Context, []Stalled, int) ([]Stalled, error) { return nil, errors.New("commit failed") }
	w.tell(t.Context(), r.now, 7, r.list)
	if !strings.Contains(out.String(), "commit failed") || w.toldLately(r.now, r.list[0]) {
		t.Errorf("commit failure: %s", out.String())
	}
	out.Reset()
	w.Commit = func(context.Context, []Stalled, int) ([]Stalled, error) { return r.list, nil }
	w.Push = func(context.Context, int, string, string, string, string) error {
		return errors.New("subscriptions unavailable")
	}
	w.tell(t.Context(), r.now, 7, r.list)
	if !strings.Contains(out.String(), "subscriptions unavailable") || !w.toldLately(r.now, r.list[0]) {
		t.Errorf("committed push failure: %s", out.String())
	}
}

func TestStallRetryCommittedPushOnly(t *testing.T) {
	r := newStallRig()
	var commits, pushes int
	r.watch.Commit = func(context.Context, []Stalled, int) ([]Stalled, error) {
		commits++
		return r.list, nil
	}
	r.watch.Push = func(context.Context, int, string, string, string, string) error {
		pushes++
		if pushes == 1 {
			return errors.New("subscriptions unavailable")
		}
		return nil
	}
	r.watch.tell(t.Context(), r.now, 7, r.list)
	if commits != 1 || pushes != 2 {
		t.Fatalf("commits=%d pushes=%d, want one feed write and a retried lookup", commits, pushes)
	}
}
