package streamer

import (
	"context"
	"database/sql"
	"encoding/base32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

const day = 24 * time.Hour

// ttlFixture is an offline Streamer with a 30-day TTL over a real database.
type ttlFixture struct {
	t    *testing.T
	s    *Streamer
	db   *sql.DB
	dir  string
	now  time.Time
	seed byte
}

func newTTLFixture(t *testing.T) *ttlFixture {
	t.Helper()
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 1, 2)
	dir := t.TempDir()
	s, err := NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.client.Close() })
	s.SetCacheHolds(NewCacheHolds(db), false)
	s.SetCacheTTL(30, false)
	return &ttlFixture{t: t, s: s, db: db, dir: dir, now: time.Now()}
}

func (f *ttlFixture) sql(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

// metainfo stores the .torrent of a new torrent called name.
func (f *ttlFixture) metainfo(name string) (*metainfo.MetaInfo, string) {
	f.t.Helper()
	f.seed++
	piece := metainfo.HashBytes([]byte{f.seed})
	raw, err := bencode.Marshal(metainfo.Info{Name: name, PieceLength: 1 << 14, Length: 1, Pieces: piece[:]})
	if err != nil {
		f.t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	return mi, mi.HashInfoBytes().HexString()
}

func (f *ttlFixture) torrent(name string) string {
	f.t.Helper()
	mi, hash := f.metainfo(name)
	out, err := os.Create(filepath.Join(f.s.metainfoDir, hash+".torrent"))
	if err != nil {
		f.t.Fatal(err)
	}
	defer out.Close()
	if err := mi.Write(out); err != nil {
		f.t.Fatal(err)
	}
	return hash
}

func (f *ttlFixture) file(name string, age time.Duration) {
	f.t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, make([]byte, 4096), 0o600); err != nil {
		f.t.Fatal(err)
	}
	at := f.now.Add(-age)
	if err := os.Chtimes(p, at, at); err != nil {
		f.t.Fatal(err)
	}
}

// entry is a cached torrent last used age ago.
func (f *ttlFixture) entry(name string, age time.Duration) string {
	f.file(name, age)
	return f.torrent(strings.TrimSuffix(name, partSuffix))
}

func (f *ttlFixture) want(name string, kept bool) {
	f.t.Helper()
	if _, err := os.Lstat(filepath.Join(f.dir, name)); (err == nil) != kept {
		f.t.Errorf("%s: kept = %v, want %v", name, err == nil, kept)
	}
}

func TestCacheTTL_RemovesOnlyWhatIsStaleAndKnown(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 31*day)
	f.entry("half.mkv.part", 31*day)
	f.entry("recent.mkv", 29*day)
	f.file("local-cache", 90*day) // no torrent of that name
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", false)
	f.want("half.mkv.part", false)
	f.want("recent.mkv", true)
	f.want("local-cache", true)
	st, err := f.s.Stats()
	if err != nil || st.EvictedCount != 2 || st.ExpiryBlocked != "" {
		t.Fatalf("stats = %+v, %v", st, err)
	}
	f.s.emptyExpired()
	f.want(expiredDir, false)
}

func TestCacheTTL_OffRemovesNothing(t *testing.T) {
	for name, off := range map[string]func(*ttlFixture){
		"zero days":          func(f *ttlFixture) { f.s.SetCacheTTL(0, true) },
		"negative":           func(f *ttlFixture) { f.s.SetCacheTTL(-1, true) },
		"no holds":           func(f *ttlFixture) { f.s.SetCacheHolds(NewCacheHolds(nil), false) },
		"downloads in cache": func(f *ttlFixture) { f.s.SetCacheHolds(NewCacheHolds(f.db), true) },
		"database down":      func(f *ttlFixture) { _ = f.db.Close() },
		"unreadable cache":   func(f *ttlFixture) { f.s.cfg.DataDir = filepath.Join(f.dir, "old.mkv") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			f.entry("old.mkv", 90*day)
			off(f)
			f.s.expireStaleCache(f.now)
			f.want("old.mkv", true)
		})
	}
	var none *Streamer
	none.SetCacheTTL(1, false)
}

func TestCacheTTL_ReportsDownloadsInCache(t *testing.T) {
	f := newTTLFixture(t)
	f.s.SetCacheHolds(NewCacheHolds(f.db), true)
	if st, _ := f.s.Stats(); st.ExpiryBlocked != ExpiryBlockedDownloads {
		t.Errorf("blocked = %q", st.ExpiryBlocked)
	}
	f.s.SetCacheTTL(0, false)
	if st, _ := f.s.Stats(); st.ExpiryBlocked != "" {
		t.Errorf("blocked with the TTL off = %q", st.ExpiryBlocked)
	}
}

func TestCacheTTL_DatabaseHolds(t *testing.T) {
	intent := `INSERT INTO publication_intents (id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,
		destination_id,target_account_id,content_size,content_digest_algorithm,content_digest,state,revision)
		VALUES ('i','k',1,'n','torrent/'||$1||'/0','a','v','d','acct',1,'sha256',repeat('a',64),'staged',1)`
	download := `INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status) VALUES (1,$1,0,'',1,$2,'m',$3)`
	for name, hold := range map[string]func(f *ttlFixture, hash string){
		"paused download":  func(f *ttlFixture, h string) { f.sql(download, strings.ToUpper(h), "x", "paused") },
		"failed download":  func(f *ttlFixture, h string) { f.sql(download, h, "x", "failed") },
		"download by name": func(f *ttlFixture, _ string) { f.sql(download, strings.Repeat("f", 40), "old.mkv", "completed") },
		"seed not resumed": func(f *ttlFixture, h string) { f.sql(`INSERT INTO seeds(info_hash,magnet) VALUES ($1,'m')`, h) },
		"seed goal":        func(f *ttlFixture, h string) { f.sql(`INSERT INTO seed_goals(user_id,info_hash) VALUES (1,$1)`, h) },
		"publication":      func(f *ttlFixture, h string) { f.sql(intent, h) },
		"played by library": func(f *ttlFixture, h string) {
			f.sql(`INSERT INTO library(user_id,info_hash,magnet,name) VALUES (1,$1,'m','n')`, h)
		},
		"move of the entry":  func(f *ttlFixture, _ string) { f.move(filepath.Join(f.dir, "old.mkv"), "/bulk/x") },
		"move from inside":   func(f *ttlFixture, _ string) { f.move("/x", filepath.Join(f.dir, "old.mkv", "a", "b")) },
		"favorite hash":      func(f *ttlFixture, h string) { f.favorite("Other", strings.ToUpper(h), "") },
		"favorite magnet":    func(f *ttlFixture, h string) { f.favorite("Other", "", "magnet:?xt=urn:btih:"+h) },
		"favorite base32":    func(f *ttlFixture, h string) { f.favorite("Other", "", "magnet:?xt=urn:btih:"+b32(h)) },
		"favorite name":      func(f *ttlFixture, _ string) { f.favorite("old.mkv", "", "") },
		"favorite title":     func(f *ttlFixture, _ string) { f.favorite("OLD mkv", "", "http://indexer/dl") },
		"favorite, bad hash": func(f *ttlFixture, _ string) { f.favorite("Old MKV", strings.Repeat("e", 40), "") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			hash := f.entry("old.mkv", 90*day)
			f.entry("free.mkv", 90*day)
			hold(f, hash)
			f.s.expireStaleCache(f.now)
			f.want("old.mkv", true)
			f.want("free.mkv", false) // the pass did run
		})
	}
}

func b32(hash string) string {
	h := metainfo.NewHashFromHex(hash)
	return base32.StdEncoding.EncodeToString(h[:])
}

func (f *ttlFixture) move(src, dst string) {
	f.sql(`INSERT INTO pending_transfers(kind,src,dst) VALUES ('promote',$1,$2)`, src, dst)
}

func (f *ttlFixture) favorite(name, hash, magnet string) {
	f.sql(`INSERT INTO favorites(name,info_hash,magnet,user_id) VALUES ($1,NULLIF($2,''),$3,2)`, name, hash, magnet)
}

func TestCacheTTL_ReleasedHoldsExpire(t *testing.T) {
	f := newTTLFixture(t)
	played, favorite := f.entry("played.mkv", 90*day), f.entry("fav.mkv", 90*day)
	f.sql(`INSERT INTO library(user_id,info_hash,magnet,name,last_played_at) VALUES (1,$1,'m','n',now()-interval '31 days')`, played)
	f.favorite("fav.mkv", favorite, "")
	f.favorite("a link nobody can tell apart", "", "http://indexer/dl/1") // irrelevant once favourites expire
	f.s.SetCacheTTL(30, true)
	f.s.expireStaleCache(f.now)
	f.want("played.mkv", false)
	f.want("fav.mkv", false)
}

// A favourite saved from a dead indexer link has a search title and no hash:
// any entry could be it, so nothing expires and the cache page says why.
func TestCacheTTL_UnidentifiedFavoriteSuspendsExpiry(t *testing.T) {
	for _, title := range []string{"[Tracker] Título traduzido", "???"} {
		t.Run(title, func(t *testing.T) {
			f := newTTLFixture(t)
			f.entry("old.mkv", 90*day)
			f.favorite(title, "", "http://indexer/dl/1")
			f.s.expireStaleCache(f.now)
			f.want("old.mkv", true)
			if st, _ := f.s.Stats(); st.ExpiryBlocked != ExpiryBlockedFavorites || st.ExpiryBlockedBy != 1 {
				t.Errorf("blocked = %q by %d", st.ExpiryBlocked, st.ExpiryBlockedBy)
			}
		})
	}
}

// Releases sharing a name share the entry: one that is held keeps it.
func TestCacheTTL_SameNameOtherTorrent(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	for range 3 {
		f.torrent("old.mkv")
	}
	f.sql(`INSERT INTO seeds(info_hash,magnet) VALUES ($1,'m')`, f.torrent("old.mkv"))
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", true)
}

// The app knows a v2-only torrent by its truncated v2 hash, which names its
// .torrent; the v1 hash of the same info is another one.
func TestCacheTTL_V2OnlyTorrentIsHeldByItsOwnHash(t *testing.T) {
	f := newTTLFixture(t)
	v1 := f.entry("old.mkv", 90*day)
	v2 := strings.Repeat("ab", 20)
	if err := os.Rename(filepath.Join(f.s.metainfoDir, v1+".torrent"), filepath.Join(f.s.metainfoDir, v2+".torrent")); err != nil {
		t.Fatal(err)
	}
	f.favorite("Search title", v2, "")
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", true)
}

// Turning the TTL off, or favourites back on, stops the pass already running.
func TestCacheTTL_ChangedDuringThePass(t *testing.T) {
	for name, change := range map[string]func(*Streamer){
		"off":            func(s *Streamer) { s.SetCacheTTL(0, false) },
		"same setting":   func(s *Streamer) { s.SetCacheTTL(30, false) },
		"holds replaced": func(s *Streamer) { s.SetCacheHolds(nil, false) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			f.entry("old.mkv", 90*day)
			f.s.measureEntry = func(p string) (int64, time.Time, error) {
				change(f.s)
				return dirSizeAndMTime(p)
			}
			f.s.expireStaleCache(f.now)
			f.want("old.mkv", name != "same setting")
		})
	}
}

func TestCacheTTL_ForgetsOldUsesAndOldNotice(t *testing.T) {
	f := newTTLFixture(t)
	f.s.ttl.unidentified = 3
	f.s.ttl.dropped = map[string]time.Time{"old": f.now.Add(-3 * time.Hour), "new": f.now}
	f.s.expiryTick(f.now)
	f.s.expireStaleCache(f.now) // no candidate: nothing is suspended
	if _, ok := f.s.ttl.dropped["new"]; !ok || len(f.s.ttl.dropped) != 1 {
		t.Errorf("dropped = %v", f.s.ttl.dropped)
	}
	if reason, _ := f.s.expiryBlock(); reason != "" {
		t.Errorf("blocked = %q", reason)
	}
}

// The recheck under the gate: what changed since the walk.
func TestCacheTTL_UsedSinceTheWalk(t *testing.T) {
	for name, use := range map[string]func(f *ttlFixture, hash string){
		"untouched": func(*ttlFixture, string) {},
		"waiting for metadata": func(f *ttlFixture, h string) {
			f.s.beginAddWait(metainfo.NewHashFromHex(h))
		},
		"open with no .torrent yet": func(f *ttlFixture, _ string) {
			mi, _ := f.metainfo("old.mkv")
			spec := torrent.TorrentSpecFromMetaInfo(mi)
			// Its files elsewhere: the client would check the fake one and rename it.
			spec.Storage = storage.NewFile(f.t.TempDir())
			if _, _, err := f.s.client.AddTorrentSpec(spec); err != nil {
				f.t.Fatal(err)
			}
		},
		"download registered": func(f *ttlFixture, _ string) { f.s.RegisterDownload("old.mkv") },
		"played and stopped, stamped": func(f *ttlFixture, _ string) {
			f.s.applyAccessStamps([]accessStamp{{"old.mkv", f.now}})
		},
		"played and stopped, not stamped yet": func(f *ttlFixture, _ string) {
			f.s.ttl.dropped = map[string]time.Time{"old.mkv": f.now}
		},
		"gone": func(f *ttlFixture, _ string) { _ = os.Remove(filepath.Join(f.dir, "old.mkv")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			hash := f.entry("old.mkv", 90*day)
			victim := staleEntry{CacheEntry{Path: "old.mkv"}, []string{hash}}
			use(f, hash)
			f.s.moveExpired([]staleEntry{victim}, f.now.Add(-30*day))
			f.want("old.mkv", name != "untouched" && name != "gone")
		})
	}
}

func TestCacheTTL_WaitsForTorrentsBeingOpened(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	f.s.addGate.RLock()
	f.s.expireStaleCache(f.now)
	f.s.addGate.RUnlock()
	f.want("old.mkv", true)
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", false)
}

func TestCacheTTL_RenameFailureKeepsTheEntry(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	f.file(expiredDir, 0) // a file where the folder should be
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", true)
}

// The gc loop: nothing expires in the first hour, then hourly; what a crash
// left in expiredDir is deleted even with the TTL off.
func TestCacheTTL_Schedule(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	leftover := filepath.Join(f.dir, expiredDir, "1", "x")
	if err := os.MkdirAll(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := func(p string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Lstat(p); os.IsNotExist(err) {
				return
			}
		}
		t.Fatalf("%s is still there", p)
	}
	f.s.gcTick(f.now)
	gone(filepath.Join(f.dir, expiredDir))
	f.s.gcTick(f.now.Add(59 * time.Minute))
	f.want("old.mkv", true)
	f.s.gcTick(f.now.Add(61 * time.Minute))
	f.want("old.mkv", false)
	gone(filepath.Join(f.dir, expiredDir))
}

func TestNormalizeEntryName(t *testing.T) {
	for in, want := range map[string]string{
		"Ação.2020 [1080p].mkv.part": "acao20201080pmkv", "Acao 2020 1080p mkv": "acao20201080pmkv",
		"Брат (1997)": "брат1997", "千と千尋": "千と千尋", " - ": "",
	} {
		if got := normalizeEntryName(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

func (f *ttlFixture) mtime(name string) time.Time {
	f.t.Helper()
	fi, err := os.Stat(filepath.Join(f.dir, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return fi.ModTime()
}

func (f *ttlFixture) open(name string) *entry {
	f.t.Helper()
	mi, _ := f.metainfo(name)
	// In a client of its own: this one would check the fake file and rename it.
	other, err := NewOfflineForTesting(f.t.TempDir())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = other.client.Close() })
	tor, _, err := other.client.AddTorrentSpec(torrent.TorrentSpecFromMetaInfo(mi))
	if err != nil {
		f.t.Fatal(err)
	}
	e := &entry{t: tor, lastAccess: f.now.Add(-2 * time.Hour)}
	f.s.active[tor.InfoHash()] = e
	return e
}

// Stopping a torrent used to leave the entry with the age of its last write.
func TestDropStampsTheLastUse(t *testing.T) {
	f := newTTLFixture(t)
	f.file("stopped.mkv", 90*day)
	f.file("idle.mkv.part", 90*day)
	if err := f.s.drop(f.open("stopped.mkv").t.InfoHash(), true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.drop(f.open("idle.mkv").t.InfoHash(), false); err != nil {
		t.Fatal(err)
	}
	if age := time.Since(f.mtime("stopped.mkv")); age > time.Minute {
		t.Errorf("stopped by the user: age %s", age)
	}
	if age := f.now.Sub(f.mtime("idle.mkv.part")); age < time.Hour || age > 3*time.Hour {
		t.Errorf("idle: age %s, want its last access", age)
	}
}

func TestStampReads_OnlyRealReadsAndHourly(t *testing.T) {
	f := newTTLFixture(t)
	f.file("played.mkv", 90*day)
	f.file("probed.mkv", 90*day)
	played := f.open("played.mkv")
	f.open("probed.mkv")
	first := f.now.Add(-2 * time.Hour).Truncate(time.Second)
	for _, step := range []struct{ read, want time.Time }{
		{first, first}, {first.Add(30 * time.Minute), first}, {first.Add(time.Hour), first.Add(time.Hour)},
	} {
		played.limits.lastStreamed = step.read
		f.s.stampReads()
		if got := f.mtime("played.mkv"); !got.Equal(step.want) {
			t.Errorf("read at %s: mtime %s, want %s", step.read, got, step.want)
		}
	}
	if age := f.now.Sub(f.mtime("probed.mkv")); age < 89*day {
		t.Errorf("a probe renewed the entry: age %s", age)
	}
}

func TestPartialFavoriteIsAFavorite(t *testing.T) {
	f := newTTLFixture(t)
	favs, err := NewFavorites(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.s.SetFavorites(favs)
	f.entry("fav.mkv.part", time.Hour)
	f.entry("plain.mkv.part", time.Hour)
	if err := favs.Add(context.Background(), "fav.mkv", "", "", "manual", 1); err != nil {
		t.Fatal(err)
	}
	st, err := f.s.Stats()
	if err != nil || len(st.Entries) != 2 {
		t.Fatalf("stats = %+v, %v", st, err)
	}
	for _, e := range st.Entries {
		if e.IsFavorite != (e.Path == "fav.mkv.part") {
			t.Errorf("%s: favorite = %v", e.Path, e.IsFavorite)
		}
	}
	if err := f.s.ClearAll(); err != nil {
		t.Fatal(err)
	}
	f.want("fav.mkv.part", true)
	f.want("plain.mkv.part", false)
}
