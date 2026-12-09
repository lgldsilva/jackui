package db

import (
	"io/fs"
	"strings"
	"testing"
)

// TestMigrationVersionsAreUnique guards against two branches adding migrations
// with the same number: golang-migrate would refuse to start (or one schema
// would be silently skipped on a database already past that version). Every
// version must own exactly one up and one down file.
func TestMigrationVersionsAreUnique(t *testing.T) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]string{}
	for _, e := range entries {
		num, rest, ok := strings.Cut(e.Name(), "_")
		if !ok {
			t.Fatalf("migration %q has no version prefix", e.Name())
		}
		dir := "up"
		if strings.HasSuffix(rest, ".down.sql") {
			dir = "down"
		}
		files[num+"/"+dir] = append(files[num+"/"+dir], e.Name())
	}
	for key, names := range files {
		if len(names) != 1 {
			t.Errorf("migration version %s has %d files: %v", key, len(names), names)
		}
	}
}
