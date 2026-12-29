package driveplayback

import "context"

// The export handler checks ownership and folder rules separately. Only the
// caller's own links and the active handle can supply a Drive path there.
// Another user's seed or an old HLS session must not block a local download.
func (g *Guard) exportCopies(ctx context.Context, t target, user int) ([]driveCopy, error) {
	rows, err := g.rows(ctx, t)
	if err != nil {
		return nil, err
	}
	read, err := g.readBy(t)
	if err != nil {
		return nil, err
	}
	if len(read) > 0 {
		// FileDownloadDeps.mayRead never exports a shared handle's disk
		// path. Its grant must not gate a different, local file.
		only, err := g.Downloads.OnlyOwner(ctx, user, t.hash.HexString())
		if err != nil {
			return nil, err
		}
		if !only {
			read = nil
		}
	}
	var own []row
	for _, r := range rows {
		if r.user == user && !r.keep {
			own = append(own, r)
		}
	}
	paths, err := g.drivePaths(ctx, t, own, read)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	present, _ := g.here(paths)
	return g.resolve(ctx, t, present)
}
