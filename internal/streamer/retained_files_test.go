package streamer

import (
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// Retained files (an archived download's data) are kept from the cache GC but,
// unlike a registered download, never keep the torrent alive: every keep-alive
// guard (ReleaseViewer, dropIfStillIdle, the idle reaper, drop) reads only
// s.downloads, so an archived-only name must never land there.
func TestRetainedFilesBlockEvictionOnly(t *testing.T) {
	s := newProtectionTestStreamer()
	s.SetRetainedFiles([]string{"Show.mkv", ""})
	for _, name := range []string{"Show.mkv", "Show.mkv.part"} {
		if !s.IsDownloadProtected(name) || !s.evictionBlocked(name) {
			t.Fatalf("%q: retained data must be protected from eviction", name)
		}
	}
	if _, held := s.downloads["Show.mkv"]; held {
		t.Fatal("a retained name must not keep the torrent alive")
	}
	if s.IsDownloadProtected("") {
		t.Fatal("empty name must not be retained")
	}
	s.SetRetainedFiles(nil)
	if s.IsDownloadProtected("Show.mkv") {
		t.Fatal("SetRetainedFiles replaces the whole set")
	}
}

// DemoteDownload turns a keep-alive registration into a retention: the data
// stays, the torrent becomes droppable.
func TestDemoteDownload(t *testing.T) {
	s := newProtectionTestStreamer()
	s.RegisterDownload("Show")
	s.DemoteDownload("Show")
	if _, held := s.downloads["Show"]; held {
		t.Fatal("demoted name must leave the keep-alive set")
	}
	if !s.IsDownloadProtected("Show") {
		t.Fatal("demoted name must stay protected from eviction")
	}
	s.RetainFiles("Other")
	if !s.IsDownloadProtected("Other") {
		t.Fatal("RetainFiles must protect")
	}
	s.DemoteDownload("")
}

func TestIsActive(t *testing.T) {
	s := NewForTesting()
	h := metainfo.Hash{1}
	if s.IsActive(h) {
		t.Fatal("unknown hash is not active")
	}
	s.active[h] = &entry{}
	if !s.IsActive(h) {
		t.Fatal("loaded hash is active")
	}
}

func TestHoldsDownload(t *testing.T) {
	s := newProtectionTestStreamer()
	s.RegisterDownload("a")
	s.RetainFiles("b")
	if !s.HoldsDownload("a") || !s.HoldsDownload("a.part") || s.HoldsDownload("b") {
		t.Fatal("HoldsDownload must report only keep-alive registrations")
	}
}
