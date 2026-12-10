package atrestfs

import "sync/atomic"

// faultHook, when set, runs at every durable step of a namespace write (after
// a directory is created, after a temp file is written, after each rename and
// index update). It is nil in production; crash-injection tests install one
// that kills the process there, to prove every step leaves a recoverable tree.
var faultHook atomic.Pointer[func(point string)]

// SetFaultHook installs fn as the fault hook and returns a function that
// restores the previous one. Test-only: production code never calls it.
func SetFaultHook(fn func(point string)) (restore func()) {
	prev := faultHook.Swap(&fn)
	return func() { faultHook.Store(prev) }
}

// fault reports a durable step to the hook, when one is installed.
func fault(point string) {
	if fn := faultHook.Load(); fn != nil && *fn != nil {
		(*fn)(point)
	}
}
