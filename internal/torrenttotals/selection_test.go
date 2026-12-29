package torrenttotals

import (
	"slices"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestSelectionThresholdProperty(t *testing.T) {
	check := func(size uint32, finished bool) bool {
		selected := int64(size) + 1
		for _, held := range []int64{0, selected - 1, selected, selected + 1} {
			m := tracked{row: Row{Finished: finished, SelectedBytes: selected}}
			c := streamer.TransferCounters{Pieces: 3, PiecesHave: 1, HeldBytes: held, Downloaded: selected + 100}
			m.measure(look{running: true, covered: true, at: m.lastAt.Add(time.Second), counters: c})
			want := time.Duration(0)
			if finished && held >= selected {
				want = time.Second
			}
			if m.seeding != want || m.active != time.Second {
				return false
			}
		}
		return true
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRowsSelectionPerOwner(t *testing.T) {
	s, db := newStore(t)
	dbtest.SeedUsers(t, db, 71)
	digits := strings.Repeat("7", 40)
	exec(t, db, `INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status,archived_at) VALUES
 (0,$1,0,'',30,'n','m','completed',NULL), (0,upper($1),1,'',70,'n','m','completed',NULL),
 (0,$1,2,'',200,'n','m','paused',now()), (71,$1,0,'',30,'n','m','completed',NULL),
 (71,$1,3,'',10,'n','m','downloading',NULL), (0,$2,0,'',40,'n','m','completed',NULL)`, hashA, digits)
	check := func(want int64, selections [][]int) {
		t.Helper()
		rows, err := s.Rows(t.Context(), []string{hashA, hashA, digits})
		if err != nil {
			t.Fatal(err)
		}
		got := rows[hashA].Selections
		slices.SortFunc(got, slices.Compare[[]int])
		if !slices.EqualFunc(got, selections, slices.Equal[[]int]) {
			t.Fatalf("selected indexes = %v, want %v", got, selections)
		}
		if !rows[hashA].Finished || rows[hashA].SelectedBytes != want || rows[digits].SelectedBytes != 40 {
			t.Fatalf("rows = %+v, want %d and 40 selected bytes", rows, want)
		}
	}
	check(100, [][]int{{0, 1}})
	exec(t, db, `UPDATE downloads SET status='completed' WHERE user_id=71`)
	check(40, [][]int{{0, 1}, {0, 3}})
}

func TestSelectionRequiresPieceEvidence(t *testing.T) {
	m := tracked{row: Row{Finished: true, SelectedBytes: 4 << 20}}
	c := streamer.TransferCounters{Pieces: 2, PiecesHave: 1, HeldBytes: 4 << 20}
	m.measure(look{running: true, at: m.lastAt.Add(time.Minute), counters: c})
	if m.seeding != 0 {
		t.Fatalf("credited %v without evidence that the held piece belongs to the selected file", m.seeding)
	}
}
