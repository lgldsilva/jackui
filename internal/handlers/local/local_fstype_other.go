//go:build !linux

package local

// statRemoteFS has no portable statfs equivalent off Linux. JackUI ships and
// runs on Linux (Docker); on other OSes (dev on macOS) we conservatively report
// "not remote" so the cache button stays hidden rather than guessing wrong.
var statRemoteFS = func(string) (bool, error) { return false, nil }
