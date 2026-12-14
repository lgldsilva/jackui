package main

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/handlers"
)

func TestWatchOwnerLookup(t *testing.T) {
	store, err := auth.New(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := store.CreateUser(ctx, "watcher", "a-long-enough-password-1", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	// Another admin, so disabling the watcher isn't refused as the last one.
	if _, err := store.CreateUser(ctx, "keeper", "a-long-enough-password-1", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if got, err := ownerLookup(store, "watcher")(ctx); err != nil || got != id {
		t.Fatalf("owner %d %v", got, err)
	}
	if _, err := ownerLookup(store, "nobody")(ctx); err == nil {
		t.Fatal("unknown owner must fail")
	}
	if err := store.SetStatus(ctx, id, auth.StatusDisabled); err != nil {
		t.Fatal(err)
	}
	if _, err := ownerLookup(store, "watcher")(ctx); err == nil {
		t.Fatal("disabled owner must fail")
	}
}

func TestResolveWatchAliases(t *testing.T) {
	dests := &handlers.DestinationService{
		Mounts:      []config.ExternalMount{{Name: "Media", Path: "/media"}},
		ResolveUser: func(int) string { return "watcher" },
	}
	in := map[string]config.WatchAlias{
		"homelab": {Kind: config.WatchKindLocal, Base: "/media", Subdir: "Incoming"},
		"bad":     {Kind: config.WatchKindLocal, Base: "/elsewhere"},
		"drive":   {Kind: config.WatchKindDrive, Account: "a", Destination: "l", Node: "n-1"},
	}
	got := resolveWatchAliases(in, dests, 7, true)
	if h := got["homelab"]; h.BadDest || h.Base != "/media" || h.Subdir != "Incoming" {
		t.Fatalf("homelab %+v", h)
	}
	if b := got["bad"]; !b.BadDest || b.Base != "/elsewhere" {
		t.Fatal("a base outside the owner's destinations is bad")
	}
	if d := got["drive"]; d.Account != "a" || d.Logical != "l" || d.Node != "n-1" || d.BadDest {
		t.Fatalf("drive %+v", d)
	}
	if !resolveWatchAliases(in, dests, 0, false)["homelab"].BadDest {
		t.Fatal("without an owner local aliases cannot be checked")
	}
}

func TestInitWatchFolderGuards(t *testing.T) {
	if watchDrive(nil) != nil || watchDrive(&publicationApp{}) != nil {
		t.Fatal("no publication → no Drive")
	}
	deps := &appDeps{cfg: &config.Config{}}
	initWatchFolder(deps) // disabled: no-op
	deps.cfg.Watch.Enabled = true
	deps.cfg.Node.Role = config.NodeRoleEdge
	initWatchFolder(deps) // edge: no-op
	deps.cfg.Node.Role = ""
	initWatchFolder(deps) // no auth: no-op
	if len(deps.cleanup) != 0 {
		t.Fatal("nothing may start")
	}
}
