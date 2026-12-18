package streamer

import (
	"encoding/hex"
	"reflect"
	"testing"
	"testing/quick"
)

func TestTrackerProperties(t *testing.T) {
	s := &Streamer{}
	s.SetSeedTrackers([]string{"amigos-share"})
	check := func(raw []byte) bool {
		sub := "a" + hex.EncodeToString(raw)
		good := "https://" + sub + ".amigos-share.club/a"
		bad := "https://" + sub + "amigos-share.club/a?tr=amigos-share.club"
		in := [][]string{{bad, good}, {bad}}
		out := s.seedTiers(in)
		return reflect.DeepEqual(out, [][]string{{good}}) && reflect.DeepEqual(out, s.seedTiers(out))
	}
	if e := quick.Check(check, &quick.Config{MaxCount: 1000}); e != nil {
		t.Fatal(e)
	}
}
