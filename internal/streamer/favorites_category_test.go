package streamer

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/quick"
)

const (
	filingHash  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	filingHash2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func mustFolder(t *testing.T, f *FavoritesStore, user int, name string, parent *int, hidden bool) int {
	t.Helper()
	fl, err := f.CreateFolder(context.Background(), user, name, parent, hidden)
	if err != nil {
		t.Fatalf("CreateFolder(%q): %v", name, err)
	}
	return fl.ID
}

func mustAddFiled(t *testing.T, f *FavoritesStore, a FavoriteAdd) bool {
	t.Helper()
	if a.UserID == 0 {
		a.UserID = 1
	}
	a.Reason = "manual"
	saved, err := f.AddFiled(context.Background(), a)
	if err != nil {
		t.Fatalf("AddFiled(%+v): %v", a, err)
	}
	return saved.FolderKept
}

// Two torrents may be called the same: saving one never replaces the other.
func TestAddFiled_KeepsAnotherTorrentOfTheSameName(t *testing.T) {
	f := newTestFavorites(t)
	ctx := context.Background()
	for i, tc := range []struct{ hash, want string }{
		{"", "Film"}, {filingHash, "Film"}, {strings.ToUpper(filingHash), "Film"},
		{filingHash2, "Film [bbbbbbbb]"}, {filingHash2, "Film [bbbbbbbb]"}, {"", "Film"},
	} {
		saved, err := f.AddFiled(ctx, FavoriteAdd{Name: "Film", InfoHash: tc.hash, UserID: 1})
		if err != nil || saved.Name != tc.want {
			t.Errorf("%d: saved %+v, %v, want %q", i, saved, err, tc.want)
		}
	}
	list, err := f.List(ctx, 1, false, true)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, fav := range list {
		got[fav.Name] = strings.ToLower(fav.InfoHash)
	}
	if len(got) != 2 || got["Film"] != filingHash || got["Film [bbbbbbbb]"] != filingHash2 {
		t.Errorf("favorites = %v", got)
	}
}

func TestAddNamed_NeverTakesAnotherTorrentsName(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	near := strings.Repeat("b", 8) + strings.Repeat("c", 32) // the same first letters as filingHash2
	for i, tc := range []struct{ name, hash, magnet, want string }{
		{"Film", "", "magnet:?xt=urn:btih:" + filingHash, "Film"}, // an old row: the hash is only in the magnet
		{"Film", filingHash2, "", "Film [bbbbbbbb]"},
		{"Film", near, "", "Film [" + near + "]"},
		{"Film", near, "", "Film [" + near + "]"},
		{"Film", filingHash, "", "Film"},
		{"Other", filingHash, "", "Other"},
		{"Other [bbbbbbbb]", filingHash, "", "Other [bbbbbbbb]"},
		{"Other [" + filingHash2 + "]", filingHash, "", "Other [" + filingHash2 + "]"},
		{"Other", filingHash2, "", "Other [" + filingHash2 + "] (2)"},
		{"Other", filingHash2, "", "Other [" + filingHash2 + "] (2)"},
		{"Other", "", "https://x.example/b.torrent", "Other (2)"}, // nobody could resolve it: not Other's magnet
		{"Other", "", "https://x.example/b.torrent", "Other (2)"},
		{"Link", filingHash, "https://x.example/c.torrent", "Link"},
		{"Link", filingHash2, "https://x.example/c.torrent", "Link [bbbbbbbb]"},
	} {
		got, err := f.AddNamed(ctx, FavoriteAdd{Name: tc.name, InfoHash: tc.hash, Magnet: tc.magnet, UserID: 1})
		if err != nil || got != tc.want {
			t.Errorf("%d: %q, %v, want %q", i, got, err, tc.want)
		}
	}
	if list, err := f.List(ctx, 1, false, true); err != nil || len(list) != 10 {
		t.Errorf("%d favorites, %v, want 10", len(list), err)
	}
	// The one that has the plain name goes: the other is still found under its own.
	if err := f.Remove(ctx, "Film", 1, false); err != nil {
		t.Fatal(err)
	}
	if got, err := f.AddNamed(ctx, FavoriteAdd{Name: "Film", InfoHash: filingHash2, UserID: 1}); err != nil || got != "Film [bbbbbbbb]" {
		t.Errorf("saved again as %q, %v", got, err)
	}
	b32 := base32.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xaa}, 20))
	if _, err := f.AddNamed(ctx, FavoriteAdd{Name: "Old", Magnet: "magnet:?xt=urn:btih:" + b32, UserID: 2}); err != nil {
		t.Fatal(err)
	}
	if list, err := f.List(ctx, 2, false, true); err != nil || len(list) != 1 || list[0].InfoHash != filingHash {
		t.Errorf("%+v, %v, want the hash the magnet has", list, err)
	}
	if err := f.Remove(ctx, "Link [bbbbbbbb]", 1, false); err != nil {
		t.Fatal(err)
	}
	if err := f.fillMagnet(ctx, "Old", filingHash2, "magnet:?x"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AddNamed(ctx, FavoriteAdd{Name: "Known", InfoHash: filingHash, UserID: 2}); err != nil {
		t.Fatal(err)
	}
	if err := f.fillMagnet(ctx, "Known", filingHash2, "magnet:?x"); err != nil {
		t.Fatal(err)
	}
	if list, err := f.List(ctx, 2, false, true); err != nil || len(list) != 2 || list[0].InfoHash != filingHash || list[1].InfoHash != filingHash {
		t.Errorf("recovery replaced a known torrent: %+v, %v", list, err)
	}
	for name, want := range map[string][]string{"Film [bbbbbbbb]": {"Film [bbbbbbbb]", "Other [" + filingHash2 + "] (2)"}, "Other (2)": {"Film [bbbbbbbb]", "Other (2)", "Other [" + filingHash2 + "] (2)"}, "Other": {"Film [bbbbbbbb]", "Other [" + filingHash2 + "] (2)"}} {
		got, err := f.NamesOfTorrent(ctx, 1, strings.ToUpper(filingHash2), name)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v, want %q", name, got, err, want)
		}
	}
}

// folderNameOf returns the name of the favorite's folder, "" for the root.
func folderNameOf(t *testing.T, f *FavoritesStore, user int, name string) string {
	t.Helper()
	list, err := f.List(context.Background(), user, false, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, fav := range list {
		if fav.Name != name {
			continue
		}
		if fav.FolderID == nil {
			return ""
		}
		fl, err := f.GetFolder(context.Background(), user, *fav.FolderID)
		if err != nil {
			t.Fatal(err)
		}
		return fl.Name
	}
	t.Fatalf("favorite %q not found", name)
	return ""
}

func wantFolder(t *testing.T, f *FavoritesStore, name, want string) {
	t.Helper()
	if got := folderNameOf(t, f, 1, name); got != want {
		t.Errorf("folder of %q = %q, want %q", name, got, want)
	}
}

func folderCount(t *testing.T, f *FavoritesStore, user int) int {
	t.Helper()
	l, err := f.ListFolders(context.Background(), user, true)
	if err != nil {
		t.Fatal(err)
	}
	return len(l)
}

func TestAddFiledUsesCategory(t *testing.T) {
	f := newTestFavorites(t)
	mustAddFiled(t, f, FavoriteAdd{Name: "a", Category: "Movies/HD"})
	mustAddFiled(t, f, FavoriteAdd{Name: "b", Category: "movies"})
	wantFolder(t, f, "a", "Movies")
	wantFolder(t, f, "b", "Movies")
	for _, c := range []string{"", "all", "5000", "Other/Misc", " / "} {
		mustAddFiled(t, f, FavoriteAdd{Name: "none" + c, Category: c})
		wantFolder(t, f, "none"+c, "")
	}
	if n := folderCount(t, f, 1); n != 1 {
		t.Errorf("folders = %d, want 1", n)
	}
}

func TestAddFiledNeverMovesExisting(t *testing.T) {
	f := newTestFavorites(t)
	box := mustFolder(t, f, 1, "Box", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "root"})
	mustAddFiled(t, f, FavoriteAdd{Name: "boxed", Folder: &FolderChoice{ID: &box}})
	for _, n := range []string{"root", "boxed"} {
		mustAddFiled(t, f, FavoriteAdd{Name: n, Category: "Movies", Magnet: "magnet:new"})
	}
	wantFolder(t, f, "root", "")
	wantFolder(t, f, "boxed", "Box")
	if !mustAddFiled(t, f, FavoriteAdd{Name: "root", Folder: &FolderChoice{ID: &box}}) {
		t.Error("an unapplied pick must be reported as kept")
	}
	if mustAddFiled(t, f, FavoriteAdd{Name: "boxed", Folder: &FolderChoice{ID: &box}}) {
		t.Error("a pick equal to the current folder is not kept")
	}
	if n := folderCount(t, f, 1); n != 1 {
		t.Errorf("re-adding created folders: %d", n)
	}
}

func TestAddFiledExplicitFolderSkipsCategory(t *testing.T) {
	f := newTestFavorites(t)
	box := mustFolder(t, f, 1, "Box", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "a", Category: "Movies", Folder: &FolderChoice{ID: &box}})
	mustAddFiled(t, f, FavoriteAdd{Name: "b", Category: "Movies", Folder: &FolderChoice{}})
	wantFolder(t, f, "a", "Box")
	wantFolder(t, f, "b", "")
	if n := folderCount(t, f, 1); n != 1 {
		t.Errorf("folders = %d, want only Box", n)
	}
}

func TestForeignFolderRefused(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	foreign := mustFolder(t, f, 2, "Theirs", nil, false)
	own := mustFolder(t, f, 1, "Mine", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "kept"})
	_, addErr := f.AddFiled(ctx, FavoriteAdd{Name: "x", UserID: 1, Folder: &FolderChoice{ID: &foreign}})
	_, moveErr := f.MoveFavorite(ctx, 1, FavoriteRef{Name: "kept"}, &foreign, false)
	_, createErr := f.CreateFolder(ctx, 1, "sub", &foreign, false)
	for op, err := range map[string]error{
		"add": addErr, "move": moveErr, "create": createErr,
		"move folder": f.MoveFolder(ctx, 1, own, &foreign),
	} {
		if !errors.Is(err, ErrFavoriteFolderNotFound) {
			t.Errorf("%s: err = %v", op, err)
		}
	}
	wantFolder(t, f, "kept", "")
	if list, _ := f.List(ctx, 1, false, true); len(list) != 1 {
		t.Errorf("refused add was written: %v", list)
	}
}

func TestAddFiledFollowsSibling(t *testing.T) {
	f := newTestFavorites(t)
	box := mustFolder(t, f, 1, "Box", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "card", InfoHash: filingHash, Folder: &FolderChoice{ID: &box}})
	mustAddFiled(t, f, FavoriteAdd{Name: "player", InfoHash: strings.ToUpper(filingHash), Category: "Movies"})
	wantFolder(t, f, "player", "Box")
	// Siblings in different folders: the most recently favorited one wins.
	newer, hash3 := mustFolder(t, f, 1, "Newer", nil, false), strings.Repeat("d", 40)
	mustAddFiled(t, f, FavoriteAdd{Name: "a old", InfoHash: hash3, Folder: &FolderChoice{ID: &box}})
	mustAddFiled(t, f, FavoriteAdd{Name: "b new", InfoHash: hash3, Folder: &FolderChoice{ID: &newer}})
	mustAddFiled(t, f, FavoriteAdd{Name: "c", InfoHash: hash3})
	wantFolder(t, f, "c", "Newer")

	mustAddFiled(t, f, FavoriteAdd{Name: "rooted", InfoHash: filingHash2})
	mustAddFiled(t, f, FavoriteAdd{Name: "rooted 2", InfoHash: filingHash2, Category: "Movies"})
	wantFolder(t, f, "rooted 2", "")
	// Name-only favorites (no hash) are unrelated to each other.
	mustAddFiled(t, f, FavoriteAdd{Name: "no hash", Folder: &FolderChoice{ID: &box}})
	mustAddFiled(t, f, FavoriteAdd{Name: "no hash 2"})
	wantFolder(t, f, "no hash 2", "")
	// Another user's folders never leak in.
	mustAddFiled(t, f, FavoriteAdd{Name: "player", InfoHash: filingHash, UserID: 2})
	if got := folderNameOf(t, f, 2, "player"); got != "" {
		t.Errorf("user 2 inherited %q", got)
	}
}

func TestCurtainKeepsVeiledFavorites(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	vault := mustFolder(t, f, 1, "Vault", nil, true)
	sub := mustFolder(t, f, 1, "Sub", &vault, false) // veiled by inheritance
	open := mustFolder(t, f, 1, "Open", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "secret", InfoHash: filingHash, Reveal: true, Folder: &FolderChoice{ID: &sub}})

	for _, n := range []string{"secret", "secret other name"} {
		if !mustAddFiled(t, f, FavoriteAdd{Name: n, InfoHash: filingHash, Folder: &FolderChoice{ID: &open}}) {
			t.Errorf("%q: pick must be reported as kept", n)
		}
		wantFolder(t, f, n, "Sub")
		if kept, err := f.MoveFavorite(ctx, 1, FavoriteRef{Name: n}, &open, false); err != nil || !kept {
			t.Errorf("move %q = %v, %v; want kept", n, kept, err)
		}
		if err := f.RemoveFavorite(ctx, FavoriteRef{Name: n}, 1, false, false); err != nil {
			t.Fatal(err)
		}
		wantFolder(t, f, n, "Sub") // still there
	}

	// Curtain open: everything applies.
	if mustAddFiled(t, f, FavoriteAdd{Name: "third", InfoHash: filingHash, Reveal: true, Folder: &FolderChoice{ID: &open}}) {
		t.Error("pick ignored with the curtain open")
	}
	mustAddFiled(t, f, FavoriteAdd{Name: "fourth", InfoHash: filingHash, Reveal: true})
	wantFolder(t, f, "fourth", "Sub") // a veiled sibling beats a newer visible one
	if kept, err := f.MoveFavorite(ctx, 1, FavoriteRef{Name: "secret"}, &open, true); err != nil || kept {
		t.Errorf("revealed move = %v, %v", kept, err)
	}
	wantFolder(t, f, "secret", "Open")
	if err := f.RemoveFavorite(ctx, FavoriteRef{Name: "fourth"}, 1, true, true); err != nil {
		t.Fatal(err)
	}
	if err := f.RemoveFavorite(ctx, FavoriteRef{Name: "secret"}, 1, false, false); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.List(ctx, 1, false, true); len(list) != 2 {
		t.Errorf("left = %v, want 2", list)
	}
	if kept, err := f.MoveFavorite(ctx, 1, FavoriteRef{Name: "missing"}, nil, false); err != nil || kept {
		t.Errorf("missing favorite = %v, %v", kept, err)
	}

	visible, err := f.ListFolders(ctx, 1, false)
	if err != nil || len(visible) != 1 || visible[0].Name != "Open" {
		t.Errorf("visible folders = %v, %v; want only Open", visible, err)
	}
}

func TestRemoveAllUsersRespectsEveryCurtain(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	vault := mustFolder(t, f, 2, "Vault", nil, true)
	mustAddFiled(t, f, FavoriteAdd{Name: "same", UserID: 1})
	mustAddFiled(t, f, FavoriteAdd{Name: "same", UserID: 2, Reveal: true, Folder: &FolderChoice{ID: &vault}})
	if err := f.RemoveFavorite(ctx, FavoriteRef{Name: "same"}, 1, true, false); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.List(ctx, 0, true, true); len(list) != 1 || list[0].UserID != 2 {
		t.Errorf("left = %+v, want only user 2's veiled favorite", list)
	}
}

func TestCategoryPrefersVeiledEquivalent(t *testing.T) {
	f := newTestFavorites(t)
	mustFolder(t, f, 1, "Adult", nil, false)
	mustFolder(t, f, 1, "XXX", nil, true)
	mustFolder(t, f, 1, "Movies", nil, false)
	mustFolder(t, f, 1, "movies", nil, true)
	mustFolder(t, f, 1, "Audio", nil, false)
	mustFolder(t, f, 1, "Music", nil, false)
	mustFolder(t, f, 1, "Console", nil, false)
	for cat, want := range map[string]string{"Adult": "XXX", "Movies": "movies", "Music": "Music", "Games": "Console"} {
		mustAddFiled(t, f, FavoriteAdd{Name: cat, Category: cat})
		wantFolder(t, f, cat, want)
	}
}

func TestKnownCategoryFallback(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	idx := 0
	download := func(user int, hash, category, source string) {
		idx++
		exec(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, category, source) VALUES(?, ?, ?, '', 0, 'n', '', ?, ?)`, user, hash, idx, category, source)
	}
	result := func(user int, hash, category string, incognito int) {
		exec(`INSERT INTO results(query, category, info_hash, user_id, incognito) VALUES('q', ?, ?, ?, ?)`, category, hash, user, incognito)
	}
	download(1, filingHash, "downloads/radarr", "arr")
	download(1, filingHash, "5000", "")
	download(2, filingHash, "Theirs", "")
	result(1, strings.ToUpper(filingHash), "TV/HD", 0)
	result(1, filingHash, "Secret", 1)
	mustAddFiled(t, f, FavoriteAdd{Name: "from history", InfoHash: filingHash})
	wantFolder(t, f, "from history", "TV")

	download(1, filingHash2, "Movies/HD", "")
	result(1, filingHash2, "TV", 0)
	mustAddFiled(t, f, FavoriteAdd{Name: "from downloads", InfoHash: filingHash2})
	wantFolder(t, f, "from downloads", "Movies")

	mustAddFiled(t, f, FavoriteAdd{Name: "unknown", InfoHash: strings.Repeat("c", 40)})
	wantFolder(t, f, "unknown", "")
}

func TestConcurrentFilingCreatesOneFolder(t *testing.T) {
	f := newTestFavorites(t)
	var wg sync.WaitGroup
	for i, cat := range []string{"Movies", "movies", "MOVIES", "Movies/HD"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.AddFiled(context.Background(), FavoriteAdd{Name: string(rune('a' + i)), UserID: 1, Category: cat}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := folderCount(t, f, 1); n != 1 {
		t.Errorf("folders = %d, want 1", n)
	}
}

func TestFolderFailureStillFavorites(t *testing.T) {
	f, ctx := newTestFavorites(t), context.Background()
	if _, err := f.db.ExecContext(ctx, `ALTER TABLE favorite_folders ADD CONSTRAINT filing_test CHECK (name <> 'Boom')`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.db.ExecContext(ctx, `ALTER TABLE favorite_folders DROP CONSTRAINT filing_test`) })
	mustAddFiled(t, f, FavoriteAdd{Name: "a", Category: "Boom"})
	wantFolder(t, f, "a", "")
}

func TestFilingNilStoreAndDeadContext(t *testing.T) {
	var none *FavoritesStore
	ctx := context.Background()
	if _, err := none.AddFiled(ctx, FavoriteAdd{}); err != nil {
		t.Error(err)
	}
	if _, err := none.MoveFavorite(ctx, 1, FavoriteRef{Name: "x"}, nil, false); err != nil {
		t.Error(err)
	}
	if err := none.RemoveFavorite(ctx, FavoriteRef{Name: "x"}, 1, false, false); err != nil {
		t.Error(err)
	}
	f := newTestFavorites(t)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.AddFiled(dead, FavoriteAdd{Name: "x", UserID: 1}); err == nil {
		t.Error("AddFiled on a dead context must fail")
	}
	if _, err := f.MoveFavorite(dead, 1, FavoriteRef{Name: "x"}, nil, false); err == nil {
		t.Error("MoveFavorite on a dead context must fail")
	}
}

func TestCategoryFolderNameProperties(t *testing.T) {
	clean := func(in string) bool {
		got := CategoryFolderName(in)
		return !strings.ContainsAny(got, "/\\\x00\n") && strings.TrimSpace(got) == got &&
			len([]rune(got)) <= maxCategoryFolderRunes && CategoryFolderName(got) == got
	}
	if err := quick.Check(clean, &quick.Config{MaxCount: 2000}); err != nil {
		t.Error(err)
	}
	if got := CategoryFolderName(strings.Repeat("é", 150)); len([]rune(got)) != maxCategoryFolderRunes {
		t.Errorf("long name kept %d runes", len([]rune(got)))
	}
}

// Between the listing and the write the name may pass to another torrent.
func TestFavoriteWritesCheckTheTorrentOfTheName(t *testing.T) {
	f, ctx := newTestFavorites(t), t.Context()
	box := mustFolder(t, f, 1, "Box", nil, false)
	mustAddFiled(t, f, FavoriteAdd{Name: "Movie", Magnet: "magnet:?xt=urn:btih:" + filingHash2})
	mustAddFiled(t, f, FavoriteAdd{Name: "untold"})
	stale := FavoriteRef{Name: "Movie", InfoHash: filingHash}
	if _, err := f.MoveFavorite(ctx, 1, stale, &box, false); !errors.Is(err, ErrFavoriteChanged) {
		t.Errorf("move: %v", err)
	}
	for _, everyone := range []bool{false, true} {
		if err := f.RemoveFavorite(ctx, stale, 1, everyone, false); !errors.Is(err, ErrFavoriteChanged) {
			t.Errorf("remove: %v", err)
		}
	}
	wantFolder(t, f, "Movie", "")
	for _, ref := range []FavoriteRef{{"Movie", strings.ToUpper(filingHash2)}, {"untold", filingHash}} {
		if _, err := f.MoveFavorite(ctx, 1, ref, &box, false); err != nil {
			t.Fatal(err)
		}
		wantFolder(t, f, ref.Name, "Box")
		for range 2 { // the second time it is gone already
			if err := f.RemoveFavorite(ctx, ref, 1, false, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if list, err := f.List(ctx, 1, false, true); err != nil || len(list) != 0 {
		t.Errorf("left %+v, %v", list, err)
	}
}

// The files of a favorite told apart by its hash go by the plain name on disk.
func TestNames_ProtectsTheFilesOfAFavoriteToldApart(t *testing.T) {
	f, ctx := newTestFavorites(t), t.Context()
	mustAddFiled(t, f, FavoriteAdd{Name: "Movie", InfoHash: filingHash})
	mustAddFiled(t, f, FavoriteAdd{Name: "Movie", InfoHash: filingHash2})
	mustAddFiled(t, f, FavoriteAdd{Name: "Other [0a0b0c0d]", InfoHash: filingHash}) // its own name
	if err := f.RemoveFavorite(ctx, FavoriteRef{Name: "Movie", InfoHash: filingHash}, 1, false, false); err != nil {
		t.Fatal(err)
	}
	s := NewForTesting()
	s.cfg.DataDir = t.TempDir()
	s.SetFavorites(f)
	for _, name := range []string{"Movie", "Other"} {
		if err := os.WriteFile(filepath.Join(s.cfg.DataDir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ClearAll(); err != nil {
		t.Fatal(err)
	}
	_, movie := os.Stat(filepath.Join(s.cfg.DataDir, "Movie"))
	_, other := os.Stat(filepath.Join(s.cfg.DataDir, "Other"))
	if movie != nil || !errors.Is(other, os.ErrNotExist) {
		t.Errorf("Movie: %v, Other: %v; want only Movie kept", movie, other)
	}
	if fav := s.favoriteLookup(); !fav("Movie") || fav("Other") {
		t.Error("the size cap tells it differently")
	}
	for name, want := range map[string]string{
		"Movie [" + filingHash[:8] + "]": "Movie", "Movie [" + filingHash + "]": "Movie", "Movie [" + filingHash + "] (2)": "Movie",
		"Movie": "", "Movie [ffffffff]": "",
	} {
		if got := plainName(name, filingHash); got != want {
			t.Errorf("plainName(%q) = %q, want %q", name, got, want)
		}
	}
}
