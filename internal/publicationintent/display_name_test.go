package publicationintent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// The display name (migration 0026) is what the provider names the remote
// object: it is persisted with the intent and read back by every scan, and
// an intent without one (older rows) reads back as "".
func TestPostgresDisplayNameRoundTrip(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := torrentFixture("pub-named")
	in.DisplayName = "Big Buck Bunny (2008).mkv"
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if created.DisplayName != in.DisplayName {
		t.Fatalf("Create returned name %q, want %q", created.DisplayName, in.DisplayName)
	}
	got, err := store.Get(ctx, in.ID)
	if err != nil || got.DisplayName != in.DisplayName {
		t.Fatalf("Get name=%q err=%v, want %q", got.DisplayName, err, in.DisplayName)
	}
	// A line separator is not a control character to Go nor to the schema.
	sep := torrentFixture("pub-sep")
	sep.DisplayName = "line\u2028sep.mkv"
	if out, err := store.Create(ctx, sep); err != nil || out.DisplayName != sep.DisplayName {
		t.Fatalf("U+2028 name: %q err=%v", out.DisplayName, err)
	}
	// The schema itself refuses a C1 control character (locale-independent).
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET display_name = $1 WHERE id = $2`, "bad\u0085.mkv", sep.ID); err == nil {
		t.Fatal("the schema accepted a C1 control character")
	}
	plain := torrentFixture("pub-unnamed")
	if out, err := store.Create(ctx, plain); err != nil || out.DisplayName != "" {
		t.Fatalf("unnamed intent: name=%q err=%v", out.DisplayName, err)
	}
}

// A name the provider could not use as one object name is refused before
// any row is written.
func TestPostgresDisplayNameRefusesPathsAndOversize(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, bad := range map[string]string{
		"slash":     "dir/file.mkv",
		"control":   "file\x00.mkv",
		"newline":   "file\n.mkv",
		"c1":        "file\u0085.mkv",
		"oversize":  strings.Repeat("a", 1025),
		"dot":       ".",
		"dotdot":    "..",
		"blank pad": "  ",
	} {
		in := torrentFixture("pub-bad-" + strings.ReplaceAll(name, " ", "-"))
		in.DisplayName = bad
		if _, err := store.Create(ctx, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Create err=%v, want ErrInvalid", name, err)
		}
		if _, err := store.Get(ctx, in.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: a row survived the refusal (Get err=%v)", name, err)
		}
	}
}
