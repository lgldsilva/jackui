package subtitles

import (
	"net/http"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func TestAutoRejectsWrongTrackWithoutReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, file, cached, reason string
		episode                    int
	}{
		{"file", "Duna.S01E03.srt", "", "wrong_episode", 0},
		{"metadata", "Duna.pt.srt", "", "wrong_episode", 3},
		{"language", "Duna.pt.srt", "I know that you have the last map but we are still here.", "wrong_language", 0},
		{"both", "Duna.S02E02.srt", "We have to go and you are the only one with a boat.", "wrong_both", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				first := searchPayload("pt", 71, tc.file)["data"].([]any)[0].(map[string]any)
				first["attributes"].(map[string]any)["feature_details"] = map[string]int{"season_number": 1, "episode_number": tc.episode}
				next := searchPayload("pt", 72)["data"].([]any)[0]
				writeJSON(w, map[string]any{"data": []any{first, next}})
			})
			want := 3
			if tc.cached != "" {
				want = 1
				if err := os.WriteFile(f.c.CachePath("71"), []byte("WEBVTT\n\n00:01.000 --> 00:04.000\n"+tc.cached), 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.a.StartTorrent(f.meta, f.hash, 0)
			st := waitForFakeStatus(t, f, 0)
			if st.Status != StatusFailed || st.Reason != tc.reason || st.FileID != "" {
				t.Errorf("got %s %s file=%s, want failed %s", st.Status, st.Reason, st.FileID, tc.reason)
			}
			f.a.StartTorrent(f.meta, f.hash, 0)
			waitForFakeStatus(t, f, 0)
			if total, searches := f.server.totals(); total != want || searches != 1 {
				t.Errorf("HTTP = %d searches = %d, want %d/1", total, searches, want)
			}
		})
	}
}

func TestRefineRejectsWrongReleaseAndKeepsReady(t *testing.T) {
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		body := searchPayload("pt", 94)
		body["data"].([]any)[0].(map[string]any)["attributes"].(map[string]any)["release"] = "Lake.S02E02"
		writeJSON(w, body)
	})
	if err := f.links.MarkReady(t.Context(), f.key, 0, "18", "pt", *f.langs, false, false, "", SourceQuery); err != nil {
		t.Fatal(err)
	}
	f.meta.complete = true
	f.a.RefineOnComplete(f.meta, f.hash, 0)
	waitIdle(t, f.a)
	row := f.fdb.snapshot(f.key, 0)
	if row.FileID != "18" || !row.HashRefined || row.Status != StatusReady {
		t.Fatalf("lost prior choice: %+v", row)
	}
	if total, searches := f.server.totals(); total != 3 || searches != 1 {
		t.Fatalf("HTTP %d searches %d", total, searches)
	}
}

func TestLocalRejectsWrongTrack(t *testing.T) {
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, searchPayload("pt", 95, "Bay.S03E08.pt.srt"))
	})
	f.a.StartLocal(f.key, 0, "Bay.S03E09.mkv", "")
	st := waitForFakeStatus(t, f, 0)
	if st.Reason != "wrong_episode" || st.Status != StatusFailed {
		t.Fatalf("local: %+v", st)
	}
}

func TestNoRefineAfterRejection(t *testing.T) {
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, searchPayload("pt", 72, "Lake.S01E02.pt.srt"))
	})
	if err := f.links.MarkFailed(t.Context(), f.key, 0, "wrong_episode"); err != nil {
		t.Fatal(err)
	}
	f.meta.complete = true
	f.a.RefineOnComplete(f.meta, f.hash, 0)
	waitIdle(t, f.a)
	if n, _ := f.server.totals(); n != 0 {
		t.Errorf("HTTP after rejection: %d", n)
	}
}

func TestAutoForcedSubtitleNotRejectedForLanguage(t *testing.T) {
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		body := searchPayload("pt", 81, "Show.S01E02.pt.srt")
		body["data"].([]any)[0].(map[string]any)["attributes"].(map[string]any)["foreign_parts_only"] = true
		writeJSON(w, body)
	})
	cached := "WEBVTT\n\n00:01.000 --> 00:04.000\nI know that you have the last map but we are still here.\n\n00:05.000 --> 00:08.000\nWe can take the bus when she comes back with our keys."
	if err := os.WriteFile(f.c.CachePath("81"), []byte(cached), 0600); err != nil {
		t.Fatal(err)
	}
	f.a.StartTorrent(f.meta, f.hash, 0)
	st := waitForFakeStatus(t, f, 0)
	if st.Status != StatusReady || st.FileID != "81" || !st.Forced {
		t.Fatalf("forced subtitle rejected: %+v", st)
	}
}

func TestAutoDoesNotRejectMatchingNameWithAbsoluteMetadata(t *testing.T) {
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		body := searchPayload("pt", 82, "Anime.S02E01.pt.srt")
		attrs := body["data"].([]any)[0].(map[string]any)["attributes"].(map[string]any)
		attrs["feature_details"] = map[string]int{"season_number": 1, "episode_number": 13}
		writeJSON(w, body)
	})
	f.meta.name = "Anime.S02E01.mkv"
	f.a.StartTorrent(f.meta, f.hash, 0)
	st := waitForFakeStatus(t, f, 0)
	if st.Status != StatusReady || st.FileID != "82" {
		t.Fatalf("matching episode rejected due to absolute metadata: %+v", st)
	}
}

func TestAutoDoesNotRejectSeasonAndCodecWithAbsoluteMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, file, release string
	}{
		{"file_x265", "Anime - 2nd Season - 01.x265.pt.srt", "Anime WEB-DL"},
		{"file_x264", "Anime - Temporada 2 E 01.x264.pt.srt", "Anime WEB-DL"},
		{"release_x265", "Anime.pt.srt", "Anime - 2ª Temporada - 01.x265.pt.srt"},
		{"release_x264", "Anime.pt.srt", "Anime.Temporada.2.01.x264.srt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				body := searchPayload("pt", 83, tc.file)
				attrs := body["data"].([]any)[0].(map[string]any)["attributes"].(map[string]any)
				attrs["release"] = tc.release
				attrs["feature_details"] = map[string]int{"season_number": 1, "episode_number": 13}
				writeJSON(w, body)
			})
			f.meta.name = "Anime.S02E01.mkv"
			f.a.StartTorrent(f.meta, f.hash, 0)
			st := waitForFakeStatus(t, f, 0)
			row := f.fdb.snapshot(f.key, 0)
			if st.Status != StatusReady || st.FileID != "83" || row == nil || row.Status != StatusReady || row.Reason != "" {
				t.Fatalf("ambiguous season+codec rejected: status=%+v row=%+v", st, row)
			}
		})
	}
}

func TestAutoPublicStartJoinsPrivateDownload(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	f := newPipeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		writeJSON(w, searchPayload("pt", 99, "Show.S01E03.srt"))
	})
	f.a.StartTorrent(f.meta, f.hash, 0, true)
	select {
	case <-started:
		f.a.StartTorrent(f.meta, f.hash, 0)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("search never started")
	}
	close(release)
	waitIdle(t, f.a)
	if row := f.fdb.snapshot(f.key, 0); row == nil || row.Reason != "wrong_episode" {
		t.Fatalf("public start lost: %+v", row)
	}
}

func TestPublicStatusJoinsSearchStartedDuringRead(t *testing.T) {
	links, db := newFakeLinksStore(t)
	a := NewAutoFetcher(nil, links, nil, func() (string, bool) { return "pt", true })
	key := fetchKey{"item", 0}
	if err := links.UpsertPending(t.Context(), key.hashKey, 0, "pt"); err != nil {
		t.Fatal(err)
	}
	db.onQuery = func() { a.begin(key, func() {}, true) }
	defer a.end(key)
	st := a.Status(t.Context(), key.hashKey, 0, false)
	if st.Status != StatusPending || a.inflight[key].private {
		t.Fatalf("public poll missed the concurrent search: status=%s private=%v", st.Status, a.inflight[key].private)
	}
}

func TestPublicStatusDuringPrivateCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		links, _ := newFakeLinksStore(t)
		c := New("test", "", "", t.TempDir())
		if err := os.WriteFile(c.CachePath("71"), []byte("WEBVTT"), 0600); err != nil {
			t.Fatal(err)
		}
		a := NewAutoFetcher(c, links, nil, nil)
		key := fetchKey{"item", 0}
		a.begin(key, func() {}, true)
		pick := &Subtitle{ID: "71", FileName: "S01E02.srt"}
		if reason, err := a.downloadChecked(key, pick, "S01E01"); reason != "" || err != nil {
			t.Fatalf("private download: %s %v", reason, err)
		}
		// After the decision, a new poll must see its result. It cannot
		// promote a download whose decision has already been made.
		result := make(chan AutoStatus, 1)
		go func() { result <- a.Status(t.Context(), key.hashKey, 0, false) }()
		synctest.Wait()
		if err := links.MarkReady(t.Context(), key.hashKey, 0, "71", "pt", "pt", false, false, "", SourceQuery); err != nil {
			t.Fatal(err)
		}
		a.end(key)
		if got := <-result; got.Status != StatusReady || got.FileID != "71" {
			t.Fatalf("poll joined a closed decision: %+v", got)
		}
	})
}
