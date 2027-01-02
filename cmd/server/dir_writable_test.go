package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirWritable_LeavesTheUsersFilesAlone(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, ".jackui-wtest")
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !dirWritable(dir) {
		t.Fatal("a writable folder was refused")
	}
	if got, err := os.ReadFile(mine); err != nil || string(got) != "mine" {
		t.Errorf("the user's file = %q, %v", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the probe left %d entries", len(entries))
	}
	if dirWritable("") || dirWritable(filepath.Join(dir, "missing")) {
		t.Error("a folder that is not there was accepted")
	}
}
