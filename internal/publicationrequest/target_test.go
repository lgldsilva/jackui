package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

type fakeNodes struct {
	known map[string]bool
	err   error
}

func (f fakeNodes) Known(_ context.Context, id string) (bool, error) { return f.known[id], f.err }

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
			e.svc.cfg.Nodes = fakeNodes{known: map[string]bool{"arm": true}}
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
			if list, _ := e.store.ForOwner(ctx, 5, 10); len(list) != 0 {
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
	e.svc.cfg.Nodes = fakeNodes{known: map[string]bool{"arm": true}}
	r := DirectRequest{InfoHash: h, Account: "acct@example.com", Logical: "library", TargetNode: "arm"}
	if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, ErrPrivate) {
		t.Fatalf("private to another node err=%v, want ErrPrivate", err)
	}
	r.TargetNode = ""
	if _, err := e.svc.PublishDirect(ctx, 5, r); err != nil {
		t.Fatalf("private on this node (which allows them): %v", err)
	}
}
