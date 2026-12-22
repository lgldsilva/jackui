package transmissionrpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// pendingMove stores a promotion as the handlers do before its copy starts.
func (f *removeFixture) pendingMove(src, dst string) (settle func()) {
	f.t.Helper()
	ctx := context.Background()
	st, err := transfer.OpenStore(f.pool)
	if err != nil {
		f.t.Fatal(err)
	}
	id, err := st.Add(ctx, transfer.Pending{Kind: "promote", Src: src, Dst: dst, Payload: `{"queued":true}`})
	if err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if err := st.Remove(ctx, id); err != nil {
			f.t.Fatal(err)
		}
	}
}

// The entry lives from before the copy (queued, maybe across a restart) through
// failures and retries until everything arrived: the source is needed all along.
func TestRemoveMoves_SourceStaysUntilTheEntryIsSettled(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "sub/e2.mkv")
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/sub/e2.mkv")
	pack := filepath.Dir(e1)
	remove := func() {
		f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: pack}).ID)
	}
	settle := f.pendingMove(pack, "/library/Pack")
	remove()
	f.wantKept(e1, e2)

	if err := os.Remove(e1); err != nil { // copied: a move drops each file as it goes
		t.Fatal(err)
	}
	remove()
	f.wantKept(e2)

	retry := f.pendingMove(pack, "/library/Pack")
	settle()
	remove()
	f.wantKept(e2)

	retry()
	remove()
	f.wantGone(e2, pack)
}

func TestRemoveMoves_WhichPathsCount(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string // below the download root
		kept bool
	}{
		"the file":            {"alice/Pack/e1.mkv", true},
		"a folder above":      {"alice", true},
		"another name for it": {"alias/Pack", true},
		"the file, by alias":  {"alias/Pack/e1.mkv", true},
		"below the file":      {"alice/Pack/e1.mkv/x", true},
		"a sibling":           {"alice/Pack/e1.mkv.nfo", false},
		"a like-named folder": {"alice/Pac", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			file := f.file("alice/Pack/e1.mkv")
			f.symlink("alice", filepath.Join(f.dl, "alias"))
			f.pendingMove(filepath.Join(f.dl, tc.src), "/library/x")
			f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole, FilePath: filepath.Dir(file)}).ID)
			if tc.kept {
				f.wantKept(file)
			} else {
				f.wantGone(file)
			}
		})
	}
}

// Half of the pack already arrived, and its source is gone: a release grabbed
// again for the same folder must not take it along when removed.
func TestRemoveMoves_WhatAlreadyArrivedStays(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "e2.mkv")
	arrived, left := f.fileAt(filepath.Join(f.shared, "tv/Pack/e1.mkv")), f.file("alice/Pack/e2.mkv")
	f.pendingMove(filepath.Dir(left), filepath.Dir(arrived))
	f.remove(f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, Category: "tv", Source: downloads.SourceArr},
		downloads.StatusPaused, filepath.Dir(arrived)).ID)
	f.wantKept(arrived, left)
}

func TestRemoveMoves_UnreadableTableKeepsTheFile(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	f.exec(`ALTER TABLE pending_transfers RENAME TO pending_transfers_away`)
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.film('a'), FileIndex: 0, FilePath: file}).ID)
	f.exec(`ALTER TABLE pending_transfers_away RENAME TO pending_transfers`)
	f.wantKept(file)
}

// A promotion asked for while files are being deleted.
func TestRemoveMoves_EntryAddedDuringALongDelete(t *testing.T) {
	f := newRemoveFixture(t)
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv", "e2.mkv"), FileIndex: whole, FilePath: filepath.Dir(e1)})
	f.h.moves = onExamination(func() { f.pendingMove(filepath.Dir(e1), "/library/Pack") })
	f.remove(d.ID)
	f.wantKept(e1, e2)
}

// moveList is a MoveLister made of a function.
type moveList func() []string

func (m moveList) MovingPaths() []string { return m() }
func (m moveList) Freeze() func()        { return func() { /* a list starts no move */ } }

// onExamination runs do once, after the rows were deleted and before the files are
// claimed: moves are listed when the removal starts, when it examines the files, and
// under the claim, where a new use would wait.
func onExamination(do func()) moveList {
	calls := 0
	return func() []string {
		if calls++; calls == 2 {
			do()
		}
		return nil
	}
}

// A move between disks that only this process knows of (no entry in the table):
// the files it did not copy yet stay, and so does what arrived.
func TestRemoveMoves_RunningJob(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv")
	remove := func() {
		f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(e1)}).ID)
	}
	tr := transfer.New(1)
	f.h.SetMoves(tr)
	gate, running := make(chan struct{}), make(chan struct{})
	tr.SubmitFor(2, "Pack", "local-move", 2, 14, func(j *transfer.Job) { close(running); <-gate; j.Done() }, filepath.Dir(e1), "/elsewhere/Pack")
	<-running
	remove()
	f.wantKept(e1, e2)

	close(gate)
	for end := time.Now().Add(5 * time.Second); len(tr.MovingPaths()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the job did not let go")
		}
	}
	remove()
	f.wantGone(e1, e2)
}

// A promotion that starts and fails, or a job that starts, while the lists are
// being read is in one of them.
func TestRemoveMoves_ChangesBetweenTheLists(t *testing.T) {
	for name, at := range map[string]int{"job seen before the table only": 1, "job seen after the table only": 2} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			file := f.file("alice/film.mkv")
			calls := 0
			f.h.SetMoves(moveList(func() []string {
				if calls++; calls == at {
					return []string{file}
				}
				return nil
			}))
			f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.film('a'), FileIndex: 0, FilePath: file}).ID)
			f.wantKept(file)
		})
	}
	t.Run("entry left between them", func(t *testing.T) {
		f := newRemoveFixture(t)
		file, added := f.file("alice/film.mkv"), false
		f.h.SetMoves(moveList(func() []string {
			if !added {
				added = true
				f.pendingMove(file, "/library/film.mkv")
			}
			return nil
		}))
		f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.film('a'), FileIndex: 0, FilePath: file}).ID)
		f.wantKept(file)
	})
}
