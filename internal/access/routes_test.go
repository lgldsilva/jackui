package access

import "testing"

func TestClassify(t *testing.T) {
	for _, c := range []struct{ method, path, want string }{
		{"GET", "/api/auth/me", Self},
		{"GET", "/api/auth/me/permissions", Self},
		{"POST", "/api/auth/device/approve", Self},
		{"DELETE", "/api/auth/devices/:id", Self},
		{"GET", "/api/auth/users", Admin},
		{"PUT", "/api/auth/users/:id/permissions", Admin},
		{"POST", "/api/admin/permissions/activate", Admin},
		{"GET", "/api/admin/audit", Admin},
		{"POST", "/api/chat/interpret", Search},
		{"GET", "/api/chat/interpret", Deny},
		{"GET", "/api/search", Search},
		{"GET", "/api/tmdb/trending", Search},
		{"GET", "/api/tmdb/search/tv", Search},
		{"GET", "/api/tmdb/tv/:id/episodes", Search},
		{"POST", "/api/tmdb/titles", Search},
		{"GET", "/api/tmdb/titles/movie/438631/imdb", Search},
		{"GET", "/api/tmdb/titles/tv/:id/imdb", Search},
		{"POST", "/api/tmdb/titles/movie/438631/imdb", Deny},
		{"GET", "/api/tmdb/match", Play},
		{"POST", "/api/stream/add", Stream},
		{"POST", "/api/stream/metadata/resolve", Stream},
		{"POST", "/api/stream/add-file", Stream},
		{"GET", "/api/stream/active", Stream},
		{"GET", "/api/stream/:hash/:file", Play},
		{"GET", "/api/stream/hls/:hash/:file/:seg", Play},
		{"POST", "/api/stream/:hash/viewer", Play},
		{"POST", "/api/subtitles/check", Play},
		{"POST", "/api/subtitles/download/12", Deny},
		{"GET", "/api/stream/favorites", Lists},
		{"DELETE", "/api/stream/favorite/:name", Lists},
		{"DELETE", "/api/stream/cache", Admin},
		{"GET", "/api/stream/playlist/:hash/:file", Export},
		{"PUT", "/api/library/progress", Play},
		{"DELETE", "/api/library/:id", History},
		{"GET", "/api/local/file", Play},
		{"DELETE", "/api/local/file", Files},
		{"POST", "/api/local/upload", Files},
		{"GET", "/api/downloads", Downloads},
		{"GET", "/api/downloads/all", Admin},
		{"GET", "/api/downloads/peer-port", Admin},
		{"PUT", "/api/downloads/settings", Admin},
		{"GET", "/api/preferences", Admin},
		{"PATCH", "/api/preferences", Admin},
		{"GET", "/api/publication/destinations", Drive},
		{"POST", "/api/publication/direct/batch", Drive},
		{"POST", "/api/publication/drive/grants", Admin},
		{"GET", "/api/watch/held", Watch},
		{"POST", "/api/watch/held/:id/start", Watch},
		{"POST", "/api/shares", Share},
		{"GET", "/api/shares/:id/media", Play},
		{"GET", "/api/shares/4/files", Play},
		{"GET", "/api/shares", Self},
		{"DELETE", "/api/shares/4", Share},
		{"GET", "/api/stats", History},
		{"PATCH", "/api/library/:id", Play},
		{"POST", "/api/stream/active/pause", Admin},
		{"POST", "/api/stream/drop/batch", Admin},
		{"DELETE", "/api/stream/:hash", Admin},
		{"DELETE", "/api/stream/:hash/viewer", Play},
		{"GET", "/api/brand-new", Deny},
		{"POST", "/api/stream", Deny},
		{"GET", "/api", Deny},
		{"GET", "/", Self},
		{"GET", "/healthz", Self},
		// Concrete URLs (edge relays) classify like their templates.
		{"PATCH", "/api/downloads/12/pause", Downloads},
		{"POST", "/api/stream/art/0123/resolve", Play},
		{"GET", "/api/stream/0123/4", Play},
	} {
		if got := Classify(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.method, c.path, got, c.want)
		}
	}
}

func TestPatternEdges(t *testing.T) {
	if Classify("GET", "/api/stream/") != Deny {
		t.Error("an empty tail must not match a catch-all")
	}
	if Classify("GET", "/api/local/") != Deny {
		t.Error("an empty tail must not match /api/local/*")
	}
	if Classify("HEAD", "/api/stream/x/1") != Play {
		t.Error("HEAD follows GET")
	}
}
