package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func TestPublishDownloadRefusesProtectedOnlyAfterAuthorization(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.cfg.Protected = func(h metainfo.Hash) bool { return h == e.hash }
	for _, tc := range []struct {
		user int64
		want error
	}{{6, ErrNotFound}, {5, ErrProtected}} {
		if _, err := e.svc.PublishDownload(t.Context(), tc.user, 1, "acct", "library"); !errors.Is(err, tc.want) {
			t.Errorf("user %d: %v, want %v", tc.user, err, tc.want)
		}
	}
	if list, err := e.store.ForOwner(t.Context(), 5, 10, nil); err != nil || len(list) != 0 {
		t.Fatalf("intents=%d err=%v, want no local publications", len(list), err)
	}
}

func TestPublishDownloadChecksTheAdmittedPrivateFlag(t *testing.T) {
	doc := privateTorrent(t)
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes()
	e := newBatchEnv(t, doc, hash, false)
	e.cache[hash] = doc
	e.svc.cfg.Downloads = fakeDownloads{1: {UserID: 5, InfoHash: hash.HexString(), FileSize: 20_000, Status: downloads.StatusCompleted}}
	e.svc.cfg.Protected = func(metainfo.Hash) bool { return false }
	if _, err := e.svc.PublishDownload(t.Context(), 5, 1, "acct", "library"); !errors.Is(err, ErrProtected) {
		t.Fatalf("private metainfo even when the handle is gone: %v", err)
	}
}

func TestDirectBatchCannotRequeueProtectedLocalIntent(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	local, err := e.svc.PublishDownload(ctx, 5, 1, "acct", "library")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Cancel(ctx, 5, local.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.cfg.Resolver = &fakeResolver{}
	e.svc.cfg.Protected = func(h metainfo.Hash) bool { return h == e.hash }
	req := DirectBatchRequest{InfoHash: e.hash.HexString(), Account: "acct", Logical: "library", All: true}
	p, _, got := runBatch(t, e.svc, 5, req)
	if p.Created != 1 || p.Failed != 1 || !errors.Is(p.FirstError, ErrProtected) || len(got) != 1 || !IsSwarmSource(got[0].SourcePath) {
		t.Fatalf("batch=%+v returned=%d, want only the fresh swarm intent", p, len(got))
	}
	if in, err := e.store.Get(ctx, local.ID); err != nil || in.State != publicationintent.Failed {
		t.Fatalf("local state=%s err=%v, want still failed", in.State, err)
	}
}

func TestPublishDownloadChecksTheOwnersRecordedSources(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.cfg.CheckRecorded = func(_ context.Context, owner int64, hash string) error {
		if owner != 5 || hash != e.hash.HexString() {
			t.Fatalf("checking wrong source: owner=%d hash=%s", owner, hash)
		}
		return publicationintent.ErrProtectedSource
	}
	if _, err := e.svc.PublishDownload(t.Context(), 5, 1, "acct", "library"); !errors.Is(err, ErrProtected) {
		t.Fatalf("recorded magnet: %v", err)
	}
}
