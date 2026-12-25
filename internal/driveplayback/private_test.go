package driveplayback

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

const newcomer = 14

// newPrivate is the common fixture plus a private destination that everybody
// was granted, where owner (u11) and other (u12) hold a folder.
func newPrivate(t *testing.T, edge bool) *fixture {
	t.Helper()
	f := newFixture(t, edge)
	f.sql(`INSERT INTO users (id, username, password_hash, role, status) VALUES (14, 'u14', 'x', 'user', 'active')`)
	f.sql(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user) VALUES ('acct', 'privado', 'fp', '/mnt/privado', true)`)
	f.sql(`INSERT INTO publication_user_folders (folder, fold_key, user_id) VALUES ('u11', 'u11', 11), ('u12', 'u12', 12)`)
	for _, u := range []int{owner, other, newcomer} {
		f.grant(u, "privado")
	}
	privateroots.Default.Replace([]string{"/mnt/privado"})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	return f
}

// privateIntent is a file of user already on Drive in their folder.
func (f *fixture) privateIntent(user int, dir, source string) {
	f.t.Helper()
	f.next++
	f.sql(`INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version, destination_id,
		target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, remote_dir, remote_account_id,
		remote_object_id, remote_version, verification_method, verification_algorithm, verification_digest, verified_at)
		VALUES ('q'||$1::text, 'q'||$1::text, $2, 'node-a', $3, 'q'||$1::text, 'v1', 'privado', 'acct', 5, 'sha256', repeat('a', 64), 'remote_verified', 1, 'x', $4,
		'acct', 'oq'||$1::text, 'rev', 'exact_version_full_read', 'sha256', repeat('a', 64), now())`, strconv.Itoa(f.next), user, source, dir)
}

func TestAPrivateCopyOpensOnlyToItsOwner(t *testing.T) {
	f := newPrivate(t, false)
	f.row(dl{user: owner, path: "/mnt/privado/u11/a.mkv", keep: true})
	f.row(dl{user: owner, hash: hashB, path: "/mnt/privado/deleted/b.mkv", keep: true})
	f.want("file", of(hashA, 0), map[int]bool{owner: true, other: false, newcomer: false, boss: true})
	f.want("picture", target{hash: of(hashA, 0).hash, art: true}, map[int]bool{owner: true, other: false, boss: true})
	f.want("a folder nobody holds", of(hashB, 0), map[int]bool{owner: false, other: false, boss: true})

	f.sql(`DELETE FROM publication_drive_grants WHERE user_id = 11`)
	f.want("grant taken away", of(hashA, 0), map[int]bool{owner: false, boss: true})
}

func TestTwoPrivateCopiesOpenToBoth(t *testing.T) {
	f := newPrivate(t, false)
	f.row(dl{user: owner, path: "/mnt/privado/u11/a.mkv", keep: true})
	f.row(dl{user: other, path: "/mnt/privado/u12/a.mkv", keep: true})
	f.want("both seed", of(hashA, 0), map[int]bool{owner: true, other: true, newcomer: false})
}

// A copy of one's own that is on Drive but not seeded has no downloads row.
func TestAPublishedCopyOpensWhileAnotherIsSeeded(t *testing.T) {
	for _, source := range []string{"swarm/" + hashA + "/3", "torrent/" + hashA + "/3"} {
		t.Run(source[:5], func(t *testing.T) {
			f := newPrivate(t, false)
			f.row(dl{user: owner, file: 3, path: "/mnt/privado/u11/a.mkv", keep: true})
			f.privateIntent(other, "u12", source)
			f.want("a published copy", of(hashA, 3), map[int]bool{owner: true, other: true, newcomer: false})
			f.want("the picture", target{hash: of(hashA, 3).hash, art: true}, map[int]bool{other: true, newcomer: false})
			f.row(dl{user: owner, file: 4, path: "/mnt/privado/u11/b.mkv", keep: true})
			f.want("another file of the torrent", of(hashA, 4), map[int]bool{owner: true, other: false})
			f.sql(`DELETE FROM publication_drive_grants WHERE user_id = 12`)
			f.want("without the grant", of(hashA, 3), map[int]bool{other: false})
		})
	}
}

func TestPrivateCopyOnTheEdge(t *testing.T) {
	f := newPrivate(t, true)
	f.disk["/mnt/privado/u11/a.mkv"] = nil
	f.row(dl{user: owner, path: "/mnt/privado/u11/a.mkv", keep: true})
	f.want("edge", of(hashA, 0), map[int]bool{owner: true, other: false, boss: true})
}

func TestHiddenActive(t *testing.T) {
	f := newPrivate(t, false)
	ctx := context.Background()
	hashC := "cccccccccccccccccccccccccccccccccccccccc"
	f.row(dl{user: owner, path: "/mnt/privado/u11/a.mkv", keep: true})
	f.row(dl{user: owner, hash: hashB, path: "/mnt/privado/u11/b.mkv", keep: true})
	f.row(dl{user: other, hash: hashB, path: "/bulk/u12/b.mkv"})
	hashD := "dddddddddddddddddddddddddddddddddddddddd" // "I already have this file"
	f.row(dl{user: owner, hash: hashD, path: "/mnt/privado/u11/d.mkv", linked: 1})
	all := []string{hashA, hashB, hashC, hashD}
	for user, want := range map[int]bool{owner: false, other: true, newcomer: true, boss: false} {
		got := f.g.HiddenActive(ctx, user, all)
		if got[hashA] != want || got[hashD] != want || got[hashB] || got[hashC] {
			t.Errorf("user %d: hidden = %v, want %s hidden = %v and nothing else", user, got, hashA[:4], want)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if got := f.g.HiddenActive(gone, other, all); len(got) != 2 {
		t.Errorf("the last reading is reused for a while: %v", got)
	}
	f.g.active.known = nil
	if got := f.g.HiddenActive(gone, other, all); len(got) != len(all) {
		t.Errorf("not checked must read as hidden: %v", got)
	}
	privateroots.Default.Replace(nil)
	if got := f.g.HiddenActive(gone, other, all); got != nil {
		t.Errorf("without a private destination nothing changes: %v", got)
	}
}

func TestPrivateCopyOutageIsNotARefusal(t *testing.T) {
	f := newPrivate(t, false)
	f.row(dl{user: owner, path: "/mnt/privado/u11/a.mkv", keep: true})
	copies, err := f.g.copiesOf(context.Background(), of(hashA, 0))
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := f.g.granted(gone, question{user: owner, target: of(hashA, 0), copies: copies}); ok || !errors.Is(err, context.Canceled) {
		t.Errorf("granted = %v, %v; want an outage", ok, err)
	}
}
