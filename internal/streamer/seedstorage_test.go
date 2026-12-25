package streamer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// writeCachedMetainfo writes a .torrent (with the given announce URLs) to the
// streamer's metainfo cache for hash h, so loadCachedMetainfo can read it back.
func writeCachedMetainfo(t *testing.T, dir string, h metainfo.Hash, announces []string) {
	t.Helper()
	info := metainfo.Info{Name: "T", PieceLength: 1 << 14, Files: []metainfo.FileInfo{{Length: 10, Path: []string{"a.mkv"}}}}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("marshal info: %v", err)
	}
	tiers := make([][]string, 0, len(announces))
	for _, a := range announces {
		tiers = append(tiers, []string{a})
	}
	mi := metainfo.MetaInfo{InfoBytes: ib, AnnounceList: tiers}
	f, err := os.Create(filepath.Join(dir, h.HexString()+".torrent"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer f.Close()
	if err := mi.Write(f); err != nil {
		t.Fatalf("write metainfo: %v", err)
	}
}

// Evidence for the boot-race bug: relocatedStorage NEEDS the file-path resolver,
// so resumeSeeding must wait for HasFilePathResolver — otherwise a resumed seed
// races ahead, relocatedStorage returns nil, and it falls back to the empty cache
// storage (showing 0%). This pins the gate resumeSeeding polls.
func TestHasFilePathResolver(t *testing.T) {
	s := &Streamer{}
	if s.HasFilePathResolver() {
		t.Fatal("expected false before SetFilePathResolver")
	}
	// Without the resolver, relocatedStorage must bail (the race's bad outcome).
	if s.relocatedStorage(twoFileInfo(), metainfo.Hash{}) != nil {
		t.Fatal("relocatedStorage must be nil without a resolver")
	}
	s.SetFilePathResolver(func(metainfo.Hash, int) (string, bool) { return "", false })
	if !s.HasFilePathResolver() {
		t.Fatal("expected true after SetFilePathResolver")
	}
}

func TestMatchesSeedTrackerCached(t *testing.T) {
	dir := t.TempDir()
	var h metainfo.Hash
	h[0] = 0xab
	writeCachedMetainfo(t, dir, h, []string{
		"https://amigos-share.club/announce.php?passkey=xyz",
		"udp://tracker.openbittorrent.com:80/announce",
	})

	s := &Streamer{metainfoDir: dir, seedTrackers: []string{"amigos-share"}}
	if !s.MatchesSeedTrackerCached(h) {
		t.Fatal("expected match for amigos-share announce")
	}

	s.seedTrackers = []string{"outro-tracker"}
	if s.MatchesSeedTrackerCached(h) {
		t.Fatal("expected no match when seed-tracker absent from announce")
	}

	// Unknown hash → no cached metainfo → false.
	var other metainfo.Hash
	other[0] = 0x99
	s.seedTrackers = []string{"amigos-share"}
	if s.MatchesSeedTrackerCached(other) {
		t.Fatal("expected false when no cached metainfo exists")
	}
}

func twoFileInfo() *metainfo.Info {
	return &metainfo.Info{
		Name:        "MyTorrent",
		PieceLength: 1 << 14,
		Files: []metainfo.FileInfo{
			{Length: 10, Path: []string{"a.mkv"}},
			{Length: 20, Path: []string{"subdir", "b.mkv"}},
		},
	}
}

func TestFileIndexByPath(t *testing.T) {
	info := twoFileInfo()
	byPath := fileIndexByPath(info)
	if got, ok := byPath["a.mkv"]; !ok || got != 0 {
		t.Fatalf("file 0 index = %d (%v), want 0", got, ok)
	}
	if got, ok := byPath[filepath.Join("subdir", "b.mkv")]; !ok || got != 1 {
		t.Fatalf("file 1 index = %d (%v), want 1", got, ok)
	}
	if _, ok := byPath["nope.mkv"]; ok {
		t.Fatal("unknown file must not be indexed")
	}
	if fileIndexByPath(nil) != nil {
		t.Fatal("nil info must yield no index")
	}
	// A duplicated in-torrent path keeps the FIRST index, as the linear scan did.
	dup := &metainfo.Info{Name: "D", Files: []metainfo.FileInfo{
		{Length: 1, Path: []string{"x"}}, {Length: 1, Path: []string{"x"}},
	}}
	if got := fileIndexByPath(dup)["x"]; got != 0 {
		t.Fatalf("duplicate path index = %d, want 0", got)
	}
}

func TestRelocatedStorage_NilCases(t *testing.T) {
	dataDir := t.TempDir()
	info := twoFileInfo()
	var h metainfo.Hash

	// No resolver → nil.
	s := &Streamer{cfg: Config{DataDir: dataDir}}
	if s.relocatedStorage(info, h) != nil {
		t.Fatal("expected nil without a resolver")
	}

	// File 0 resolves UNDER DataDir → nil (default storage already handles it).
	inCache := filepath.Join(dataDir, "MyTorrent", "a.mkv")
	_ = os.MkdirAll(filepath.Dir(inCache), 0o755)
	_ = os.WriteFile(inCache, []byte("x"), 0o644)
	s.filePathResolver = func(metainfo.Hash, int) (string, bool) { return inCache, true }
	if s.relocatedStorage(info, h) != nil {
		t.Fatal("expected nil when file is under DataDir")
	}

	// File 0 doesn't exist → nil.
	s.filePathResolver = func(metainfo.Hash, int) (string, bool) {
		return filepath.Join(t.TempDir(), "ghost.mkv"), true
	}
	if s.relocatedStorage(info, h) != nil {
		t.Fatal("expected nil when resolved file doesn't exist")
	}
}

func TestRelocatedStorage_OutsideCache(t *testing.T) {
	dataDir := t.TempDir()
	bulk := t.TempDir() // a different root, outside DataDir
	real := filepath.Join(bulk, "MyTorrent", "a.mkv")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Streamer{
		cfg:              Config{DataDir: dataDir},
		filePathResolver: func(_ metainfo.Hash, idx int) (string, bool) { return real, true },
	}
	var h metainfo.Hash
	st := s.relocatedStorage(twoFileInfo(), h)
	if st == nil {
		t.Fatal("expected a relocated storage for a file outside DataDir")
	}
	if c, ok := st.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

func TestSeedTrackerHosts(t *testing.T) {
	s := &Streamer{seedTrackers: []string{"amigos-share"}}
	for host, want := range map[string]bool{"tracker.amigos-share.club": true, "amigos-share.club": true, "tracker.example": false} {
		if got := s.SeedTrackerHosts([]string{"other.example", host}); got != want {
			t.Errorf("%s: got %t", host, got)
		}
	}
	if s.SeedTrackerHosts(nil) {
		t.Error("no hosts matched")
	}
}
