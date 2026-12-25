package streamer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// deselect removes selected file i from the bulk disk and the selection, and
// activates the torrent again.
func (f *selFixture) deselect(t *testing.T, i int) *torrent.Torrent {
	t.Helper()
	if err := f.s.drop(f.hash, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.layout[i]); err != nil {
		t.Fatal(err)
	}
	delete(f.layout, i)
	return f.activate(t)
}

// A file verified on the bulk disk and then deleted leaves its verdicts behind.
// They must not vouch for a cache copy of the right size that is full of holes.
func TestSeedSelection_OldVerdictsDoNotVouchForTheCache(t *testing.T) {
	for name, use := range map[string]func(t *testing.T, f *selFixture, tor *torrent.Torrent){
		"play": func(t *testing.T, f *selFixture, _ *torrent.Torrent) { _ = f.play(t, 2).Close() },
		"download": func(t *testing.T, f *selFixture, tor *torrent.Torrent) {
			if err := f.s.VerifyFile(t.Context(), f.hash, 2); err != nil {
				t.Fatal(err)
			}
			c := tor.Files()[2]
			f.s.ShowFile(c)
			c.Download()
			// Checked, not only received: the engine counts bytes before writing them.
			for end := time.Now().Add(10 * time.Second); slices.ContainsFunc(c.State(), func(p torrent.FilePieceState) bool { return !p.Complete }) && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			got, err := os.ReadFile(f.cached(2) + ".part") // the worker moves it from there
			if err != nil || !bytes.Equal(got, f.content[2]) {
				t.Fatalf("downloaded file is wrong (%v), %d bytes said complete", err, c.BytesCompleted())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSelFixture(t, 1, 2)
			wantPieces(t, "seed", f.activate(t), 3, 4, 5, 6)
			holed := make([]byte, selFile) // somebody had watched the end of it
			copy(holed[32<<10:], f.content[2][32<<10:])
			selWrite(t, f.cached(2)+".part", holed)
			tor := f.deselect(t, 2)
			_, full := f.peer(t, true)
			tor.AddClientPeer(full)

			use(t, f, tor)
			f.wantSelectedUntouched(t)
		})
	}
}

// Playing a cached file does not wait for another torrent's hash check.
func TestSeedSelection_PlaybackDoesNotQueueBehindAVerify(t *testing.T) {
	f := newSelFixture(t, 1)
	f.s.verifyLim = newVerifyLimiter(1)
	selWrite(t, f.cached(2), f.content[2])
	selWrite(t, f.cached(3), f.content[3])
	f.activate(t)
	if !f.s.acquireVerify(t.Context(), "another torrent") {
		t.Fatal("verify slot not free")
	}
	defer f.s.releaseVerify("another torrent")
	_ = f.play(t, 2).Close()
}

// A gc tick between the check of a cached file and its download must not make
// the engine fetch it from the peers again.
func TestSeedSelection_ATickBeforeTheDownloadFetchesNothing(t *testing.T) {
	for name, want := range map[string]func(f *selFixture, tor *torrent.Torrent){
		"one file": func(f *selFixture, tor *torrent.Torrent) {
			f.s.ShowFile(tor.Files()[2])
			tor.Files()[2].Download()
		},
		"whole torrent": func(f *selFixture, tor *torrent.Torrent) {
			f.s.SetWholeWanted(f.hash, true)
			tor.DownloadAll()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSelFixture(t, 1)
			for _, i := range []int{0, 2, 3} {
				selWrite(t, f.cached(i), f.content[i])
			}
			tor := f.activate(t)
			if err := f.s.VerifyTorrent(t.Context(), f.hash); err != nil {
				t.Fatal(err)
			}
			f.s.gcTick(time.Now().Add(time.Hour))
			_, full := f.peer(t, true)
			want(f, tor)
			tor.AddClientPeer(full)
			time.Sleep(time.Second)
			st := tor.Stats()
			if n := st.BytesReadUsefulData.Int64(); n != 0 {
				t.Fatalf("fetched %d bytes the cache already had", n)
			}
		})
	}
}

// Stopping or archiving one file of a running seed withdraws it at the next
// tick and resuming offers it again; the file stays readable, on the bulk disk.
func TestSeedSelection_FollowsStoppedAndResumedFiles(t *testing.T) {
	f := newSelFixture(t, 0, 2)
	selWrite(t, f.cached(3), f.content[3]) // the other half of piece 7
	f.stopped[0] = true
	tor := f.activate(t)
	wantPieces(t, "seed with a stopped file", tor, 5, 6, 7)

	f.stopped[0], f.stopped[2] = false, true
	f.s.gcTick(time.Now())
	wantPieces(t, "seed after the switch", tor, 0, 1)

	_ = f.play(t, 2).Close()
	f.wantHidden(t, "seed after playing the stopped file", tor, 0, 1)
	f.wantSelectedUntouched(t)
}

// The player seeks: the pieces are checked from where it reads, and every read
// flavour keeps track of it.
func TestSeedSelection_ChecksFromTheReadPosition(t *testing.T) {
	f := newSelFixture(t, 0)
	selWrite(t, f.cached(2), f.content[2])
	selWrite(t, f.cached(3), f.content[3])
	tor := f.activate(t)
	r := f.s.openReader(tor.Files()[2])
	defer func() { _ = r.Close() }()
	const at = 30 << 10
	if _, err := r.Seek(at, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if got := r.(*gatedReader).piece.Load(); got != 6 {
		t.Fatalf("reading from piece %d, want 6", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got := make([]byte, 1<<10)
	n, err := r.ReadContext(ctx, got)
	if err != nil || !bytes.Equal(got[:n], f.content[2][at:at+n]) {
		t.Fatalf("read %d bytes at %d, err %v", n, at, err)
	}
}

// Resuming a file whose data was never checked checks it, without a tick waiting.
func TestSeedSelection_ChecksAResumedFileNeverCheckedBefore(t *testing.T) {
	f := newSelFixture(t, 0, 2)
	f.stopped[2] = true
	tor := f.activate(t)
	wantPieces(t, "seed", tor, 0, 1)
	f.s.checkPieces(tor, []int{0, 5}) // known already or hidden: nothing to do
	f.stopped[2] = false
	f.s.gcTick(time.Now())
	wantPieces(t, "seed", tor, 0, 1, 5, 6)
}

// Asking for a file by priority also checks what an earlier activation left of it
// in the cache; unchecked, the engine would neither read nor request it.
func TestSeedSelection_PriorityChecksWhatTheCacheHas(t *testing.T) {
	f := newSelFixture(t, 1)
	part := make([]byte, selFile)
	copy(part[24<<10:], f.content[2][24<<10:])
	selWrite(t, f.cached(2)+".part", part)
	tor := f.activate(t)
	wantPieces(t, "seed", tor, 3, 4)
	_, full := f.peer(t, true)
	tor.AddClientPeer(full)
	if err := f.s.SetFilePriority(f.hash, 2, "high"); err != nil {
		t.Fatal(err)
	}
	waitFileComplete(t, tor.Files()[2])
}

// A publication reads a finished file as a loopback peer, also when the user
// stopped seeding it; afterwards the file is withdrawn again.
func TestSeedSelection_OfferFileServesAStoppedFile(t *testing.T) {
	f := newSelFixture(t, 0, 1, 2, 3)
	for i := range selNames {
		f.stopped[i] = true
	}
	tor := f.activate(t)
	wantPieces(t, "stopped seed", tor)
	release := f.s.OfferFile(f.hash, 1)
	f.s.gcTick(time.Now().Add(time.Hour)) // held, however long it takes
	reader, _ := f.peer(t, false)
	reader.Files()[1].Download()
	reader.AddClientPeer(f.s.Client())
	waitFileComplete(t, reader.Files()[1])
	release()
	f.wantHidden(t, "seed after the publication", tor)
	f.s.OfferFile(f.hash, 99)()          // no such file
	f.s.OfferFile(metainfo.Hash{1}, 0)() // no such torrent
	f.wantSelectedUntouched(t)
}

func waitFileComplete(t *testing.T, f *torrent.File) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); f.BytesCompleted() < f.Length(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s stuck at %d of %d bytes", f.DisplayPath(), f.BytesCompleted(), f.Length())
		}
	}
}

// An unreadable selection must not stop a running seed.
func TestSeedSelection_KeepsSeedingWhenTheSelectionIsUnreadable(t *testing.T) {
	f := newSelFixture(t, 0, 2)
	tor := f.activate(t)
	wantPieces(t, "seed", tor, 0, 1, 5, 6)
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) { return nil, errors.New("db down") })
	f.s.gcTick(time.Now())
	wantPieces(t, "seed", tor, 0, 1, 5, 6)
}
