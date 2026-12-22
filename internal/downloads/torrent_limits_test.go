package downloads

import (
	"slices"
	"strings"
	"testing"
)

func wantLimits(t *testing.T, s *Store, down, up int64) {
	t.Helper()
	d, u, err := s.EffectiveLimits(t.Context(), strings.ToUpper(readdHash))
	if err != nil || d != down || u != up {
		t.Errorf("limits = %d %d, %v; want %d %d", d, u, err, down, up)
	}
}

// Nobody may slow a shared torrent down for somebody else.
func TestTheLoosestOwnerLimitsASharedTorrent(t *testing.T) {
	s := newTestStore(t)
	add := func(user int, down, up *int64) *Download {
		p := addReq(0, 1)
		p.UserID, p.DownLimit, p.UpLimit = user, down, up
		return mustAddParams(t, s, p).Rows[0]
	}
	wantLimits(t, s, 0, 0)
	add(1, new(int64(100)), new(int64(10)))
	wantLimits(t, s, 100, 10)
	add(2, new(int64(300)), new(int64(0)))
	wantLimits(t, s, 300, 0)
	third := add(3, nil, new(int64(20)))
	wantLimits(t, s, 0, 0)
	for _, id := range []int{third.ID, third.ID + 1} {
		if _, err := s.SetArchivedScoped(t.Context(), 3, id, false, true); err != nil {
			t.Fatal(err)
		}
	}
	wantLimits(t, s, 300, 0)
}

func TestLimitsHookSeesEveryChangeOfOwners(t *testing.T) {
	s := newTestStore(t)
	var seen []string
	s.OnLimitsChange(func(hash string) {
		down, _, err := s.EffectiveLimits(t.Context(), hash)
		if err != nil {
			t.Error(err)
		}
		seen = append(seen, map[int64]string{0: "none", 100: "limited"}[down])
	})
	p := addReq(0)
	p.DownLimit = new(int64(100))
	mustAddParams(t, s, p)
	p.UserID, p.DownLimit = 2, nil
	other := mustAddParams(t, s, p).Rows[0]
	for _, archived := range []bool{true, false} {
		if _, err := s.SetArchivedScoped(t.Context(), 2, other.ID, false, archived); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Delete(t.Context(), 2, other.ID); err != nil {
		t.Fatal(err)
	}
	if want := []string{"limited", "none", "limited", "none", "limited"}; !slices.Equal(seen, want) {
		t.Fatalf("hook saw %v, want %v", seen, want)
	}
}

func TestLimitsHookSeesRowsWrittenByOthers(t *testing.T) {
	s := newTestStore(t)
	var seen []string
	s.OnLimitsChange(func(hash string) { seen = append(seen, hash) })
	linked := Download{UserID: 1, InfoHash: strings.ToUpper(readdHash), Magnet: "m", FilePath: "/x"}
	for range 2 { // new, then converted
		if _, err := s.CreateLinked(t.Context(), linked, "/x", 1); err != nil {
			t.Fatal(err)
		}
	}
	linked.FileIndex = 1
	for range 2 { // new, then found
		if _, err := s.CreateSeedingFromFile(t.Context(), linked); err != nil {
			t.Fatal(err)
		}
	}
	row, err := s.GetByKey(t.Context(), 1, readdHash, 1)
	if err != nil {
		t.Fatal(err)
	}
	s.RowLimitsChanged(t.Context(), 1, row.ID)
	s.RowLimitsChanged(t.Context(), 2, row.ID) // not theirs
	if want := []string{readdHash, readdHash, readdHash, readdHash}; !slices.Equal(seen, want) {
		t.Fatalf("hook saw %v", seen)
	}
}
