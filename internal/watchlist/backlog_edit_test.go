package watchlist

import (
	"context"
	"testing"
)

type editDuringEnqueue struct {
	calls int
	edit  func()
}

func (e *editDuringEnqueue) EnqueueMagnet(context.Context, int, string, string, string, string) (bool, error) {
	e.calls++
	if e.calls == 1 {
		e.edit()
	}
	return false, nil
}

func TestBacklogRechecksEachLoadedRelease(t *testing.T) {
	for _, change := range []string{"disable", "delete", "reactivate", "change filters", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			s, w, _, wl := burst(t, 6)
			e := &editDuringEnqueue{edit: func() {
				update := func(p Params) {
					if err := s.Update(t.Context(), wl.UserID, wl.ID, p); err != nil {
						t.Fatal(err)
					}
				}
				switch change {
				case "disable", "reactivate":
					update(params("q", "", 1, ""))
					if change == "reactivate" {
						update(autoParams("q", Params{MinSeeders: 1}))
					}
				case "delete":
					if err := s.Delete(t.Context(), wl.UserID, wl.ID); err != nil {
						t.Fatal(err)
					}
				case "change filters":
					update(autoParams("q", Params{MinSeeders: 10}))
				}
			}}
			w.SetEnqueuer(e)
			w.drainBacklog(t.Context(), wl, newAutoPass())
			want := 1
			if change == "unchanged" {
				want = 3
			}
			if e.calls != want {
				t.Fatalf("enqueued %d, want %d", e.calls, want)
			}
		})
	}
}
