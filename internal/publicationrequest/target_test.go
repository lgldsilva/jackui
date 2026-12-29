package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type fakeNodes struct {
	known  map[string]bool
	err    error
	shared map[metainfo.Hash][]byte
	putErr error
}

func (f fakeNodes) Known(_ context.Context, id string) (bool, error) { return f.known[id], f.err }

func (f fakeNodes) PutMetainfo(_ context.Context, h metainfo.Hash, doc []byte) error {
	if f.putErr != nil {
		return f.putErr
	}
	if f.shared != nil {
		f.shared[h] = doc
	}
	return nil
}

func armNodes() fakeNodes {
	return fakeNodes{known: map[string]bool{"arm": true}, shared: map[metainfo.Hash][]byte{}}
}

func directReq(h string) DirectRequest {
	return DirectRequest{InfoHash: h, FileIndex: 1, Account: "acct@example.com", Logical: "library"}
}

// A picked node becomes the intent's source node (the one that claims it)
// and is recorded as the user's choice; automatic stays this node, unpinned.
func TestPublishDirectOnAPickedNode(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		target, wantSource, wantTarget string
	}{
		"automatic":       {target: "", wantSource: "node-pub", wantTarget: ""},
		"automatic blank": {target: "  ", wantSource: "node-pub", wantTarget: ""},
		"this node":       {target: "node-pub", wantSource: "node-pub", wantTarget: "node-pub"},
		"another node":    {target: "arm", wantSource: "arm", wantTarget: "arm"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDirectEnv(t, false)
			e.svc.cfg.Nodes = armNodes()
			r := directReq(e.hash.HexString())
			r.TargetNode = tc.target
			in, err := e.svc.PublishDirect(ctx, 5, r)
			if err != nil {
				t.Fatal(err)
			}
			if in.SourceNodeID != tc.wantSource || in.TargetNodeID != tc.wantTarget {
				t.Fatalf("source=%q target=%q, want %q/%q", in.SourceNodeID, in.TargetNodeID, tc.wantSource, tc.wantTarget)
			}
		})
	}
}

func TestPublishDirectRefusesABadTargetNode(t *testing.T) {
	ctx := context.Background()
	lookup := errors.New("db down")
	for name, tc := range map[string]struct {
		nodes  NodeDirectory
		target string
		want   error
	}{
		"malformed":    {nodes: fakeNodes{}, target: "Bad Node", want: ErrInvalid},
		"unknown":      {nodes: fakeNodes{known: map[string]bool{"arm": true}}, target: "ghost", want: ErrUnknownNode},
		"no directory": {nodes: nil, target: "arm", want: ErrUnknownNode},
		"lookup fails": {nodes: fakeNodes{err: lookup}, target: "arm", want: lookup},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDirectEnv(t, false)
			e.svc.cfg.Nodes = tc.nodes
			r := directReq(e.hash.HexString())
			r.TargetNode = tc.target
			if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
			if e.resolver.calls != 0 {
				t.Fatal("a refused target still resolved the metainfo")
			}
			if list, _ := e.store.ForOwner(ctx, 5, 10, nil); len(list) != 0 {
				t.Fatalf("a refused target created %d intents", len(list))
			}
		})
	}
}

// Another node's policy is unknown here: a private torrent is never sent to
// it, even from a node that publishes private torrents itself.
func TestPublishDirectNeverSendsAPrivateTorrentToAnotherNode(t *testing.T) {
	ctx := context.Background()
	priv := privateTorrent(t)
	mi, err := metainfo.Load(bytes.NewReader(priv))
	if err != nil {
		t.Fatal(err)
	}
	h := mi.HashInfoBytes().HexString()
	e := newDirectEnv(t, false, priv)
	e.svc.cfg.Nodes = armNodes()
	r := DirectRequest{InfoHash: h, Account: "acct@example.com", Logical: "library", TargetNode: "arm"}
	if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, ErrPrivate) {
		t.Fatalf("private to another node err=%v, want ErrPrivate", err)
	}
	r.TargetNode = ""
	if _, err := e.svc.PublishDirect(ctx, 5, r); err != nil {
		t.Fatalf("private on this node (which allows them): %v", err)
	}
}

// The picked node gets the .torrent through the database; this node's own
// intents share nothing; a failed share creates nothing.
func TestPublishDirectSharesTheTorrentWithThePickedNode(t *testing.T) {
	ctx := context.Background()
	e := newDirectEnv(t, false)
	nodes := armNodes()
	e.svc.cfg.Nodes = nodes
	r := directReq(e.hash.HexString())
	if _, err := e.svc.PublishDirect(ctx, 5, r); err != nil || len(nodes.shared) != 0 {
		t.Fatalf("automatic: err=%v shared=%d, want nothing shared", err, len(nodes.shared))
	}
	e = newDirectEnv(t, false)
	e.svc.cfg.Nodes = nodes
	r.TargetNode = "arm"
	if _, err := e.svc.PublishDirect(ctx, 5, r); err != nil || len(nodes.shared[e.hash]) == 0 {
		t.Fatalf("picked arm: err=%v, want the .torrent shared", err)
	}
	e = newDirectEnv(t, false)
	boom := errors.New("db down")
	e.svc.cfg.Nodes = fakeNodes{known: map[string]bool{"arm": true}, putErr: boom}
	if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, boom) {
		t.Fatalf("failed share err=%v, want %v", err, boom)
	}
	if list, _ := e.store.ForOwner(ctx, 5, 10, nil); len(list) != 0 {
		t.Fatalf("a failed share created %d intents", len(list))
	}
}

// Asking again for the same file with another node is never silently
// ignored: a live publication elsewhere is refused, a cancelled one moves
// to the node asked for now (e.g. the first node is gone).
func TestPublishDirectAgainWithAnotherNode(t *testing.T) {
	ctx := context.Background()
	e := newDirectEnv(t, false)
	e.svc.cfg.Nodes = armNodes()
	r := directReq(e.hash.HexString())
	auto, err := e.svc.PublishDirect(ctx, 5, r)
	if err != nil || auto.SourceNodeID != "node-pub" {
		t.Fatalf("automatic: %+v err=%v", auto, err)
	}
	r.TargetNode = "arm"
	if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, ErrOtherNode) {
		t.Fatalf("picking arm while it runs on node-pub err=%v, want ErrOtherNode", err)
	}
	r.TargetNode = ""
	if same, err := e.svc.PublishDirect(ctx, 5, r); err != nil || same.ID != auto.ID || same.SourceNodeID != "node-pub" {
		t.Fatalf("automatic again: %+v err=%v, want the running intent", same, err)
	}
	if _, err := e.store.Cancel(ctx, 5, auto.ID); err != nil {
		t.Fatal(err)
	}
	r.TargetNode = "arm"
	moved, err := e.svc.PublishDirect(ctx, 5, r)
	if err != nil || moved.ID != auto.ID || moved.SourceNodeID != "arm" || moved.TargetNodeID != "arm" || moved.State != publicationintent.Staged {
		t.Fatalf("cancelled then picked arm: %+v err=%v, want it staged on arm", moved, err)
	}
	if again, err := e.svc.PublishDirect(ctx, 5, r); err != nil || again.SourceNodeID != "arm" {
		t.Fatalf("arm again: %+v err=%v, want the arm intent", again, err)
	}
	if _, err := e.store.Cancel(ctx, 5, auto.ID); err != nil {
		t.Fatal(err)
	}
	r.TargetNode = ""
	back, err := e.svc.PublishDirect(ctx, 5, r)
	if err != nil || back.SourceNodeID != "node-pub" || back.TargetNodeID != "" {
		t.Fatalf("cancelled on arm then automatic: %+v err=%v, want it back on node-pub", back, err)
	}
}

// A file already published from a completed download on this node is not
// moved: picking another node for it is refused.
func TestPublishDirectRefusesAnotherNodeForALocalPublication(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, nil)
	local, err := e.svc.PublishDownload(ctx, 5, 1, "acct@example.com", "library")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.cfg.Resolver = &fakeResolver{}
	e.svc.cfg.Nodes = armNodes()
	r := directReq(e.hash.HexString())
	r.TargetNode = "arm"
	if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, ErrOtherNode) {
		t.Fatalf("err=%v, want ErrOtherNode", err)
	}
	r.TargetNode = ""
	if got, err := e.svc.PublishDirect(ctx, 5, r); err != nil || got.ID != local.ID {
		t.Fatalf("automatic: %+v err=%v, want the local publication", got, err)
	}
}
