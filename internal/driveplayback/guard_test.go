package driveplayback

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

var (
	errHung = errors.New("stat timed out")
	errDown = errors.New("database unavailable")
)

// An HLS session outlives the seed, and its encoder ends long before the film:
// every request for a segment keeps the rule alive.
func TestHLSKeepsTheCopyRemembered(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.row(dl{path: "/drive/lib/m.mkv", keep: true})
	f.grant(owner, "lib")
	if code := f.hls(owner); code != http.StatusOK {
		t.Fatal(code)
	}
	f.sql(`DELETE FROM downloads`)
	for range 6 { // an hour of film, ten minutes apart
		f.clock = f.clock.Add(10 * time.Minute)
		if code := f.hls(owner); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	f.sql(`DELETE FROM publication_drive_grants`)
	f.clock = f.clock.Add(10 * time.Minute)
	if code := f.hls(owner); code != http.StatusForbidden {
		t.Errorf("revoked after the seed was gone: %d", code)
	}
	if code := f.plain(owner); code != http.StatusForbidden {
		t.Errorf("another route of the same file: %d", code)
	}
	f.clock = f.clock.Add(recentFor)
	if code := f.plain(owner); code != http.StatusOK {
		t.Errorf("long after the last copy: %d", code)
	}
}

// Other routes read nothing made from the copy: they do not extend it, and
// neither does a refused request.
func TestOnlyPlayedHLSExtendsTheMemory(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.row(dl{path: "/drive/lib/m.mkv", keep: true})
	f.grant(owner, "lib")
	f.plain(owner)
	f.sql(`DELETE FROM downloads`)
	f.clock = f.clock.Add(recentFor - time.Second)
	if a, b, c := f.plain(owner), f.hls(other), f.plain(other); a != 200 || b != 403 || c != 403 {
		t.Fatal(a, b, c)
	}
	f.clock = f.clock.Add(time.Second)
	if code := f.plain(other); code != http.StatusOK {
		t.Errorf("expired: %d", code)
	}
}

func TestFullMemoryRefusesInsteadOfForgetting(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.row(dl{path: "/drive/lib/m.mkv", keep: true})
	f.g.recent.max = 1
	if !f.g.recent.put(of(hashB, 0), []driveCopy{{path: "/x"}}) {
		t.Fatal("no room for the first")
	}
	if code := f.plain(boss); code != http.StatusServiceUnavailable {
		t.Errorf("full: %d", code)
	}
	if len(f.g.recent.get(of(hashB, 0))) != 1 {
		t.Error("a live entry was dropped")
	}
	f.clock = f.clock.Add(recentFor)
	if code := f.plain(boss); code != http.StatusOK {
		t.Errorf("after the first expired: %d", code)
	}
}

func TestEdgeCountsOnlyWhatItHas(t *testing.T) {
	f := newFixture(t, true)
	f.destination("lib", drive)
	const file = "/drive/lib/m.mkv"
	f.row(dl{path: file, keep: true})
	f.grant(owner, "lib")
	movie := of(hashA, 0)
	f.want("absent", movie, map[int]bool{owner: true, other: true})
	f.want("absent, after one with a grant", movie, map[int]bool{other: true})

	f.disk[file] = errHung
	f.want("kept for five seconds", movie, map[int]bool{other: true})
	f.clock = f.clock.Add(presenceFor)
	f.want("the mount hangs", movie, map[int]bool{owner: true, other: false})
	delete(f.disk, file)
	f.clock = f.clock.Add(presenceFor)
	f.want("a doubt is not remembered", movie, map[int]bool{other: true})

	f.disk[file] = nil
	f.clock = f.clock.Add(presenceFor)
	f.want("present", movie, map[int]bool{owner: true, other: false})
	delete(f.disk, file)
	f.clock = f.clock.Add(presenceFor)
	f.want("a sight is remembered", movie, map[int]bool{owner: true, other: false})
	// The download of an edge's user lives on the primary: its row is enough.
	f.row(dl{user: other, path: "/primary/m.mkv"})
	f.want("own download elsewhere", movie, map[int]bool{other: true})
}

type fakeGrants struct{ answers []error }

func (g *fakeGrants) Authorize(context.Context, publicationintent.Authorization) error {
	err := g.answers[0]
	if len(g.answers) > 1 {
		g.answers = g.answers[1:]
	}
	return err
}

func TestOutagesDuringAResponse(t *testing.T) {
	refused := publicationintent.ErrAuthorizationRefused
	for name, tc := range map[string]struct {
		answers []error
		want    []bool
	}{
		"two in a row are forgiven": {[]error{errDown, errDown, nil, errDown, errDown, nil}, []bool{true, true, true, true, true, true}},
		"the third cuts":            {[]error{errDown, errDown, errDown}, []bool{true, true, false}},
		"a refusal cuts at once":    {[]error{refused}, []bool{false}},
		"a refusal after an outage": {[]error{errDown, refused}, []bool{true, false}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, false)
			f.g.grants = &fakeGrants{tc.answers}
			check := f.g.recheck(question{user: other, target: of(hashA, 0), copies: []driveCopy{{path: "/x", dests: []destination{{account: "a", logical: "l"}}}}})
			if !check(t.Context()) {
				t.Fatal("the answer just given was asked again")
			}
			for i, want := range tc.want {
				if got := check(t.Context()); got != want {
					t.Fatalf("recheck %d = %v, want %v", i+1, got, want)
				}
			}
		})
	}
}

// Unable to tell is a 503, never the content; a yes elsewhere still counts.
func TestOutageAtTheDoor(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.intent("lib", f.row(dl{path: "/drive/lib/m.mkv", keep: true}))
	f.g.grants = &fakeGrants{[]error{errDown}}
	if a, b := f.plain(other), f.plain(boss); a != http.StatusServiceUnavailable || b != http.StatusOK {
		t.Errorf("other %d, administrator %d", a, b)
	}
	_ = f.db.Close()
	if code := f.plain(boss); code != http.StatusServiceUnavailable {
		t.Errorf("database closed: %d", code)
	}
}

func TestUnknownSourceIsNotGuessed(t *testing.T) {
	f := newFixture(t, false)
	h, stop := f.g.Streamer.SeedActiveForTesting("pack", time.Now())
	defer stop()
	for _, tg := range []target{{hash: h}, {hash: h, art: true}} {
		if _, err := f.g.copiesOf(t.Context(), tg); !errors.Is(err, errNoSource) {
			t.Errorf("art=%v: %v", tg.art, err)
		}
	}
}

func TestWithoutAPolicyTheUsersTableDecides(t *testing.T) {
	f := newFixture(t, false)
	f.g.Access = nil
	for status, want := range map[string]bool{"active": true, "": true, "disabled": false} {
		f.sql(`UPDATE users SET status = $1 WHERE id = $2`, status, boss)
		if got, err := f.g.admin(t.Context(), boss); err != nil || got != want {
			t.Errorf("status %q: %v %v", status, got, err)
		}
	}
	for _, user := range []int{owner, 999} {
		if ok, err := f.g.admin(t.Context(), user); ok || err != nil {
			t.Errorf("user %d: %v %v", user, ok, err)
		}
	}
}

// The picture of a pack costs one lookup per folder and remembers no file.
func TestPictureOfAPack(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	for i := range 30 {
		f.intent("lib", f.row(dl{file: i, path: "/drive/lib/Pack/" + string(rune('a'+i%26)) + string(rune('a'+i/26)), keep: true}))
	}
	f.grant(owner, "lib")
	art := of(hashA, 0)
	art.art = true
	copies, err := f.g.copiesOf(t.Context(), art)
	if err != nil || len(copies) != 1 || len(copies[0].dests) != 1 {
		t.Fatalf("%+v %v", copies, err)
	}
	f.want("", art, map[int]bool{owner: true, other: false, boss: true})
	if len(f.g.recent.entries) != 0 {
		t.Error("the picture created memories")
	}
	const route, path = "/api/stream/art/:hash", "/api/stream/art/" + hashA
	for source, want := range map[string]int{"tmdb": 200, "web": 200, "frame": 204, "torrent": 204} {
		if err := f.g.Streamer.MetadataCache().SetArt(t.Context(), hashA, &streamer.CachedArt{Source: source, Path: "x"}); err != nil {
			t.Fatal(err)
		}
		if w := f.request(other, route, path); w.Code != want {
			t.Errorf("%s: %d, want %d", source, w.Code, want)
		}
	}
	f.row(dl{user: other, file: 40, path: "/bulk/x"})
	f.want("own file deleted", art, map[int]bool{other: false})
	f.disk["/bulk/x"] = nil
	f.clock = f.clock.Add(presenceFor)
	f.want("own file", art, map[int]bool{other: true})
}

// The picture asks the publications themselves, not just the closest mount.
func TestPictureFollowsThePublication(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.destination("twin", drive)
	f.intent("lib", f.row(dl{path: "/drive/lib/Pack/a", keep: true}))
	f.grant(owner, "lib")
	f.grant(other, "twin")
	art := of(hashA, 0)
	art.art = true
	f.want("two destinations on one mount", art, map[int]bool{owner: true, other: false})
	f.sql(`UPDATE publication_drive_destinations SET seed_path = ''`)
	f.want("mount cleared", art, map[int]bool{owner: true, other: false})
}

func TestNewNeedsItsStores(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("a guard over nothing")
	}
}

func TestRunLearnsTheMounts(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { f.g.Run(ctx, time.Millisecond); close(done) }()
	for !f.g.drive.holds("/drive/lib/x") {
		if t.Context().Err() != nil {
			t.Fatal("never learned")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	<-done
}
