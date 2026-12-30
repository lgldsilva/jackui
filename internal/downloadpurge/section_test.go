package downloadpurge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// A busy test machine is no reason to give up.
func init() { copyLimit = time.Minute }

// await fails instead of hanging when done never closes.
func await(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatalf("no sign of %s", what)
	}
}

func shortLimit(t *testing.T, d time.Duration) {
	t.Helper()
	old := copyLimit
	t.Cleanup(func() { copyLimit = old })
	copyLimit = d
}

// slowDisk makes every look at path wait for wait.
func slowDisk(t *testing.T, path string, wait func()) {
	t.Helper()
	stat, lstat := localStat, localLstat
	t.Cleanup(func() { localStat, localLstat = stat, lstat })
	slow := func(look func(string) (os.FileInfo, error)) func(string) (os.FileInfo, error) {
		return func(p string) (os.FileInfo, error) {
			if p == path {
				wait()
			}
			return look(p)
		}
	}
	localStat, localLstat = slow(stat), slow(lstat)
}

// Regression: looking up where everybody's downloads are kept every removal waiting.
func TestRemoveCopy_SlowLookupKeepsNobodyWaiting(t *testing.T) {
	f := newFixture(t)
	a, b := f.pair()
	slow := f.file("b/slow.mkv")
	f.done(other, f.film("slow"), 0, slow)
	looking, answer := make(chan struct{}), make(chan struct{})
	slowDisk(t, slow, sync.OnceFunc(func() { close(looking); <-answer }))
	done := make(chan error, 1)
	go func() { _, err := f.removeCopy(a, b); done <- err }()
	await(t, "the lookup", looking)
	started, held := time.Now(), make(chan struct{})
	go func() { HoldCopies()(); close(held) }()
	select {
	case <-held:
		t.Logf("a removal waited %v", time.Since(started))
	case <-time.After(5 * time.Second):
		t.Error("a removal waits for the disk of somebody else's download")
	}
	close(answer)
	f.must(<-done)
	f.want(false, a)
}

// A disk that dies during the last look holds nothing, and what the step finds out
// once the disk is back changes nothing.
func TestRemoveCopy_DeadDiskGivesUp(t *testing.T) {
	shortLimit(t, 2*time.Second)
	f := newFixture(t)
	a, b := f.pair()
	mine := f.file("a/mine.mkv")
	d := f.done(me, f.film("mine"), 0, mine)
	p, back := New(f.cfg), make(chan struct{})
	pair, err := p.examineCopies(f.copyOf(a), f.copyOf(b))
	f.must(err)
	var hung atomic.Bool // only the first look
	stuck, over := make(chan struct{}), make(chan struct{})
	letGo := sync.OnceFunc(func() { close(back) })
	defer letGo()
	slowDisk(t, a, func() {
		if hung.CompareAndSwap(false, true) {
			close(stuck)
			<-back
		}
	})
	started, done := time.Now(), make(chan error, 1)
	go func() {
		done <- alone(func(s *section) error {
			defer close(over)
			return pair.unlink(t.Context(), s)
		})
	}()
	select {
	case <-stuck:
	case err := <-done:
		t.Fatalf("it never got to the disk: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("it never got to the disk")
	}
	f.remove(d)
	if waited := time.Since(started); waited > 5*copyLimit {
		t.Errorf("an ordinary removal waited %v", waited)
	}
	f.want(false, mine)
	if err := <-done; !errors.Is(err, errTooLong) || ReasonOf(err) != ReasonUnknownUse {
		t.Errorf("err = %v", err)
	}
	if _, err := f.removeCopy(b, a); !errors.Is(err, errRemoving) { // the stuck one still counts on b
		t.Errorf("another cleanup: %v", err)
	}
	letGo()
	await(t, "the stuck step", over)
	f.want(true, a, b)
}

// Giving up right before the removal itself still leaves the file, with its name.
func TestRemoveCopy_TooLateToDelete(t *testing.T) {
	shortLimit(t, time.Second)
	f := newFixture(t)
	a, b := f.pair()
	p := New(f.cfg)
	p.renamed = func() {
		for removing.TryRLock() == false { //nolint:staticcheck // until the cleanup gave up
			time.Sleep(time.Millisecond)
		}
		removing.RUnlock()
	}
	if _, err := p.RemoveCopy(t.Context(), f.copyOf(a), f.copyOf(b)); !errors.Is(err, errTooLong) {
		t.Errorf("err = %v", err)
	}
	copying <- struct{}{} // the step is over
	<-copying
	f.want(true, a, b)
}

func TestAlone_ACommittedStepEnds(t *testing.T) {
	shortLimit(t, 200*time.Millisecond)
	var let atomic.Bool
	err := alone(func(s *section) error {
		s.held.add(func() { let.Store(true) })
		if err := s.commit(); err != nil {
			return err
		}
		time.Sleep(copyLimit * 3 / 2)
		if let.Load() {
			t.Error("let go while it was deleting")
		}
		return nil
	})
	if err != nil || !let.Load() {
		t.Errorf("err = %v, let go = %v", err, let.Load())
	}
}

// Regression: a disk that died after the last question left the file as "kept", though
// it went once the disk was back, and its download stayed on the list.
func TestAlone_ACommittedStepThatHangs(t *testing.T) {
	shortLimit(t, 200*time.Millisecond)
	for name, tc := range map[string]struct {
		end  error
		late bool
	}{"deleted in the end": {nil, true}, "not deleted": {os.ErrPermission, false}} {
		t.Run(name, func(t *testing.T) {
			var late atomic.Bool
			back := make(chan struct{})
			err := alone(func(s *section) error {
				s.late = func() { late.Store(true) }
				if err := s.commit(); err != nil {
					return err
				}
				<-back
				return tc.end
			})
			if !errors.Is(err, ErrUnsettled) || ReasonOf(err) != ReasonUnsettled {
				t.Errorf("err = %v", err)
			}
			HoldCopies()() // nobody waits for it
			if late.Load() {
				t.Error("settled before its end")
			}
			close(back)
			copying <- struct{}{} // the step is over
			<-copying
			if late.Load() != tc.late {
				t.Errorf("settled = %v", late.Load())
			}
		})
	}
}

// Regression: a row whose path only reads like the file, which another disk hides
// there, was taken for its record and deleted with it.
func TestRemoveCopy_NameOfAnotherFile(t *testing.T) {
	f := newFixture(t)
	a, b := f.pair()
	theirs := f.file("b/else/film.mkv")
	bind(t, filepath.Dir(theirs), filepath.Dir(a))
	d := f.done(other, f.film("film"), 0, theirs)
	f.wantCopyKept(ReasonInUse, a, b)
	if !f.hasRow(d) {
		t.Error("the row of another file is gone")
	}
}

// Rows change between the first look and the last one.
func TestRemoveCopy_RowsChangedSinceTheFirstLook(t *testing.T) {
	f := newFixture(t)
	a, b := f.pair()
	h := f.film("film")
	d := f.row(me, h, 0, f.file("a/old.mkv"), downloads.StatusPaused)
	p := New(f.cfg)
	pair, err := p.examineCopies(f.copyOf(a), f.copyOf(b))
	f.must(err)
	f.must(os.Symlink(filepath.Dir(a), filepath.Join(f.dl, "alias"))) // no name tells
	f.exec(`UPDATE downloads SET file_path=$1 WHERE id=$2`, filepath.Join(f.dl, "alias", "film.mkv"), d.ID)
	err = alone(func(s *section) error { return pair.unlink(t.Context(), s) })
	if ReasonOf(err) != ReasonInUse {
		t.Errorf("err = %v", err)
	}
	f.want(true, a, b)
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.pool.ExecContext(context.Background(), query, args...)
	f.must(err)
}

// Regression: a row that became another file's between the deletion of the old one and
// that of its record went all the same.
func TestForget_RowMadeIntoAnotherOne(t *testing.T) {
	for name, set := range map[string]string{
		"path": `file_path='/elsewhere/film.mkv'`, "status": `status='paused'`,
		"index": `file_index=3`, "link": `linked=1`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			stopped := &stops{}
			f.cfg.Remover = stopped
			d := f.done(me, f.film("film"), 0, f.file("a/film.mkv"))
			seen, err := f.st.Get(t.Context(), me, d.ID)
			f.must(err)
			f.exec(`UPDATE downloads SET `+set+` WHERE id=$1`, d.ID)
			if got := New(f.cfg).forget(*seen); got != (CopyRemoval{}) {
				t.Errorf("got %+v", got)
			}
			if !f.hasRow(d) || len(*stopped) != 0 {
				t.Errorf("row left = %v, stopped %v", f.hasRow(d), *stopped)
			}
		})
	}
	f := newFixture(t) // the hash as an old release wrote it
	d := f.done(me, f.film("film"), 0, f.file("a/film.mkv"))
	seen, err := f.st.Get(t.Context(), me, d.ID)
	f.must(err)
	f.exec(`UPDATE downloads SET info_hash=$1 WHERE id=$2`, strings.ToUpper(d.InfoHash), d.ID)
	if got := New(f.cfg).forget(*seen); got.Row == nil || !got.Last || got.RowErr != nil || f.hasRow(d) {
		t.Errorf("got %+v", got)
	}
}

// Regression: who else has the torrent was guessed from an old list when the new one
// could not be read, and somebody's seed stopped.
func TestForget_UnreadableListStopsNothing(t *testing.T) {
	f := newFixture(t)
	stopped := &stops{}
	h := f.film("film")
	d := f.done(me, h, 0, f.file("a/film.mkv"))
	seen, err := f.st.Get(t.Context(), me, d.ID)
	f.must(err)
	f.cfg.Remover = stopped
	// Deleting works and reading the list afterwards does not. Other tests get the
	// same tables, so everything is put back.
	t.Cleanup(func() { f.exec(`DROP FUNCTION IF EXISTS spoil() CASCADE`) })
	f.exec(`CREATE FUNCTION spoil() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		ALTER TABLE downloads RENAME COLUMN tracker TO gone; RETURN NULL; END $$`)
	f.exec(`CREATE CONSTRAINT TRIGGER spoil AFTER DELETE ON downloads DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION spoil()`)
	got := New(f.cfg).forget(*seen)
	f.exec(`ALTER TABLE downloads RENAME COLUMN gone TO tracker`)
	if got.RowErr == nil || got.Last || got.Row == nil || len(*stopped) != 0 {
		t.Errorf("got %+v, stopped %v", got, *stopped)
	}
	if f.hasRow(d) {
		t.Error("the row is left")
	}
}

// Regression: an Add between the client getting its torrent and the registration.
func TestRemoveCopy_TorrentBeingOpened(t *testing.T) {
	open := func(f *fixture, hash, base string) (cancel func()) {
		cancel, err := f.s.OpenForTesting("magnet:?xt=urn:btih:"+hash, streamer.DownloadStorageSpec{BaseDir: base})
		f.must(err)
		return cancel
	}
	t.Run("its files are known", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.pair()
		cancel := open(f, f.torrent("a", "film.mkv", "x.nfo"), f.dl)
		f.wantCopyKept(ReasonActive, a, b)
		cancel()
		_, err := f.removeCopy(a, b)
		f.must(err)
	})
	t.Run("a dead magnet", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.file("dead/a/film.mkv"), f.file("dead/b/film.mkv")
		cancel := open(f, hash("d"), filepath.Join(f.dl, "dead"))
		f.wantCopyKept(ReasonActive, a, b)
		// Only there, and only the cleanup.
		c, d := f.pair()
		_, err := f.removeCopy(c, d)
		f.must(err)
		f.want(false, c)
		mine := f.file("dead/c/mine.mkv")
		f.remove(f.done(me, f.film("mine"), 0, mine))
		f.want(false, mine)
		cancel()
		_, err = f.removeCopy(a, b)
		f.must(err)
	})
}
