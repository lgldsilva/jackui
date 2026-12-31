package access

import "strings"

// Deny is the classification of a route no rule knows: refused once the policy
// is active, so a new endpoint must be classified before anyone can reach it.
const Deny = "deny"

type routeRule struct {
	methods string // space-separated, "*" for any
	pattern string // /api/... with ":x" for one segment and a trailing "*" for the rest
	key     string
}

const (
	get       = "GET HEAD"
	anyMethod = "*"
)

// routeRules is ordered: the first match wins, so specific rules come before
// the broader prefix of the same family.
var routeRules = []routeRule{
	// Own account, security, notifications and session plumbing.
	{get, "/api/auth/users", Admin},
	{anyMethod, "/api/auth/users/*", Admin},
	{anyMethod, "/api/auth/users", Admin},
	{anyMethod, "/api/auth/*", Self},
	{anyMethod, "/api/user/*", Self},
	{anyMethod, "/api/push/*", Self},
	{anyMethod, "/api/notifications", Self},
	{anyMethod, "/api/notifications/*", Self},
	{get, "/api/events", Self},
	{"POST", "/api/diag/log", Self},
	{get, "/api/status", Self},
	{get, "/api/transcode/capabilities", Play},
	{get, "/api/subtitles/enabled", Play},

	// Server administration (also behind AdminOnly).
	{anyMethod, "/api/admin/*", Admin},
	{anyMethod, "/api/config", Admin},
	{anyMethod, "/api/config/*", Admin},
	{anyMethod, "/api/preferences", Admin},
	{anyMethod, "/api/mounts", Admin},
	{anyMethod, "/api/ai/*", Admin},
	{anyMethod, "/api/stream/settings", Admin},
	{anyMethod, "/api/stream/cache", Admin},
	{"POST", "/api/stream/limits", Admin},
	{"POST", "/api/stream/peer-port/refresh", Admin},
	// Global torrent control (registered behind AdminOnly).
	{"POST", "/api/stream/active/pause", Admin},
	{"POST", "/api/stream/active/resume", Admin},
	{"POST", "/api/stream/drop/batch", Admin},
	{"DELETE", "/api/stream/:hash", Admin},
	{"PUT", "/api/downloads/settings", Admin},
	{"POST", "/api/settings/subtitles", Admin},
	{get, "/api/downloads/all", Admin},
	{get, "/api/downloads/peer-port", Admin},
	{get, "/api/downloads/users", Admin},
	{anyMethod, "/api/transcode/active", Admin},
	{anyMethod, "/api/transcode/active/*", Admin},
	{get, "/api/metrics", Admin},
	{anyMethod, "/api/publication/drive/*", Admin},

	// External search and discovery.
	{"POST", "/api/chat/interpret", Search},
	{get, "/api/search", Search},
	{get, "/api/search/stream", Search},
	{get, "/api/indexers", Search},
	{get, "/api/classify", Search},
	{get, "/api/tmdb/trending", Search},
	{get, "/api/tmdb/search/tv", Search},
	{get, "/api/tmdb/tv/:id/episodes", Search},
	{"POST", "/api/tmdb/titles", Search},
	{get, "/api/tmdb/titles/:kind/:id/imdb", Search},
	{get, "/api/music/trending", Search},
	{get, "/api/history/results", Search},
	{get, "/api/history/cache", Search},
	{anyMethod, "/api/stream/health/*", Search},
	{get, "/api/stream/trackers/:hash", Search},

	// Exports to the device or to another program.
	{get, "/api/proxy/torrent", Export},
	{get, "/api/convert/*", Export},
	{get, "/api/stream/playlist/:hash/:file", Export},

	// Starting or steering torrents.
	{"POST", "/api/stream/add", Stream},
	{"POST", "/api/stream/metadata/resolve", Stream},
	{"POST", "/api/stream/add-file", Stream},
	{"POST", "/api/stream/import", Stream},
	{"POST", "/api/stream/:hash/pause", Stream},
	{"POST", "/api/stream/:hash/resume", Stream},
	{"POST", "/api/stream/:hash/priority", Stream},
	{"POST", "/api/stream/:hash/files/:idx/priority", Stream},
	{anyMethod, "/api/stream/active", Stream},
	{anyMethod, "/api/stream/active/*", Stream},
	{get, "/api/stream/rate", Stream},
	{get, "/api/stream/limits", Stream},

	// Lists.
	{anyMethod, "/api/stream/favorite", Lists},
	{anyMethod, "/api/stream/favorite/*", Lists},
	{anyMethod, "/api/stream/favorites", Lists},
	{anyMethod, "/api/stream/favorites/*", Lists},
	{anyMethod, "/api/playlists", Lists},
	{anyMethod, "/api/playlists/*", Lists},
	{anyMethod, "/api/watchlists", Lists},
	{anyMethod, "/api/watchlists/*", Lists},

	// Playback of what is already available. Guests may record their own
	// progress without getting history management.
	{get, "/api/stream/*", Play},
	{"POST", "/api/stream/prefetch/:hash/:file", Play},
	{"POST", "/api/stream/art/:hash/resolve", Play},
	{"POST", "/api/stream/art/resolve/batch", Play},
	{"POST", "/api/stream/playback", Play},
	{anyMethod, "/api/cast/*", Play},
	{"POST", "/api/local/playback", Play},
	{"POST", "/api/stream/metadata/batch", Play},
	{"POST", "/api/stream/:hash/viewer", Play},
	{"DELETE", "/api/stream/:hash/viewer", Play},
	{"PUT", "/api/library/progress", Play},
	{"PATCH", "/api/library/:id", Play}, // the player's resume position
	{get, "/api/library", Play},
	{get, "/api/library/*", Play},
	{anyMethod, "/api/library", History},
	{anyMethod, "/api/library/*", History},
	{get, "/api/preview/*", Play},
	{get, "/api/subtitles/*", Play},
	{"POST", "/api/subtitles/check", Play},
	{get, "/api/lyrics", Play},
	{get, "/api/settings/subtitles", Play},
	{get, "/api/recommendations", Play},
	{"POST", "/api/recommendations/dismiss", History},
	{get, "/api/tmdb/*", Play},
	{"POST", "/api/tmdb/match/batch", Play},
	{get, "/api/sidecar/*", Play},
	{get, "/api/stats", History}, // personal usage statistics
	{anyMethod, "/api/history", History},
	{anyMethod, "/api/history/*", History},

	// Local files: reading is playback inside the mount ACL; changes are files.
	{get, "/api/local/duplicates", Files},
	{get, "/api/local/transfer-status", Files},
	{get, "/api/local/cache/status", Files},
	{get, "/api/local/*", Play},
	{"POST", "/api/local/play/batch", Play},
	{anyMethod, "/api/local/*", Files},
	{anyMethod, "/api/promote/*", Files},
	{anyMethod, "/api/transfers", Files},
	{anyMethod, "/api/transfers/*", Files},

	// Downloads (own queue) and external clients.
	{anyMethod, "/api/downloads", Downloads},
	{anyMethod, "/api/downloads/*", Downloads},
	{anyMethod, "/api/download", Downloads},
	{get, "/api/clients", Downloads},

	// Other families.
	{get, "/api/shares", Self},
	{get, "/api/shares/:id/files", Play},
	{get, "/api/shares/:id/media", Play},
	{anyMethod, "/api/shares", Share},
	{anyMethod, "/api/shares/*", Share},
	{anyMethod, "/api/publication/*", Drive},
	{anyMethod, "/api/watch/*", Watch},
}

// Classify maps a request to the operation it needs. Paths outside /api are
// not this policy's business (SPA, health); unknown /api paths are Deny.
func Classify(method, path string) string {
	if path != "/api" && !strings.HasPrefix(path, "/api/") {
		return Self
	}
	segs := strings.Split(strings.TrimSuffix(path, "/"), "/")
	for _, r := range routeRules {
		if methodMatches(r.methods, method) && patternMatches(r.pattern, segs) {
			return r.key
		}
	}
	return Deny
}

func methodMatches(methods, method string) bool {
	if methods == anyMethod {
		return true
	}
	for _, m := range strings.Fields(methods) {
		if m == method {
			return true
		}
	}
	return false
}

func patternMatches(pattern string, segs []string) bool {
	ps := strings.Split(pattern, "/")
	for i, p := range ps {
		if p == "*" && i == len(ps)-1 {
			return len(segs) > i && segs[i] != ""
		}
		if i >= len(segs) {
			return false
		}
		if strings.HasPrefix(p, ":") {
			if segs[i] == "" {
				return false
			}
			continue
		}
		if p != segs[i] {
			return false
		}
	}
	return len(segs) == len(ps)
}
