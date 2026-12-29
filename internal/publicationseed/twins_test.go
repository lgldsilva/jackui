package publicationseed

import (
	"context"
	"reflect"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// Only a whole pack its owner still seeds may run its replacement .torrent.
func TestTickRunsTheTwinsOfLiveSeedsOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fakeIntents)
		want   bool
	}{
		"seeding":        {func(*fakeIntents) {}, true},
		"file archived":  {func(in *fakeIntents) { in.links[0].Archived = true }, false},
		"file withdrawn": {func(in *fakeIntents) { in.links[0].Requested = false }, false},
		"grant lost":     {func(in *fakeIntents) { in.links[0].NoGrant = true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, in, _, sd := linkedPack(t)
			sd.relocated[hashOf(t)] = true
			tc.change(in)
			owner := in.links[0].OwnerID
			r.Tick(context.Background())
			r.wg.Wait()
			want := map[metainfo.Hash][]int64{}
			if tc.want {
				want[hashOf(t)] = []int64{owner}
			}
			if len(sd.twins) != 1 || !reflect.DeepEqual(sd.twins[0], want) {
				t.Errorf("twins = %v, want %v", sd.twins, want)
			}
		})
	}
}
