package torrenttotals

import (
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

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
	got, err := b.r.Totals(t.Context(), map[string]Live{hashA: {h, now}, hashB: {}, unknown: {}})
	if err != nil {
		t.Fatal(err)
	}
	a := got[hashA]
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
	again, err := b.r.Totals(t.Context(), map[string]Live{hashA: {}})
	if err != nil || !again[hashA].LastActivityAt.Equal(newer) {
		t.Errorf("last activity = %v (%v), want %v", again[hashA].LastActivityAt, err, newer)
	}
	if a.LastActivityAt == nil || !a.LastActivityAt.Equal(b.clock) {
		t.Errorf("bytes moved since the sample: last activity = %v, want now", a.LastActivityAt)
	}
	if bt := got[hashB]; !bt.CountedSince.Equal(time.Unix(1000, 0)) || bt.LastActivityAt != nil {
		t.Errorf("not stored yet = %+v, want counted since first seen and no activity", bt)
	}
	if _, ok := got[unknown]; ok {
		t.Error("a torrent never measured must be absent, not zero")
	}
}

// A handle the recorder has not sampled yet has no baseline: its counters are
// left out rather than compared with another opening's.
func TestTotalsIgnoreAnUnsampledHandle(t *testing.T) {
	b := newBench()
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Downloaded: 10}}}
	b.step(0)
	got, err := b.r.Totals(t.Context(), map[string]Live{hashA: {&fakeHandle{}, streamer.TransferCounters{Downloaded: 500}}})
	if err != nil || got[hashA].Downloaded != 10 {
		t.Errorf("downloaded = %d (%v), want 10", got[hashA].Downloaded, err)
	}
}

func TestTotalsReportAFailedRead(t *testing.T) {
	b := newBench()
	b.store.err = errors.New("down")
	if _, err := b.r.Totals(t.Context(), map[string]Live{hashA: {}}); err == nil {
		t.Error("want the error")
	}
}
