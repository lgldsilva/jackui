package main

import (
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

func TestDownloadStorageRoots_FollowsLiveMounts(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{}}
	deps.cfg.Stream.PromoteDirs = []config.PromoteDir{{Name: "Films", Path: "/films"}}
	roots := downloadStorageRoots(deps)
	if got := roots(); !slices.Equal(got, []string{"/films"}) {
		t.Fatalf("no browser: %v", got)
	}
	deps.localBrowser = local.NewBrowser(nil)
	deps.localBrowser.SetMounts([]config.ExternalMount{{Name: "Bulk", Path: "/bulk"}})
	if got := roots(); !slices.Equal(got, []string{"/films", "/bulk"}) {
		t.Fatalf("mount added while running: %v", got)
	}
}
