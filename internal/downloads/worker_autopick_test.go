package downloads

import "testing"

// An automatic row whose best file the owner already has in another row cannot
// take that index. It must end with a reason instead of staying "downloading"
// with an index only memory knows.
func TestResolveFileIndexAlreadyListed(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "")
	files := wholeSpecTorrent(t, "Scene", [][]string{{"notes.nfo"}, {"video.mp4"}}).Files()
	add := func(user, index int) *Download {
		t.Helper()
		d, err := store.Create(t.Context(), Download{UserID: user, InfoHash: "taken", FileIndex: index, Magnet: "m", Name: "Scene"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	add(1, 1)
	auto, stranger := add(1, FileIndexAuto), add(2, FileIndexAuto)
	setStatus := func(status string) {
		t.Helper()
		if err := store.SetStatus(t.Context(), 1, auto.ID, status); err != nil {
			t.Fatal(err)
		}
	}

	// Paused while its index was being resolved: the pause stays.
	setStatus(StatusPaused)
	paused := *auto
	if _, ok := w.resolveFileIndex(&paused, files); ok {
		t.Fatal("a taken index was accepted")
	}
	if got, err := store.Get(t.Context(), 1, auto.ID); err != nil || got.Status != StatusPaused {
		t.Fatalf("paused row = %+v, %v", got, err)
	}

	setStatus(StatusDownloading)
	w.streamer.RegisterDownload(auto.Name) // as the boot does

	if idx, ok := w.resolveFileIndex(auto, files); ok || idx != -1 {
		t.Fatalf("taken index = %d, %v; want -1, false", idx, ok)
	}
	got, err := store.Get(t.Context(), 1, auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed || got.Error != errFileAlreadyListed {
		t.Fatalf("row = %s %q, want failed with the reason", got.Status, got.Error)
	}
	if w.streamer.IsDownloadProtected(auto.Name) {
		t.Fatal("the failed row still protects its torrent")
	}
	if idx, ok := w.resolveFileIndex(stranger, files); !ok || idx != 1 {
		t.Fatalf("another user's row = %d, %v; want 1, true", idx, ok)
	}
}
