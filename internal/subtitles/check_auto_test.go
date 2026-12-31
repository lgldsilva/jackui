package subtitles

import (
	"net/http"
	"os"
	"testing"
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
