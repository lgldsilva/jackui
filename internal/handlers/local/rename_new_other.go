//go:build !linux

package local

func renameNew(src, dst string) error { return renameAbsent(src, dst) }
