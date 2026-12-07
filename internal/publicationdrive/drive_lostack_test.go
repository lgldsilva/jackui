package publicationdrive

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A lost acknowledgement: Drive completed this operation's upload, but the
// revision it created never reached the journal. The head Drive reports is
// not evidence (decision: never adopt the head), so the adapter recovers by
// uploading the body again as a NEW revision of the same pre-generated file
// (a resumable update session): the revision comes from that completion
// response, is journaled before anything else and is the one pinned. The
// unproven revision is never journaled or pinned.

func lostAckState(session string) *memoryState {
	return &memoryState{state: UploadState{FileID: reconcileFile, FolderID: reconcileFolder, SessionURL: session}}
}

func TestALostAcknowledgementIsRecoveredByANewRevision(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(d *reconcileDrive) *memoryState
	}{
		{"completed session, probe reports the head", func(d *reconcileDrive) *memoryState {
			d.sessionCompleted = true
			return lostAckState(d.srv.URL + "/session/opaque")
		}},
		{"completed session, probe omits the head", func(d *reconcileDrive) *memoryState {
			d.sessionCompleted, d.omitRevision = true, true
			return lostAckState(d.srv.URL + "/session/opaque")
		}},
		{"session gone, re-initiation answers 409", func(d *reconcileDrive) *memoryState {
			d.sessionLive = false
			return lostAckState(d.srv.URL + "/session/opaque")
		}},
		{"no session journaled, initiation answers 409", func(d *reconcileDrive) *memoryState {
			return lostAckState("")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newReconcileDrive(t)
			state := tc.arrange(d)
			body := &countingBody{}
			remote, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body)
			if err != nil {
				t.Fatalf("err=%v, want the recovered upload", err)
			}
			if remote.AccountID != reconcileAccount || remote.ObjectID != reconcileFile || remote.Version != recoveredRev {
				t.Fatalf("remote=%+v, want %s at the new revision %s", remote, reconcileFile, recoveredRev)
			}
			if state.state.RevisionID != recoveredRev || state.state.SessionURL != d.srv.URL+"/session/update" {
				t.Fatalf("journal=%+v, want the new revision and the update session", state.state)
			}
			if body.n == 0 {
				t.Fatal("the body was not uploaded again")
			}
			if n := atomic.LoadInt32(&d.updateInitiations); n != 1 {
				t.Fatalf("update initiations=%d, want 1", n)
			}
			for _, saved := range state.saves {
				if saved.RevisionID != "" && saved.RevisionID != recoveredRev {
					t.Fatalf("journaled %q at some point (saves %+v), want only the new revision", saved.RevisionID, state.saves)
				}
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if !d.pinned[recoveredRev] || d.pinned[originalRev] || len(d.pinned) != 1 {
				t.Fatalf("pinned=%v, want only the new revision", d.pinned)
			}
		})
	}
}

// The idempotency lookup of an operation whose revision is unproven and
// whose session is gone reports "not found", so the executor uploads — and
// the upload recovers — instead of failing for good.
func TestTheLookupOfAnUnprovenRevisionLetsTheUploadRecover(t *testing.T) {
	d := newReconcileDrive(t)
	state := lostAckState("")
	remote, found, err := d.provider(state).LookupByIdempotencyKey(context.Background(), reconcileAccount, reconcileFolder, reconcileKey)
	if err != nil || found || remote != (publicationintent.RemoteObject{}) {
		t.Fatalf("lookup remote=%+v found=%t err=%v, want not found", remote, found, err)
	}
	if init, patches, _ := d.counts(); init != 0 || patches != 0 || atomic.LoadInt32(&d.updateInitiations) != 0 {
		t.Fatalf("the lookup had effects: initiations=%d patches=%d", init, patches)
	}
}

// The recovery is refused before any effect when the file left the
// authorized destination (moved or trashed): nothing is re-uploaded there.
func TestTheRecoveryRefusesAFileOutsideTheDestination(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.movedAway = true, true
	state := lostAckState(d.srv.URL + "/session/opaque")
	body := &countingBody{}
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body); err == nil {
		t.Fatal("recovered into a file outside the destination")
	}
	if _, _, meta := d.counts(); meta == 0 {
		t.Fatal("arrangement broken: the recovery never read the file")
	}
	if atomic.LoadInt32(&d.updateInitiations) != 0 || body.n != 0 || state.state.RevisionID != "" {
		t.Fatalf("effects: updates=%d body=%d journal=%+v", d.updateInitiations, body.n, state.state)
	}
}

// The update's completion must carry the revision it created; without it the
// recovery is unproven again (and the next attempt recovers once more).
func TestARecoveryWithoutTheNewRevisionIsUnproven(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.updateRevision, d.headAfterUpdate = true, "", "revision-someone"
	state := lostAckState(d.srv.URL + "/session/opaque")
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, &countingBody{}); !errors.Is(err, ErrRevisionUnproven) {
		t.Fatalf("err=%v, want ErrRevisionUnproven", err)
	}
	if state.state.RevisionID != "" || atomic.LoadInt32(&d.patches) != 0 {
		t.Fatalf("journal=%+v patches=%d, want nothing journaled or pinned", state.state, d.patches)
	}
}

// Someone rewrote the file between the update's completion and the pin: the
// new revision is journaled (it is this operation's), but not pinned while it
// is no longer the head.
func TestARecoveredRevisionOvertakenBeforeThePinIsNotPinned(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.headAfterUpdate = true, foreignRev
	state := lostAckState(d.srv.URL + "/session/opaque")
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, &countingBody{}); err == nil {
		t.Fatal("a revision overtaken before its pin was accepted")
	}
	if state.state.RevisionID != recoveredRev || atomic.LoadInt32(&d.patches) != 0 {
		t.Fatalf("journal=%+v patches=%d, want the new revision journaled and nothing pinned", state.state, d.patches)
	}
}

// Every effect of the recovery is authorized: a revocation while the probe
// waits stops the update session before it is opened.
func TestTheRecoveryRequiresCurrentAuthorization(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted = true
	var revoked atomic.Bool
	d.onProbe = func() { revoked.Store(true) }
	deny := errors.New("revoked")
	ctx := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error {
		if revoked.Load() {
			return deny
		}
		return nil
	})
	state := lostAckState(d.srv.URL + "/session/opaque")
	_, err := d.provider(state).Upload(ctx, reconcileAccount, reconcileFolder, reconcileKey, 3, &countingBody{})
	if !errors.Is(err, publicationintent.ErrUnauthorized) || !strings.Contains(err.Error(), deny.Error()) {
		t.Fatalf("err=%v, want the authorization refusal", err)
	}
	if atomic.LoadInt32(&d.updateInitiations) != 0 || state.state.SessionURL != d.srv.URL+"/session/opaque" {
		t.Fatalf("updates=%d journal=%+v, want no update session", d.updateInitiations, state.state)
	}
	// Revoked while the update initiation is in flight: its session URL is
	// not journaled and no byte is sent.
	d2 := newReconcileDrive(t)
	d2.sessionCompleted = true
	var revoked2 atomic.Bool
	d2.onUpdateInitiate = func() { revoked2.Store(true) }
	ctx2 := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error {
		if revoked2.Load() {
			return deny
		}
		return nil
	})
	state2 := lostAckState(d2.srv.URL + "/session/opaque")
	body := &countingBody{}
	if _, err := d2.provider(state2).Upload(ctx2, reconcileAccount, reconcileFolder, reconcileKey, 3, body); !errors.Is(err, publicationintent.ErrUnauthorized) {
		t.Fatalf("err=%v, want the authorization refusal", err)
	}
	if state2.state.SessionURL != d2.srv.URL+"/session/opaque" || body.n != 0 || atomic.LoadInt32(&d2.updatePuts) != 0 {
		t.Fatalf("journal=%+v body=%d updatePuts=%d, want the update session unjournaled and unused", state2.state, body.n, d2.updatePuts)
	}
}

// A fresh update session that already answers "complete" read none of this
// call's body: its revision proves nothing about these bytes.
func TestAFreshUpdateSessionAlreadyCompleteIsUnproven(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.updateDoneOnProbe = true, true
	state := lostAckState(d.srv.URL + "/session/opaque")
	body := &countingBody{}
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body); !errors.Is(err, ErrRevisionUnproven) {
		t.Fatalf("err=%v, want ErrRevisionUnproven", err)
	}
	if state.state.RevisionID != "" || atomic.LoadInt32(&d.patches) != 0 || body.n != 0 {
		t.Fatalf("journal=%+v patches=%d body=%d, want nothing journaled, pinned or read", state.state, d.patches, body.n)
	}
}

// The update's completion must name a revision other than the head the file
// had before it: an answer carrying that prior head (Drive deduplicating the
// identical bytes, or a field taken from elsewhere) proves nothing about this
// call, and adopting it would journal and pin the unproven revision.
func TestARecoveryAnsweredWithThePriorHeadIsUnproven(t *testing.T) {
	for _, prior := range []string{originalRev, foreignRev} {
		d := newReconcileDrive(t)
		d.sessionCompleted, d.head, d.updateRevision, d.headAfterUpdate = true, prior, prior, prior
		state := lostAckState(d.srv.URL + "/session/opaque")
		if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, &countingBody{}); !errors.Is(err, ErrRevisionUnproven) {
			t.Fatalf("prior head %s: err=%v, want ErrRevisionUnproven", prior, err)
		}
		if state.state.RevisionID != "" || atomic.LoadInt32(&d.patches) != 0 {
			t.Fatalf("prior head %s: journal=%+v patches=%d, want nothing journaled or pinned", prior, state.state, d.patches)
		}
	}
}

// Every crash point of a recovery converges on the next attempt, from what
// the journal holds: the update session journaled (resumed, possibly mid-
// body), the update's own acknowledgement lost (recovered again, never
// adopting the first update's revision), or the update session expired
// (re-initiation answers 409, recovered again).
func TestARecoveryInterruptedAnywhereConvergesNextTime(t *testing.T) {
	cases := []struct {
		name      string
		arrange   func(d *reconcileDrive)
		updates   int32 // update sessions this attempt opens
		wantRange string
	}{
		{"journaled update session, nothing received yet", func(d *reconcileDrive) {}, 0, "bytes 0-2/3"},
		{"journaled update session, one byte received", func(d *reconcileDrive) { d.updateRange = "bytes=0-0" }, 0, "bytes 1-2/3"},
		{"the update's own acknowledgement was lost", func(d *reconcileDrive) {
			d.updateDoneProbes, d.head = 1, "revision-first-update"
		}, 1, "bytes 0-2/3"},
		{"the update session expired", func(d *reconcileDrive) { d.updateExpired = 1 }, 1, "bytes 0-2/3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newReconcileDrive(t)
			tc.arrange(d)
			state := lostAckState(d.srv.URL + "/session/update")
			remote, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc"))
			if err != nil || remote.Version != recoveredRev {
				t.Fatalf("remote=%+v err=%v, want the recovered revision", remote, err)
			}
			if n := atomic.LoadInt32(&d.updateInitiations); n != tc.updates {
				t.Fatalf("update initiations=%d, want %d", n, tc.updates)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if len(d.updateDataRanges) != 1 || d.updateDataRanges[0] != tc.wantRange {
				t.Fatalf("update data PUTs %v, want one %q", d.updateDataRanges, tc.wantRange)
			}
			if len(d.pinned) != 1 || !d.pinned[recoveredRev] {
				t.Fatalf("pinned=%v, want only %s", d.pinned, recoveredRev)
			}
			if state.state.RevisionID != recoveredRev {
				t.Fatalf("journal=%+v", state.state)
			}
		})
	}
}

// An update session a previous attempt journaled is resumed by the normal
// path; its completion is still held against the unproven head journaled
// with it, not only within the call that opened it.
func TestAResumedRecoveryAnsweredWithTheUnprovenHeadIsUnproven(t *testing.T) {
	d := newReconcileDrive(t)
	d.updateRevision, d.headAfterUpdate = originalRev, originalRev
	state := lostAckState(d.srv.URL + "/session/update")
	state.state.UnprovenHead = originalRev
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc")); !errors.Is(err, ErrRevisionUnproven) {
		t.Fatalf("err=%v, want ErrRevisionUnproven", err)
	}
	if state.state.RevisionID != "" || atomic.LoadInt32(&d.patches) != 0 {
		t.Fatalf("journal=%+v patches=%d, want nothing journaled or pinned", state.state, d.patches)
	}
}

// The recovery journals the head it found together with the update session,
// before any byte is sent.
func TestARecoveryJournalsTheUnprovenHeadWithItsSession(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted = true
	state := lostAckState(d.srv.URL + "/session/opaque")
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, &countingBody{}); err != nil {
		t.Fatal(err)
	}
	for _, saved := range state.saves {
		if saved.SessionURL == d.srv.URL+"/session/update" && saved.UnprovenHead != originalRev {
			t.Fatalf("update session journaled with unproven head %q, want %q (saves %+v)", saved.UnprovenHead, originalRev, state.saves)
		}
	}
	if state.saves[0].SessionURL != d.srv.URL+"/session/update" || state.saves[0].UnprovenHead != originalRev {
		t.Fatalf("first save %+v, want the update session with the unproven head", state.saves[0])
	}
}

// Without the head the file had before the update, nothing would guard the
// completion against naming it: the recovery is refused before any effect.
func TestARecoveryWithoutAPriorHeadIsRefused(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.headless = true, true
	state := lostAckState(d.srv.URL + "/session/opaque")
	body := &countingBody{}
	if _, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body); !errors.Is(err, ErrRevisionUnproven) {
		t.Fatalf("err=%v, want ErrRevisionUnproven", err)
	}
	if atomic.LoadInt32(&d.updateInitiations) != 0 || body.n != 0 || len(state.saves) != 0 {
		t.Fatalf("updates=%d body=%d saves=%+v, want no effect", d.updateInitiations, body.n, state.saves)
	}
}
