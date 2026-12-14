// Package access is the central authorization policy: profile defaults,
// per-account exceptions (inherit / allow / deny) bounded by profile and
// session ceilings, the route → operation map and folder rules.
package access

import (
	"sort"

	"github.com/lgldsilva/jackui/internal/auth"
)

// Operation keys. They are part of the HTTP contract (Go, TypeScript, Android):
// add new ones at the end, never rename.
const (
	Play      = "play"      // watch/resume authorized media, audio and subtitles
	Search    = "search"    // external search, discovery and swarm probes
	Stream    = "stream"    // add a torrent/magnet and start external streaming
	Downloads = "downloads" // create and manage own downloads
	Files     = "files"     // manage local files and own folders
	Export    = "export"    // save a file to the device
	Lists     = "lists"     // favorites, playlists, watchlists
	History   = "history"   // own search/watch history management
	Share     = "share"     // share own folders with another account
	Drive     = "drive"     // publish to Google Drive (destination grants still apply)
	Watch     = "watch"     // manage the watched folder
	Admin     = "admin"     // server administration
)

// Keys lists every operation in contract order.
var Keys = []string{Play, Search, Stream, Downloads, Files, Export, Lists, History, Share, Drive, Watch, Admin}

// Self marks routes every authenticated, active session may call (own account,
// security, notifications). It is not an overridable key.
const Self = "self"

func set(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

var allKeys = set(Keys...)

// ceilings: what an exception may ever reach for a profile. Nothing a guest
// override says can lift it above playback, nor a user into administration.
var ceilings = map[auth.Role]map[string]bool{
	auth.RoleAdmin: allKeys,
	auth.RoleUser:  set(Play, Search, Stream, Downloads, Files, Export, Lists, History, Share, Drive, Watch),
	auth.RoleGuest: set(Play),
}

// defaults: the activated policy's matrix before exceptions.
var defaults = map[auth.Role]map[string]bool{
	auth.RoleAdmin: allKeys,
	auth.RoleUser:  set(Play, Search, Stream, Downloads, Files, Export, Lists, History, Share, Drive),
	auth.RoleGuest: set(Play),
}

// legacy describes what each profile could do before activation. Used for the
// migration preview and for the UI while the new policy is inactive. Legacy
// guests were read-only but could still search and start streams.
var legacy = map[auth.Role]map[string]bool{
	auth.RoleAdmin: allKeys,
	auth.RoleUser:  set(Play, Search, Stream, Downloads, Files, Export, Lists, History, Share, Drive, Watch),
	auth.RoleGuest: set(Play, Search, Stream, Downloads, Files, Export, Lists, History),
}

// deviceCeiling removes what a paired device never gets, whatever the profile.
var deviceForbidden = set(Admin, Drive, Share, Watch)

// ValidKey reports whether k is an overridable operation key.
func ValidKey(k string) bool { return allKeys[k] }

// permissions computes the activated policy for a profile and its exceptions.
// An unknown profile gets nothing (deny by default); an override only lowers,
// or raises within the profile ceiling.
func permissions(role auth.Role, overrides map[string]bool) map[string]bool {
	out := make(map[string]bool, len(Keys))
	base, ceiling := defaults[role], ceilings[role]
	for _, k := range Keys {
		allowed := base[k]
		if v, ok := overrides[k]; ok {
			allowed = v && ceiling[k]
		}
		out[k] = allowed
	}
	return out
}

func legacyPermissions(role auth.Role) map[string]bool {
	out := make(map[string]bool, len(Keys))
	for _, k := range Keys {
		out[k] = legacy[role][k]
	}
	return out
}

// Subject is what the policy needs to know about the caller.
type Subject struct {
	Role      auth.Role
	Status    auth.Status
	Device    bool
	Overrides map[string]bool
}

// Effective returns the caller's permissions. Inactive policy → legacy view
// (the server still enforces only the legacy rules then). Any account that is
// not active gets nothing.
func Effective(s Subject, active bool) map[string]bool {
	if !isActive(s.Status) {
		return permissionsNone()
	}
	var out map[string]bool
	if active {
		out = permissions(s.Role, s.Overrides)
	} else {
		out = legacyPermissions(s.Role)
	}
	if s.Device {
		for k := range deviceForbidden {
			out[k] = false
		}
	}
	return out
}

func isActive(st auth.Status) bool {
	return st == auth.StatusActive || st == auth.StatusLegacyActive
}

func permissionsNone() map[string]bool {
	out := make(map[string]bool, len(Keys))
	for _, k := range Keys {
		out[k] = false
	}
	return out
}

// CleanOverrides drops unknown keys and reports them; callers reject the
// request when any is present so a typo never silently inherits.
func CleanOverrides(in map[string]bool) (map[string]bool, []string) {
	out := make(map[string]bool, len(in))
	var bad []string
	for k, v := range in {
		if ValidKey(k) {
			out[k] = v
		} else {
			bad = append(bad, k)
		}
	}
	sort.Strings(bad)
	return out, bad
}
