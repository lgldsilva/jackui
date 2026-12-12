package publicationrequest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func subdirHash(t *testing.T) metainfo.Hash {
	t.Helper()
	var h metainfo.Hash
	if err := h.FromHexString("0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPackDirUnderPrefixesEveryLayout(t *testing.T) {
	h := subdirHash(t)
	pack := &metainfo.Info{Name: "Show S01", Files: []metainfo.FileInfo{
		{Path: []string{"e01.mkv"}},
		{Path: []string{"Season 1", "e02.mkv"}},
	}}
	const top = "Show S01 [01234567]"
	if got := packDirUnder("Cartoons/Kids", pack, h, 1); got != "Cartoons/Kids/"+top+"/Season 1" {
		t.Fatalf("prefixed pack dir = %q", got)
	}
	if got := packDirUnder("", pack, h, 0); got != packDir(pack, h, 0) {
		t.Fatalf("no prefix must equal packDir, got %q", got)
	}
	single := &metainfo.Info{Name: "movie.mkv", Length: 5}
	if got := packDirUnder("Cartoons", single, h, 0); got != "Cartoons" {
		t.Fatalf("single-file torrent under a sub-folder = %q", got)
	}
	if got := packDirUnder("Cartoons", single, h, 3); got != "" {
		t.Fatalf("bad index = %q", got)
	}
}

func TestPackDirUnderBoundsLengthAndDepth(t *testing.T) {
	h := subdirHash(t)
	const top = "Show S01 [01234567]"
	prefix := strings.Repeat("p", 200) + "/" + strings.Repeat("q", 200)
	long := make([]string, 0, 25)
	for range 24 {
		long = append(long, strings.Repeat("d", 200))
	}
	long = append(long, "f.bin")
	deep := make([]string, 0, 40)
	for range 39 {
		deep = append(deep, "d")
	}
	deep = append(deep, "f.bin")
	pack := &metainfo.Info{Name: "Show S01", Files: []metainfo.FileInfo{{Path: long}, {Path: deep}}}
	for i := range 2 {
		got := packDirUnder(prefix, pack, h, i)
		parts := strings.Split(got, "/")
		if !strings.HasPrefix(got, prefix+"/"+top+"/") || len(parts) != 4 || len(parts) > maxRemoteDirDepth {
			t.Fatalf("file %d: bounded dir = %q", i, got)
		}
	}
	if packDirUnder(prefix, pack, h, 0) == packDirUnder(prefix, pack, h, 1) {
		t.Fatal("digests must keep different dirs apart")
	}
}

func TestValidSubdir(t *testing.T) {
	for _, ok := range []string{"", "Movies", "Cartoons/Kids", "A b (2020)"} {
		if !ValidSubdir(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"/abs", "a//b", "a/", "..", "a/../b", ".", " lead", "trail ", "x\x00y", "a\\b", strings.Repeat("a/", 17) + "a"} {
		if ValidSubdir(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestDirectBatchSubdirPrefixesRemoteDirAndKey(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 5)
	e := newBatchEnv(t, doc, hash, false)
	base := DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "acct@example.com", Logical: "library"}
	withSub := base
	withSub.Subdir = "Cartoons"
	ctx := context.Background()
	a, err := e.svc.PrepareDirectBatch(ctx, 5, base)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.PrepareDirectBatch(ctx, 5, withSub)
	if err != nil {
		t.Fatal(err)
	}
	if a.Key() == b.Key() {
		t.Fatal("the sub-folder must be part of the batch key")
	}
	p, _, got := runBatch(t, e.svc, 5, withSub)
	if p.Created != 5 || len(got) != 5 {
		t.Fatalf("progress %+v", p)
	}
	for _, in := range got {
		if !strings.HasPrefix(in.RemoteDir, "Cartoons/Big Pack [") {
			t.Fatalf("remote dir %q not under the sub-folder", in.RemoteDir)
		}
	}
	bad := base
	bad.Subdir = "../escape"
	if _, err := e.svc.PrepareDirectBatch(ctx, 5, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad sub-folder: %v", err)
	}
}
