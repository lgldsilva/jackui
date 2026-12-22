package downloads

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every way in stores the hash in lower case, however it was asked for.
func TestInfoHashIsStoredInLowerCase(t *testing.T) {
	s := newTestStore(t)
	upper := strings.ToUpper(testHashHex)
	base := Download{UserID: 1, InfoHash: upper, Name: "n", Magnet: "m", FilePath: "/x/f"}
	at := func(file int) Download { d := base; d.FileIndex = file; return d }
	res, err := s.Add(t.Context(), AddParams{UserID: 1, InfoHash: upper, Name: "n", Magnet: "m", Files: []AddFile{{Index: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.Create(t.Context(), at(0))
	if err != nil {
		t.Fatal(err)
	}
	linked, err := s.CreateLinked(t.Context(), at(1), "/x/linked", 5)
	if err != nil {
		t.Fatal(err)
	}
	seeding, err := s.CreateSeedingFromFile(t.Context(), at(3))
	if err != nil {
		t.Fatal(err)
	}
	watch := base
	watch.UserID = 2
	watched, _, err := s.EnqueueWatched(t.Context(), watch, WatchOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]*Download{"create": created, "batch": res.Rows[0], "linked": linked, "seeding": seeding, "watched": watched} {
		if d.InfoHash != testHashHex {
			t.Errorf("%s: info hash = %q", name, d.InfoHash)
		}
	}
}

// A row from before that rule is still the same download.
func TestUpperCaseRowIsFoundAgain(t *testing.T) {
	s := newTestStore(t)
	upper := strings.ToUpper(testHashHex)
	first, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: testHashHex, Name: "n", Magnet: "m", Category: "films"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET info_hash = ?`, upper); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{upper, testHashHex} {
		d := Download{UserID: 1, InfoHash: hash, Name: "n", Magnet: "m"}
		again, err := s.Create(t.Context(), d)
		if err != nil || again.ID != first.ID {
			t.Errorf("create %s = %+v, %v; want row %d", hash, again, err, first.ID)
		}
		if linked, err := s.CreateLinked(t.Context(), d, "/x/linked", 5); err != nil || linked.ID != first.ID {
			t.Errorf("link %s = %+v, %v; want row %d", hash, linked, err, first.ID)
		}
		if row, inserted, err := s.EnqueueWatched(t.Context(), d, WatchOptions{}, nil); err != nil || inserted || row.ID != first.ID {
			t.Errorf("watch %s = %+v, %v; want row %d", hash, row, err, first.ID)
		}
		d.FileIndex = 4
		if seed, err := s.CreateSeedingFromFile(t.Context(), Download{UserID: 1, InfoHash: hash, Magnet: "m", FilePath: "/f"}); err != nil || seed.ID != first.ID {
			t.Errorf("seed %s = %+v, %v; want row %d", hash, seed, err, first.ID)
		}
	}
	other, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: upper, FileIndex: 1, Name: "n", Magnet: "m"})
	if err != nil || other.Category != "films" {
		t.Errorf("another file = %+v, %v; want the torrent's category", other, err)
	}
}

// mixedRows is a torrent downloaded before hashes were lowered (two files) that
// got one more file since.
func mixedRows(t *testing.T, s *Store) (upper string, ids []int) {
	t.Helper()
	upper = strings.ToUpper(testHashHex)
	for i := range 3 {
		d, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: testHashHex, FileIndex: i, Name: "n", Magnet: "m", Category: "c"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET info_hash = ? WHERE file_index < 2`, upper); err != nil {
		t.Fatal(err)
	}
	return upper, ids
}

func setRows(t *testing.T, s *Store, set string) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), "UPDATE downloads SET "+set); err != nil {
		t.Fatal(err)
	}
}

func TestMixedSpellingsAreOneTorrent(t *testing.T) {
	s := newTestStore(t)
	upper, ids := mixedRows(t, s)
	ctx := t.Context()
	rows, err := s.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if g := GroupRows(rows); len(g) != 1 || len(g[0].Members) != 3 {
		t.Errorf("groups = %+v, want one of 3", g)
	}
	// Rows built by hand, not read from the store.
	a, b := Download{UserID: 1, InfoHash: upper}, Download{UserID: 1, InfoHash: testHashHex}
	if grpKeyOf(a) != grpKeyOf(b) || stateKeyOf(a) != stateKeyOf(b) {
		t.Error("the group and state keys must not depend on the spelling")
	}
	if got := groupArchivedByHash([]Download{a, b}); len(got) != 1 {
		t.Errorf("archived groups = %d, want 1", len(got))
	}
	for _, hash := range []string{upper, testHashHex} {
		if got, err := s.WantedRowsByHash(ctx, 1, hash); err != nil || len(got) != 3 {
			t.Errorf("%s: wanted rows = %d, %v; want 3", hash, len(got), err)
		}
		for _, id := range []int{ids[0], ids[2]} {
			if live, err := s.OtherLiveRow(ctx, hash, id); err != nil || !live {
				t.Errorf("%s: other live row than %d = %v, %v", hash, id, live, err)
			}
			if needed, err := s.TorrentNeeded(ctx, hash, id, false); err != nil || !needed {
				t.Errorf("%s: needed without %d = %v, %v", hash, id, needed, err)
			}
		}
		if owners, err := s.HashOwnerIDs(ctx, hash); err != nil || !owners[1] {
			t.Errorf("%s: owners = %v, %v", hash, owners, err)
		}
		if got, err := s.ListTouching(ctx, 1<<30, Download{InfoHash: hash}); err != nil || len(got) != 3 {
			t.Errorf("%s: touching = %d, %v; want 3", hash, len(got), err)
		}
	}
	if set, err := s.HashSetForUser(ctx, 1, false); err != nil || len(set) != 1 || !set[testHashHex] {
		t.Errorf("hash set = %v, %v; want the lower-case one", set, err)
	}

	setRows(t, s, "status='completed', file_path='/x/' || file_index, archived_at=NULL")
	for _, hash := range []string{upper, testHashHex} {
		for i, id := range ids {
			if other, err := s.OtherCompletedRowExcept(ctx, hash, []int64{int64(id)}); err != nil || !other {
				t.Errorf("%s: another completed row than %d = %v, %v", hash, id, other, err)
			}
			for _, user := range []int{1, -1} {
				if p, err := s.GetCompletedPath(ctx, hash, i, user); err != nil || p == "" {
					t.Errorf("%s: path of file %d for %d = %q, %v", hash, i, user, p, err)
				}
			}
		}
		for _, user := range []int{1, -1} {
			if paths, err := s.GetCompletedPathsRel(ctx, hash, []string{"a", "b", "c"}, user); err != nil || len(paths) != 3 {
				t.Errorf("%s: layout for %d = %v, %v", hash, user, paths, err)
			}
		}
	}
	if d, err := s.Get(ctx, 1, ids[0]); err != nil || d.InfoHash != testHashHex {
		t.Errorf("read back = %+v, %v; want the lower-case hash", d, err)
	} else if ok, err := s.RequestLocalSeed(ctx, d); err != nil || !ok {
		t.Errorf("seed request on an old row = %v, %v", ok, err)
	}
	if err := s.StopSeedByInfoHash(ctx, 1, testHashHex); err != nil {
		t.Fatal(err)
	}
	if live, err := s.OtherLiveRow(ctx, testHashHex, 0); err != nil || live {
		t.Errorf("after the stop, live = %v, %v", live, err)
	}
	if got, _ := s.ListAll(ctx); len(got) != 3 || got[0].SeedStoppedAt == nil || got[2].SeedStoppedAt == nil {
		t.Error("a stop reaches every row of the torrent")
	}
	// Another old torrent, which sorts between the two spellings byte by byte.
	between := strings.Replace(upper, "A", "B", 1)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
	 VALUES (1, ?, 0, '', 1, 'n', 'm', 'completed')`, between); err != nil {
		t.Fatal(err)
	}
	setRows(t, s, "archived_at=now()")
	brief, err := s.ListArchivedBrief(ctx)
	if err != nil || len(groupArchivedByHash(brief)) != 2 {
		t.Errorf("archived = %+v, %v; want two torrents", brief, err)
	}
}

// A torrent is not finished while a file added under the other spelling waits,
// and archiving one file does not stop the others.
func TestMixedSpellingsCompleteAndArchiveTogether(t *testing.T) {
	s := dlwNewStore(t)
	w := dlwNewWorker(t, s, t.TempDir(), t.TempDir())
	_, ids := mixedRows(t, s)
	setRows(t, s, "status='downloading' WHERE file_index < 2")
	rows, err := s.ListAll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g := GroupRows(rows[:2])[0]
	state := groupState{tracked: map[int]*trackedDL{}, hasTracked: true}
	for _, id := range ids[:2] {
		state.tracked[id] = &trackedDL{id: id, userID: 1, whole: &fakeWhole{completed: 4, length: 4}}
	}
	if w.groupCompletionEligible(g, state) {
		t.Error("eligible while the third file is queued")
	}
	if !w.otherRowNeeds(rows[0]) || !w.otherRowNeeds(rows[2]) {
		t.Error("archiving one file must not stop the torrent the others need")
	}
	if err := s.Delete(t.Context(), 1, ids[2]); err != nil {
		t.Fatal(err)
	}
	if !w.groupCompletionEligible(g, state) {
		t.Error("not eligible once every file is here")
	}
}

// Whole-torrent rows are found under either spelling too.
func TestUpperCaseWholeRowResolves(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: testHashHex, FileIndex: FileIndexWholeTorrent, Name: "pack", Magnet: "m"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET info_hash=upper(info_hash), status='completed', file_path=?`, dir); err != nil {
		t.Fatal(err)
	}
	for _, user := range []int{1, -1} {
		if p, err := s.GetCompletedPathRel(t.Context(), testHashHex, 0, "pack/a.mkv", user); err != nil || p == "" {
			t.Errorf("user %d: %q, %v", user, p, err)
		}
	}
}

// The hash is among what the index looks up, not filtered afterwards.
var hashIndexed = regexp.MustCompile(`Index Cond: .*info_hash`)

// Finding both spellings does not read the whole table.
func TestHashSpellingsUseTheIndex(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
	 SELECT 1, md5(i::text) || left(md5(i::text), 8), 0, '', 1, 'n', 'm', 'completed' FROM generate_series(1, 20000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `ANALYZE downloads`); err != nil {
		t.Fatal(err)
	}
	lower, upper := hashSpellings(testHashHex)
	for name, q := range map[string][]any{
		sqlOtherLiveRow:      {lower, upper, 1, "a", "b", "c", "d"},
		sqlTorrentNeeded:     {lower, upper, 1, "a", "b", "c", true, "d"},
		sqlOtherCompletedRow: {lower, upper, []int64{1}, StatusCompleted},
		sqlHashOwners:        {lower, upper},
		sqlByKey:             {1, lower, upper, 0},
		sqlEffectiveLimits:   {lower, upper, lower},
		sqlAnyRow:            {1, lower, upper},
		sqlLockForAdd:        {1, lower, upper, false, "a"},
		sqlCompletedPathAny:  {lower, upper, 0},
		sqlCompletedRowsAny:  {lower, upper},
	} {
		rows, err := s.db.QueryContext(t.Context(), "EXPLAIN "+name, q...)
		if err != nil {
			t.Fatal(err)
		}
		plan := ""
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan += line + "\n"
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil || strings.Contains(plan, "Seq Scan") || !hashIndexed.MatchString(plan) {
			t.Errorf("%s\n%s%v", name, plan, err)
		}
	}
}

// An overtaken torrent gives up its place, and takes the next one, as a whole.
func TestQueueTopMovesMixedSpellingsTogether(t *testing.T) {
	s := newTestStore(t)
	_, ids := mixedRows(t, s)
	setRows(t, s, "queued_since = now() - interval '9 minutes' + file_index * interval '1 minute'")
	next := Download{UserID: 1, InfoHash: strings.Repeat("b", 40), Name: "n", Magnet: "m"}
	if _, err := s.Create(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(t.Context(), AddParams{UserID: 1, InfoHash: strings.Repeat("c", 40), Magnet: "m", Files: WholeTorrent(), QueueTop: true}); err != nil {
		t.Fatal(err)
	}
	var places, before int
	if err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(DISTINCT queued_since),
		COUNT(*) FILTER (WHERE queued_since < (SELECT queued_since FROM downloads WHERE info_hash=?))
		FROM downloads WHERE id = ANY(?)`, next.InfoHash, ids).Scan(&places, &before); err != nil {
		t.Fatal(err)
	}
	if places != 1 || before != 3 {
		t.Errorf("the torrent waits at %d places, %d of its 3 files before the next torrent", places, before)
	}
}
