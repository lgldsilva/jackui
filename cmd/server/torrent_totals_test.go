package main

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

// A clean stop writes what was measured, however recent.
func TestTorrentTotalsWrittenOnCleanup(t *testing.T) {
	db := dbtest.NewDB(t)
	s := streamer.NewForTesting()
	h, closeTorrent := s.SeedActiveForTesting("totals", time.Now())
	defer closeTorrent()
	store, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(t.Context(), downloads.Download{InfoHash: h.HexString(), Name: "totals", Magnet: "magnet:?xt=urn:btih:" + h.HexString()}); err != nil {
		t.Fatal(err)
	}
	deps := &appDeps{db: db, streamSrv: s}
	startTorrentTotals(deps)
	time.Sleep(1100 * time.Millisecond) // only whole seconds are written
	deps.runCleanup()

	totals, err := torrenttotals.New(db)
	if err != nil {
		t.Fatal(err)
	}
	asked := torrenttotals.Asked{InfoHash: h.HexString()}
	got, err := totals.Get(t.Context(), []torrenttotals.Asked{asked})
	if err != nil {
		t.Fatal(err)
	}
	if !got[asked].Written {
		t.Error("the cleanup must write the loaded torrent's totals")
	}
}

func TestTorrentTotalsDisabled(t *testing.T) {
	for name, deps := range map[string]*appDeps{
		"no streamer": {},
		"no database": {streamSrv: streamer.NewForTesting()},
	} {
		startTorrentTotals(deps)
		if len(deps.cleanup) != 0 {
			t.Errorf("%s: nothing may run", name)
		}
	}
}
