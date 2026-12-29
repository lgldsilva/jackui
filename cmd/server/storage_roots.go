package main

import "github.com/lgldsilva/jackui/internal/config"

// promoteRoots lists the folders finished downloads may be moved to.
func promoteRoots(cfg *config.Config) (roots []string) {
	for _, d := range cfg.StreamSnapshot().PromoteDirs {
		roots = append(roots, d.Path)
	}
	return roots
}

// downloadStorageRoots lists, as configured right now, the external mounts and
// promote folders a finished download may live under besides the download dir.
func downloadStorageRoots(deps *appDeps) func() []string {
	return func() []string {
		roots := promoteRoots(deps.cfg)
		if deps.localBrowser != nil {
			for _, m := range deps.localBrowser.Config() {
				roots = append(roots, m.Path)
			}
		}
		return roots
	}
}
