package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestDownloadsInCache(t *testing.T) {
	for dir, want := range map[string]bool{"": true, "/data/streams/": true, "/data/downloads": false} {
		if got := downloadsInCache(dir, "/data/streams"); got != want {
			t.Errorf("downloadsInCache(%q) = %v, want %v", dir, got, want)
		}
	}
	data, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(data, alias); err != nil {
		t.Fatal(err)
	}
	if !downloadsInCache(alias, data) || downloadsInCache(t.TempDir(), data) {
		t.Error("the same folder by another path is still the cache")
	}
}

func TestReservedFolders(t *testing.T) {
	cfg := &config.Config{}
	cfg.Stream.DownloadDir, cfg.Stream.SharedDir = "/dl", "/shared"
	cfg.External.Mounts = []config.ExternalMount{{Name: "NAS", Path: "/nas"}}
	cfg.Stream.PromoteDirs = []config.PromoteDir{{Name: "Filmes", Path: "/films"}}
	got := reservedFolders(cfg, "/data")
	for _, want := range []string{"/dl", "/shared", "/nas", "/films", "/data/local-cache"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q is not reserved: %q", want, got)
		}
	}
}
