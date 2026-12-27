package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestLocalPublicationChecksRecordedSourcesForItsOwner(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5, 6)
	ctx := t.Context()
	q := `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, active_magnet)
	      VALUES (5,$1,1,'a',3,'a','public','protected'), (6,$1,1,'b',3,'b','public','public')`
	if _, err := db.ExecContext(ctx, q, strings.Replace(activateHash, "a", "A", 1)); err != nil {
		t.Fatal(err)
	}
	tor := &fakeTorrents{}
	inner := &fakeInner{log: tor}
	sources := recordedMagnets{db, tor.ProtectedMagnet}
	s := activatingStager{inner: inner, origins: fakeOrigins{}, torrents: tor, loadRecorded: sources.checked}
	req := publicationintent.ObservedRequest{OwnerID: 5, IntentID: "intent", AccountID: "account", DestinationID: "dest", Key: "key",
		Origin: publicationintent.OriginIdentity{InfoHash: activateHash, FileIndex: 1, Length: 3}}
	if _, err := publicationintent.ObservePass(ctx, s, req, nil); !errors.Is(err, publicationintent.ErrProtectedSource) || len(tor.events) != 0 {
		t.Fatalf("protected source on resume: %v, events=%v", err, tor.events)
	}
	if err := sources.check(ctx, 6, activateHash); err != nil {
		t.Fatalf("an unrelated owner was blocked: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE downloads SET magnet='protected',active_magnet='' WHERE user_id=5`); err != nil {
		t.Fatal(err)
	}
	if err := sources.check(ctx, 5, activateHash); !errors.Is(err, publicationintent.ErrProtectedSource) {
		t.Fatalf("original tracker: %v", err)
	}
}

// The download row is the only copy of this tracker. The current policy
// changes while the streamer is fetching metadata for the active handle.
type changingPolicy struct {
	fakeTorrents
	enabled bool
}

func (s *changingPolicy) ProtectedMagnet(raw string) bool { return s.enabled && raw == "new-tracker" }

func (s *changingPolicy) EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error) {
	s.enabled = true
	return s.fakeTorrents.EnsureActive(ctx, magnet)
}

func (s *changingPolicy) ServeLoopback(h metainfo.Hash, index int, recorded ...string) (func(), error) {
	for _, raw := range recorded {
		if s.ProtectedMagnet(raw) {
			return nil, streamer.ErrProtectedTorrent
		}
	}
	return s.fakeTorrents.ServeLoopback(h, index)
}

func TestLocalPublicationRechecksRecordedPolicyAfterActivation(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5)
	ctx := t.Context()
	q := `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, active_magnet)
	      VALUES (5,$1,1,'a',3,'a','public','new-tracker')`
	if _, err := db.ExecContext(ctx, q, activateHash); err != nil {
		t.Fatal(err)
	}
	tor := &changingPolicy{}
	inner := &fakeInner{log: &tor.fakeTorrents}
	sources := recordedMagnets{db, tor.ProtectedMagnet}
	s := activatingStager{inner: inner, origins: fakeOrigins{}, torrents: tor, loadRecorded: sources.checked}
	req := publicationintent.ObservedRequest{OwnerID: 5, IntentID: "intent", AccountID: "account", DestinationID: "dest", Key: "key",
		Origin: publicationintent.OriginIdentity{InfoHash: activateHash, FileIndex: 1, Length: 3}}
	_, err := publicationintent.ObservePass(ctx, s, req, nil)
	if !errors.Is(err, publicationintent.ErrProtectedSource) || !tor.enabled || inner.calls != 0 || len(tor.events) != 3 || !strings.HasPrefix(tor.events[2], "release ") {
		t.Fatalf("err=%v, events=%v, want refusal after activation and before opening the body", err, tor.events)
	}
}

func TestLocalPublicationChecksLegacySeedBeforeActivation(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet)
		VALUES (5,$1,1,'a',3,'a','public')`, activateHash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO seeds (info_hash, magnet) VALUES ($1,'protected'),($2,'protected')`,
		strings.ToUpper(activateHash), strings.Repeat("f", 40)); err != nil {
		t.Fatal(err)
	}
	tor := &fakeTorrents{}
	sources := recordedMagnets{db, tor.ProtectedMagnet}
	if err := sources.check(ctx, 5, activateHash); !errors.Is(err, publicationintent.ErrProtectedSource) {
		t.Fatalf("protected seed with a public download: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE seeds SET magnet='public' WHERE info_hash=$1`, strings.ToUpper(activateHash)); err != nil {
		t.Fatal(err)
	}
	if err := sources.check(ctx, 5, activateHash); err != nil {
		t.Fatalf("public seed with an unrelated protected seed: %v", err)
	}
}
