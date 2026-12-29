package downloads

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestTorrentRows(t *testing.T) {
	s, ctx := newTestStore(t), context.Background()
	add := func(user int, hash string, index int, status string) int {
		d, err := s.Create(ctx, Download{UserID: user, InfoHash: hash, FileIndex: index, Magnet: "m"})
		if err == nil {
			err = s.SetStatus(ctx, user, d.ID, status)
		}
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	pack, film := strings.Repeat("ab", 20), strings.Repeat("cd", 20)
	done, running := add(1, pack, 0, StatusCompleted), add(1, pack, 1, StatusDownloading)
	old, archived := add(1, pack, 2, StatusPaused), add(1, pack, 3, StatusCompleted)
	seed := add(1, pack, 4, StatusCompleted)
	theirs, other := add(2, pack, 0, StatusCompleted), add(1, film, 0, StatusCompleted)
	for _, q := range []struct {
		sql string
		id  int
	}{
		{`UPDATE downloads SET info_hash=upper(info_hash) WHERE id=$1`, old}, // from before hashes were stored in lower case
		{`UPDATE downloads SET archived_at=now() WHERE id=$1`, archived},
		{`UPDATE downloads SET keep_seeding=true WHERE id=$1`, seed},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.id); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		ids, want []int
		left      int
	}{
		"every state":             {[]int{done}, []int{done, running, old}, 1},
		"by the old spelling":     {[]int{old}, []int{done, running, old}, 1},
		"from the archive":        {[]int{archived}, []int{done, running, old, archived}, 0},
		"several":                 {[]int{running, other}, []int{done, running, old, other}, 1},
		"a publication's seed":    {[]int{seed}, []int{done, running, old, seed}, 1},
		"another user's, unknown": {[]int{theirs, 999999}, nil, 0},
		"nothing asked, no query": {nil, nil, 0},
	} {
		rows, left, err := s.TorrentRows(ctx, 1, tc.ids)
		got := idsOf(rows)
		if err != nil || !slices.Equal(got, tc.want) || left != tc.left {
			t.Errorf("%s: %v %v, %d archived left; want %v, %d", name, got, err, left, tc.want, tc.left)
		}
	}
}
