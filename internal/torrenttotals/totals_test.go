package torrenttotals

import (
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func mine(hash string) Asked { return Asked{InfoHash: hash} }

func TestTotalsAddWhatIsNotWrittenYet(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Downloaded: 10, Uploaded: 1}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.loaded[hashB] = Loaded{Handle: &fakeHandle{}}
	b.step(0)
	b.step(time.Minute)
	since, old := b.clock.Add(-time.Hour), b.clock.Add(-30*time.Minute)
	b.store.stored = map[string]Totals{hashA: {Downloaded: 1000, ActiveSeconds: 600, CountedSince: since, SeenCompleteAt: &old}}

	b.clock = b.clock.Add(20 * time.Second)
	now := streamer.TransferCounters{Downloaded: 15, Uploaded: 1}
	const unknown = "cccccccccccccccccccccccccccccccccccccccc"
	got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {h, now}, mine(hashB): {}, mine(unknown): {}})
	if err != nil {
		t.Fatal(err)
	}
	a := got[mine(hashA)]
	if a.Downloaded != 1015 || a.Uploaded != 1 || a.ActiveSeconds != 660 {
		t.Errorf("totals = %+v, want stored + measured + moved since", a)
	}
	if !a.CountedSince.Equal(since) || !a.SeenCompleteAt.Equal(old) {
		t.Errorf("stored times must stay: %+v", a)
	}
	// The sampled activity (10 bytes a minute ago) is older than another
	// node's: the later one is the answer.
	newer := b.clock.Add(-time.Second)
	b.store.stored = map[string]Totals{hashA: {LastActivityAt: &newer}}
	again, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {}})
	if err != nil || !again[mine(hashA)].LastActivityAt.Equal(newer) {
		t.Errorf("last activity = %v (%v), want %v", again[mine(hashA)].LastActivityAt, err, newer)
	}
	b.store.stored = map[string]Totals{hashA: {CountedSince: b.clock}}
	again, _ = b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {}})
	if got := again[mine(hashA)].CountedSince; !got.Equal(time.Unix(1000, 0)) {
		t.Errorf("counted since %v, want the earlier beginning, this node's", got)
	}
	if a.LastActivityAt == nil || !a.LastActivityAt.Equal(b.clock) {
		t.Errorf("bytes moved since the sample: last activity = %v, want now", a.LastActivityAt)
	}
	if bt := got[mine(hashB)]; !bt.CountedSince.Equal(time.Unix(1000, 0)) || bt.LastActivityAt != nil {
		t.Errorf("not stored yet = %+v, want counted since first seen and no activity", bt)
	}
	if _, ok := got[mine(unknown)]; ok {
		t.Error("a torrent never measured must be absent, not zero")
	}
}

// A handle the recorder has not sampled yet has no baseline: its counters are
// left out rather than compared with another opening's.
func TestTotalsIgnoreAnUnsampledHandle(t *testing.T) {
	b := newBench()
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Downloaded: 10}}}
	b.step(0)
	got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {&fakeHandle{}, streamer.TransferCounters{Downloaded: 500}}})
	if err != nil || got[mine(hashA)].Downloaded != 10 {
		t.Errorf("downloaded = %d (%v), want 10", got[mine(hashA)].Downloaded, err)
	}
}

func TestTotalsReportAFailedRead(t *testing.T) {
	b := newBench()
	b.store.err = errors.New("down")
	if _, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {}}); err == nil {
		t.Error("want the error")
	}
}

// Somebody else's use of the torrent is not told to who added it later, but who
// added it first sees their own from the first minute on.
func TestTotalsHideWhatBeganBeforeTheUsersRow(t *testing.T) {
	s, db := newStore(t)
	exec(t, db, `INSERT INTO users (id, username, password_hash, role) OVERRIDING SYSTEM VALUE VALUES (71, 'second', 'x', 'user')`)
	addRow(t, db, hashA, 0, "completed")
	// Hours apart, as a slow answer of the database blurs what is only just later.
	exec(t, db, `UPDATE downloads SET created_at = now() - interval '2 hours'`)
	b := newBench()
	b.r.store = s
	b.r.now, b.r.lookedAt = time.Now, time.Now().Add(-time.Hour)
	h := &fakeHandle{streamer.TransferCounters{Uploaded: 10}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	exec(t, db, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status, created_at)
	 VALUES (71, $1, 0, '', 1, 'n', 'm', 'queued', now() - interval '30 minutes')`, hashA)
	second, stranger := Asked{71, hashA}, Asked{72, hashA}
	check := func(when string, uploaded int64, to Asked) {
		t.Helper()
		l := Live{h, h.c}
		got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): l, second: l, stranger: l})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[to].Uploaded != uploaded {
			t.Errorf("%s: got %+v, want %d uploaded for %+v only", when, got, uploaded, to)
		}
	}
	check("measured", 10, mine(hashA))
	b.flush(true)
	check("written", 10, mine(hashA))
	h.c.Uploaded = 12
	check("moved since", 12, mine(hashA))

	// The first user leaves: what was counted for them goes with them.
	exec(t, db, `DELETE FROM downloads WHERE user_id = 0`)
	if got, err := b.r.Totals(t.Context(), map[Asked]Live{second: {h, h.c}}); err != nil || len(got) != 0 {
		t.Errorf("before the next sample: %+v, %v; want nothing", got, err)
	}
	add(t, s, Delta{InfoHash: hashA, Uploaded: 5}) // another node, for the second user
	check("without what this node still remembers", 5, second)
	b.step(0)
	h.c.Uploaded = 15
	check("the second user's own", 8, second)
	b.flush(true)
	b.step(0)
	b.flush(true)
	check("and written", 8, second)
}

// Between two samples the looks at a torrent count too.
func TestTotalsIncludeWhatWasLookedAt(t *testing.T) {
	b := newBench()
	h := &fakeHandle{}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	h.c.Uploaded = 4
	reopened := &fakeHandle{streamer.TransferCounters{Uploaded: 6}}
	b.loaded[hashA] = Loaded{Handle: reopened}
	b.look(time.Second)
	got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {reopened, streamer.TransferCounters{Uploaded: 7}}})
	if err != nil || got[mine(hashA)].Uploaded != 11 {
		t.Errorf("uploaded = %d (%v), want 4 + 7", got[mine(hashA)].Uploaded, err)
	}
	b.step(time.Second)
	b.flush(true)
	if got := b.store.sum(hashA).Uploaded; got != 10 {
		t.Errorf("written = %d, want 4 + 6: asking must not change what is measured", got)
	}
}
