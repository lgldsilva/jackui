package main

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// publicationHost is what the pipeline takes from the rest of the server.
type publicationHost struct {
	// dataDir is the streamer's DataDir (cached .torrent files live in
	// <dataDir>/.metainfo); peerPort the node's own BitTorrent port.
	dataDir  string
	peerPort int
	torrents torrentActivator
	access   publicationAccess
}

// publicationAccess is the access policy as the pipeline asks it: at the
// request and again by the queue, which runs long after the request that fed
// it. The zero value allows everything (authentication off).
type publicationAccess struct {
	// account: may the user publish to Drive at all, right now.
	account func(ctx context.Context, userID int64) (bool, error)
	// source: may the user publish the file at path on this node's disks
	// (the folder rules).
	source func(ctx context.Context, userID int64, path string) (bool, error)
}

func accessForPublication(deps *appDeps) publicationAccess {
	acc := deps.access
	if acc == nil {
		return publicationAccess{}
	}
	return publicationAccess{
		account: func(ctx context.Context, userID int64) (bool, error) { return acc.DriveAllowed(ctx, int(userID)) },
		source: func(ctx context.Context, userID int64, path string) (bool, error) {
			return acc.DriveSourceAllowed(ctx, int(userID), path)
		},
	}
}

// completedSources tells where an owner's finished copy of a torrent file is
// kept (downloads.Store).
type completedSources interface {
	SourcePaths(ctx context.Context, userID int, infoHash string, fileIndex int) ([]string, error)
}

// sourceGuard is the Executor's SourceGuard. An intent read from a completed
// download is published only while every folder holding the owner's copy lets
// the owner publish from it; a swarm intent reads no file of this node. A
// refusal is not terminal: the worker asks again later.
func (p publicationAccess) sourceGuard(dls completedSources) func(context.Context, publicationintent.Intent) error {
	if p.source == nil || dls == nil {
		return nil
	}
	return func(ctx context.Context, in publicationintent.Intent) error {
		hash, index, ok := publicationrequest.LocalSource(in.SourcePath)
		if !ok {
			return nil
		}
		paths, err := dls.SourcePaths(ctx, int(in.OwnerID), hash, index)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			// The record of the copy is gone (removed while the intent waited):
			// asked without a path, which an active policy cannot approve.
			paths = []string{""}
		}
		return p.allowsEvery(ctx, in.OwnerID, paths)
	}
}

// allowsEvery is nil when the policy lets the owner publish from every path.
func (p publicationAccess) allowsEvery(ctx context.Context, owner int64, paths []string) error {
	for _, path := range paths {
		allowed, err := p.source(ctx, owner, path)
		if err != nil {
			return err
		}
		if !allowed {
			return fmt.Errorf("%w: no folder holding the file allows publication", publicationintent.ErrAuthorizationRefused)
		}
	}
	return nil
}

// publicationSourceGuard builds the Executor's SourceGuard over the downloads
// table; nil without an access policy.
func publicationSourceGuard(db *sql.DB, access publicationAccess) (func(context.Context, publicationintent.Intent) error, error) {
	if access.source == nil {
		return nil, nil
	}
	dls, err := downloads.New(db)
	if err != nil {
		return nil, err
	}
	return access.sourceGuard(dls), nil
}
