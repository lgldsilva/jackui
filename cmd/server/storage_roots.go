package main

// downloadStorageRoots lists, as configured right now, the external mounts and
// promote folders a finished download may live under besides the download dir.
func downloadStorageRoots(deps *appDeps) func() []string {
	return func() []string {
		var roots []string
		for _, d := range deps.cfg.StreamSnapshot().PromoteDirs {
			roots = append(roots, d.Path)
		}
		if deps.localBrowser != nil {
			for _, m := range deps.localBrowser.Config() {
				roots = append(roots, m.Path)
			}
		}
		return roots
	}
}
