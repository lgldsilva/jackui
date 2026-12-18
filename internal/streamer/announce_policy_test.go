package streamer

import (
	"reflect"
	"testing"
)

func TestCachedAnnouncePolicy(t *testing.T) {
	const signed = "https://TR.Amigos-Share.club.:443/announce?key=test"
	const other = "https://original.invalid/announce"
	legacy := [][]string{{publicTrackers[0][0], signed}, publicTrackers[1], {other}}
	if !protectedAnnounces(legacy) || !protectedAnnounces([][]string{{"https://amigos-share.club/a"}}) {
		t.Fatal("unflagged Amigos torrent accepts public fallbacks")
	}
	if protectedAnnounces([][]string{{"http://%", "https://notamigos-share.club", "https://amigos-share.club.example/a", other}}) {
		t.Fatal("incorrect domain match")
	}
	got := withoutFallbacks(legacy)
	if !reflect.DeepEqual(got, [][]string{{signed}, {other}}) || len(legacy[0]) != 2 {
		t.Fatal("lost original tiers or modified the cache")
	}
	if len(withoutFallbacks(publicTrackers)) != 0 {
		t.Fatal("retained public fallback")
	}
}

func TestPrivateInfoBytes(t *testing.T) {
	if !privateInfoBytes([]byte("d7:privatei1ee")) || privateInfoBytes(nil) || privateInfoBytes([]byte("d7:privatei0ee")) {
		t.Fatal("wrong privacy flag")
	}
}

func TestSeedHostOnly(t *testing.T) {
	for _, raw := range []string{"https://others.invalid/amigos-share", "https://notamigos-share.club/a", "https://other.invalid/?x=amigos-share", "http://%"} {
		if matchesSeedTracker([]string{raw}, []string{"amigos-share"}) {
			t.Fatal("matched outside domain")
		}
	}
}
