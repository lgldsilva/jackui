package publicationrequest

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The page needs to know which episode failed or was already on Drive, and
// where: a published file keeps its folder whatever the new request asks.
func TestDirectBatchReportsFilesNotCreated(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 6, 3)
	e := newBatchEnv(t, doc, hash, false)
	req := DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{0, 1}, Account: "a", Logical: "l", Subdir: "Show/Season 01"}
	if p, _, _ := runBatch(t, e.svc, 5, req); p.Created != 2 || p.Files != nil {
		t.Fatalf("first run: %+v", p)
	}
	req.FileIndices, req.Subdir = []int{1, 2, 3, 99}, "Show"
	p, _, got := runBatch(t, e.svc, 5, req)
	if p.Created != 1 || p.Existing != 1 || p.Skipped != 1 || p.Failed != 1 || len(p.Files) != 3 {
		t.Fatalf("second run: %+v", p)
	}
	byIndex := map[int]FileResult{}
	for _, f := range p.Files {
		byIndex[f.Index] = f
	}
	if f := byIndex[1]; f.Err != nil || !strings.HasPrefix(f.Folder, "Show/Season 01/") {
		t.Errorf("published before: %+v", f)
	}
	if f := byIndex[3]; !f.Skipped || f.Err != nil {
		t.Errorf("empty file: %+v", f)
	}
	if f := byIndex[99]; !errors.Is(f.Err, ErrNotReady) {
		t.Errorf("refused: %+v", f)
	}
	for _, in := range got {
		if strings.HasSuffix(in.AssetID, ":2") && strings.HasPrefix(in.RemoteDir, "Show/Season") {
			t.Errorf("the new file went to %q", in.RemoteDir)
		}
	}
	req.Subdir = "../up"
	if _, err := e.svc.PrepareDirectBatch(context.Background(), 5, req); !errors.Is(err, ErrInvalid) {
		t.Errorf("subdir outside the destination: %v", err)
	}
}

func TestDirectBatchListsNoFilesWhenHuge(t *testing.T) {
	doc, hash, _ := syntheticPack(t, MaxFileResults+1)
	e := newBatchEnv(t, doc, hash, false)
	req := DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"}
	runBatch(t, e.svc, 5, req)
	if p, _, _ := runBatch(t, e.svc, 5, req); p.Existing != MaxFileResults+1 || p.Files != nil {
		t.Fatalf("existing=%d files=%d", p.Existing, len(p.Files))
	}
}
