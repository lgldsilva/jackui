package encmigrate

import "github.com/lgldsilva/jackui/internal/atrestfs"

// faultHook, when set (crash-injection tests only), runs at every durable
// step of a migration: after each chunk, the staged write, the verification,
// the commit and each adopted directory (plus the namespace's own points, see
// atrestfs.SetFaultHook). Nil in production.
var faultHook func(point string)

// fault reports a durable step to the hook, when one is installed.
func fault(point string) {
	if faultHook != nil {
		faultHook(point)
	}
}

// installFaults routes both this package's and the namespace's durable steps
// to fn, and returns the restore function.
func installFaults(fn func(point string)) (restore func()) {
	prev := faultHook
	faultHook = fn
	restoreNS := atrestfs.SetFaultHook(fn)
	return func() {
		faultHook = prev
		restoreNS()
	}
}
