package downloads

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// holdQueue makes whoever deletes rows of userID wait until release.
func holdQueue(t *testing.T, s *Store, userID int) (release func()) {
	t.Helper()
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err == nil {
		err = lockQueue(context.Background(), tx, userID)
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = tx.Rollback() }
}

// Of two deletes of one row, only one may go on to its files.
func TestDeleteScoped_OnlyOneCallerGetsTheRow(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	d, err := s.Create(ctx, Download{UserID: 1, InfoHash: strings.Repeat("ab", 20), Magnet: "m"})
	if err != nil {
		t.Fatal(err)
	}
	release := holdQueue(t, s, 1)
	got := make(chan *Download)
	go func() {
		row, err := s.DeleteScoped(ctx, 1, d.ID, false)
		if err != nil {
			t.Error(err)
		}
		got <- row
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM downloads WHERE id=?`, d.ID); err != nil {
		t.Fatal(err)
	}
	release()
	if row := <-got; row != nil {
		t.Errorf("a row somebody else deleted was returned: %+v", row)
	}
}

func TestRemoveTorrents(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	pack := strings.Repeat("ab", 20)
	add := func(user, index int) *Download {
		d, err := s.Create(ctx, Download{UserID: user, InfoHash: pack, FileIndex: index, Magnet: "m"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, b, theirs := add(1, 0), add(1, 1), add(2, 0)
	yes := func([]Download) error { return nil }

	refused := errors.New("no")
	if _, _, err := s.RemoveTorrents(ctx, 1, []int{a.ID}, func(rows []Download) error {
		if SelectionOf(rows) != SelectionOf([]Download{*b, *a}) || SelectionOf(rows) == SelectionOf(rows[:1]) {
			t.Error("the selection must stand for the rows, in any order")
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Errorf("err = %v", err)
	}
	removed, remaining, err := s.RemoveTorrents(ctx, 1, []int{a.ID, theirs.ID}, yes)
	if err != nil || !slices.Equal(idsOf(removed), []int{a.ID, b.ID}) || !slices.Equal(idsOf(remaining), []int{theirs.ID}) {
		t.Errorf("removed %v, remaining %v, %v", idsOf(removed), idsOf(remaining), err)
	}
	if removed, _, err = s.RemoveTorrents(ctx, 1, []int{a.ID}, yes); err != nil || len(removed) != 0 {
		t.Errorf("a second time: %v %v", removed, err)
	}
}

// While files are claimed no use of them is recorded; afterwards it is.
func TestClaimFiles_KeepsNewUsesWaiting(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	for name, use := range map[string]func(ctx context.Context) error{
		"add": func(ctx context.Context) error {
			_, err := s.Create(ctx, Download{UserID: 1, InfoHash: strings.Repeat("ab", 20), Magnet: "m"})
			return err
		},
		"link": func(ctx context.Context) error {
			_, err := s.CreateLinked(ctx, Download{UserID: 1, InfoHash: strings.Repeat("cd", 20), Magnet: "m"}, "/x", 1)
			return err
		},
		"destination": func(ctx context.Context) error { return s.SetCompletionDest(ctx, 1, 1, "/x") },
		"file path":   func(ctx context.Context) error { return s.SetFilePath(ctx, 1, 1, "/x") },
		"metadata":    func(ctx context.Context) error { return s.UpdateMetadata(ctx, 1, 1, "x", "/x", 1) },
	} {
		asking, asked := context.WithCancel(ctx)
		claim, err := s.ClaimFiles(asking)
		if err != nil {
			t.Fatal(err)
		}
		asked() // the claim outlives the question
		time.Sleep(20 * time.Millisecond)
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		if err := use(short); err == nil {
			t.Errorf("%s: recorded under a claim", name)
		}
		cancel()
		if err := claim.Held(ctx); err != nil {
			t.Errorf("%s: the claim is gone: %v", name, err)
		}
		claim.Release()
		if err := use(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestClaimFiles_GivesUp(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	claim, err := s.ClaimFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Release()
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if again, err := s.ClaimFiles(short); err == nil {
		again.Release()
		t.Error("claimed twice")
	}
}

// A link to a file that went, or was replaced, since it was compared is not made.
func TestLinkIf_FileChangedMeanwhile(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	still := sameFileAt(t.TempDir() + "/gone")
	if _, err := s.linkIf(ctx, Download{UserID: 1, InfoHash: strings.Repeat("ab", 20)}, "/x", 1, still); !errors.Is(err, ErrLinkGone) {
		t.Errorf("err = %v", err)
	}
	if all, err := s.ListAll(ctx); err != nil || len(all) != 0 {
		t.Errorf("rows = %v, %v", all, err)
	}
}

func TestDeleteArrByHashAfterArchive(t *testing.T) {
	s, ctx := newTestStore(t), t.Context()
	d, err := s.Create(ctx, Download{UserID: 1, InfoHash: strings.Repeat("ab", 20), Magnet: "m", Source: SourceArr})
	if err != nil {
		t.Fatal(err)
	}
	if row, err := s.SetArchivedScoped(ctx, d.UserID, d.ID, false, true); err != nil || row == nil {
		t.Fatal(row, err)
	}
	if row, err := s.DeleteArrByHash(ctx, *d); err != nil || row != nil {
		t.Fatalf("stale hash selection: %v, %v", row, err)
	}
	if row, err := s.DeleteScoped(ctx, d.UserID, d.ID, false); err != nil || row == nil || row.ArchivedAt == nil {
		t.Fatalf("explicit ID: %v, %v", row, err)
	}
}
