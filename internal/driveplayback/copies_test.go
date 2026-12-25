package driveplayback

import (
	"path"
	"strings"
	"testing"
	"testing/quick"
)

func TestWhoseGrantOpensACopy(t *testing.T) {
	yes, no := true, false
	movie := of(hashA, 0)
	for name, tc := range map[string]struct {
		set  func(*fixture)
		want map[int]bool
	}{
		"the destination that seeds it": {func(f *fixture) {
			f.intent("lib", f.row(dl{path: "/drive/lib/m.mkv", keep: true}))
			f.grant(owner, "lib")
		}, map[int]bool{owner: yes, other: no, boss: yes}},
		"two destinations on one mount, only one seeds": {func(f *fixture) {
			f.destination("twin", drive)
			f.intent("lib", f.row(dl{path: "/drive/lib/m.mkv", keep: true}))
			f.grant(owner, "lib")
			f.grant(other, "twin")
		}, map[int]bool{owner: yes, other: no}},
		"two publications on one row: the one mounted above": {func(f *fixture) {
			f.destination("far", "/drive/far")
			row := f.row(dl{path: "/drive/lib/m.mkv", keep: true})
			f.intent("lib", row)
			f.intent("far", row)
			f.grant(owner, "lib")
			f.grant(other, "far")
		}, map[int]bool{owner: yes, other: no}},
		"two publications, none mounted above: either": {func(f *fixture) {
			f.destination("far", "/drive/far")
			row := f.row(dl{path: "/old/m.mkv", keep: true})
			f.intent("lib", row)
			f.intent("far", row)
			f.grant(other, "far")
		}, map[int]bool{owner: no, other: yes}},
		"no publication: the closest mount": {func(f *fixture) {
			f.destination("inner", "/drive/lib/kids")
			f.row(dl{path: "/drive/lib/kids/m.mkv", keep: true})
			f.grant(owner, "lib")
			f.grant(other, "inner")
		}, map[int]bool{owner: no, other: yes}},
		"a sibling mount with a longer name": {func(f *fixture) {
			f.destination("lib2", "/drive/lib2")
			f.row(dl{path: "/drive/lib2/m.mkv", keep: true})
			f.grant(owner, "lib")
			f.grant(other, "lib2")
		}, map[int]bool{owner: no, other: yes}},
		"no mount above it: nobody by grant": {func(f *fixture) {
			f.row(dl{path: "/elsewhere/m.mkv", keep: true})
			f.grant(owner, "lib")
		}, map[int]bool{owner: no, boss: yes}},
		"someone else's link to the seed of another torrent": {func(f *fixture) {
			f.intent("lib", f.row(dl{hash: hashB, path: "/unmounted/m.mkv", keep: true}))
			f.row(dl{user: other, path: "/unmounted/m.mkv", linked: 1})
			f.grant(owner, "lib")
		}, map[int]bool{owner: yes, other: no}},
		"a link into the mount": {func(f *fixture) {
			f.row(dl{user: other, path: "/drive/lib/m.mkv", linked: 1})
			f.grant(owner, "lib")
		}, map[int]bool{owner: yes, other: no}},
		"a link to a NAS": {func(f *fixture) {
			f.row(dl{user: other, path: "/nas/m.mkv", linked: 1})
		}, map[int]bool{owner: yes, other: yes}},
		"a plain download moved into the mount": {func(f *fixture) {
			f.row(dl{user: other, path: "/drive/lib/m.mkv"})
		}, map[int]bool{owner: yes, other: yes}},
		"another file of the torrent": {func(f *fixture) {
			f.row(dl{file: 1, path: "/drive/lib/n.mkv", keep: true})
		}, map[int]bool{other: yes}},
		"a row under the old upper-case spelling": {func(f *fixture) {
			f.row(dl{hash: strings.ToUpper(hashA), path: "/drive/lib/m.mkv", keep: true})
		}, map[int]bool{other: no}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, false)
			f.destination("lib", drive)
			tc.set(f)
			f.want("", movie, tc.want)
		})
	}
}

// A path that was Drive's stays Drive's after its destination moves or goes.
func TestDrivePathsAreNeverForgotten(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.intent("lib", f.row(dl{hash: hashB, path: "/odd/place/n.mkv", keep: true}))
	if err := f.g.drive.learn(t.Context(), f.db); err != nil {
		t.Fatal(err)
	}
	f.row(dl{user: other, path: "/drive/lib/m.mkv", linked: 1})
	f.row(dl{user: other, file: 1, path: "/odd/place/n.mkv", linked: 1})
	f.sql(`UPDATE publication_drive_destinations SET seed_path = '/moved'`)
	f.want("mount moved", of(hashA, 0), map[int]bool{other: false, boss: true})
	f.sql(`UPDATE publication_intents SET seed_download_id = NULL`)
	f.sql(`DELETE FROM downloads WHERE keep_seeding`)
	f.sql(`DELETE FROM publication_drive_destinations`)
	f.want("destination gone", of(hashA, 0), map[int]bool{other: false, boss: true})
	f.want("seed gone", of(hashA, 1), map[int]bool{other: false, boss: true})
}

func TestOwnDownloadMustExist(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.row(dl{path: "/drive/lib/m.mkv", keep: true})
	f.row(dl{user: other, path: "/bulk/m.mkv"})
	movie := of(hashA, 0)
	f.want("file deleted", movie, map[int]bool{other: false})
	f.clock = f.clock.Add(presenceFor)
	f.disk["/bulk/m.mkv"] = errHung
	f.want("disk does not answer", movie, map[int]bool{other: true, owner: false})
}

// within and closest agree with the plain prefix rule on clean paths.
func TestClosestMount(t *testing.T) {
	name := func(n uint8) string { return string(rune('a' + n%3)) }
	join := func(parts []uint8) string {
		p := "/"
		for _, n := range parts {
			p = path.Join(p, name(n))
		}
		return p
	}
	check := func(a, b, file []uint8) bool {
		all := []destination{{logical: "a", root: join(a)}, {logical: "b", root: join(b)}, {logical: "none"}}
		at := join(file)
		best := 0
		for _, d := range all[:2] {
			if (d.root == "/" || at == d.root || strings.HasPrefix(at, d.root+"/")) && len(d.root) > best {
				best = len(d.root)
			}
		}
		got := closest(all, at)
		for _, d := range got {
			if len(d.root) != best {
				return false
			}
		}
		return (best > 0) == (len(got) > 0)
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 2000}); err != nil {
		t.Error(err)
	}
}
