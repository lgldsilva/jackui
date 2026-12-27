package downloads

import (
	"sync"
	"testing"
)

func TestAddOnlyNewFilesPreservesExistingRows(t *testing.T) {
	s := newTestStore(t)
	seed := addReq(2, 4)
	seed.Paused = true
	rows := mustAddParams(t, s, seed).Rows
	mustArchive(t, s, 1, rows[1].ID, false, true)
	p := addReq(2, 4, 6, 6, 9)
	p.OnlyNewFiles = true
	result := mustAddParams(t, s, p)
	if result.Created != 2 || result.Requeued != 0 || len(result.Rows) != 2 ||
		result.Rows[0].FileIndex != 6 || result.Rows[1].FileIndex != 9 {
		t.Fatalf("unexpected inserted selection: %+v", result)
	}
	for i, row := range rows {
		got, err := s.Get(t.Context(), 1, row.ID)
		if err != nil || got.Status != StatusPaused || (got.ArchivedAt != nil) != (i == 1) {
			t.Fatalf("existing row changed: %+v, %v", got, err)
		}
	}
	p.UserID = 2
	if other := mustAddParams(t, s, p); other.Created != 4 {
		t.Fatalf("other owner's rows must not suppress this user's selection: %+v", other)
	}
}

func TestAddOnlyNewFilesNoSentinelOverlap(t *testing.T) {
	for name, index := range map[string]int{"auto": FileIndexAuto, "whole": FileIndexWholeTorrent} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			p := addReq(index)
			p.OnlyNewFiles = true
			if result := mustAddParams(t, s, p); result.Created != 1 {
				t.Fatalf("new sentinel %d must be accepted", index)
			}
			p.Files = addReq(1, 2).Files
			if result := mustAddParams(t, s, p); len(result.Rows) != 0 {
				t.Fatalf("added files over existing sentinel %d", index)
			}
			p.UserID = 2
			mustAddParams(t, s, p)
			p.Files = addReq(index).Files
			if result := mustAddParams(t, s, p); len(result.Rows) != 0 {
				t.Fatalf("added sentinel %d over existing files", index)
			}
		})
	}
}

func TestAddOnlyNewFilesConcurrentRetry(t *testing.T) {
	s := newTestStore(t)
	p := addReq(1, 2)
	p.OnlyNewFiles = true
	var wg sync.WaitGroup
	created := make(chan int, 2)
	for range 2 {
		wg.Go(func() {
			result, err := s.Add(t.Context(), p)
			if err != nil || result.Requeued != 0 {
				t.Errorf("retry: %+v, %v", result, err)
				return
			}
			created <- result.Created
		})
	}
	wg.Wait()
	close(created)
	if len(created) != 2 || <-created+<-created != 2 {
		t.Fatal("two concurrent submissions should insert two rows in total")
	}
}
