package publicationseed

import (
	"context"
	"errors"
	"testing"
)

// A request can wait for days (mount down, metadata missing): the owner is
// asked about again before anything is linked or seeded.
func TestTickAsksThePolicyBeforeSeeding(t *testing.T) {
	cases := map[string]struct {
		allowed bool
		err     error
		rows    int
		reason  error
	}{
		"allowed": {allowed: true, rows: 1},
		"revoked": {reason: errNotAllowed},
		"unknown": {err: errors.New("database away"), reason: errPermissionUnknown},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := driveCopy(t, 5)
			r, in, dl, sd := newFakes()
			sd.files = 1
			in.pending = []Candidate{candidate(root)}
			var asked []int64
			r.Allowed = func(_ context.Context, owner int64) (bool, error) {
				asked = append(asked, owner)
				return tc.allowed, tc.err
			}
			r.Tick(context.Background())
			r.wg.Wait()
			if len(asked) != 1 || asked[0] != in.pending[0].OwnerID {
				t.Fatalf("asked = %v, want the owner once", asked)
			}
			if len(dl.created) != tc.rows {
				t.Fatalf("rows created = %d, want %d", len(dl.created), tc.rows)
			}
			want := ""
			if tc.reason != nil {
				want = tc.reason.Error()
			}
			if got := in.errs["pub-1"]; got != want {
				t.Fatalf("seed error = %q, want %q", got, want)
			}
		})
	}
}
