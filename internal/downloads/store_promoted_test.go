package downloads

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// A promotion records its new place only on the row it planned with.
func TestSetPromotedPath(t *testing.T) {
	s, ctx := newTestStore(t), t.Context()
	for name, change := range map[string]string{
		"unchanged":       "",
		"moved elsewhere": `UPDATE downloads SET file_path='/other' WHERE id=?`,
		"seeds a Drive":   `UPDATE downloads SET keep_seeding=TRUE WHERE id=?`,
		"linked":          `UPDATE downloads SET linked=1 WHERE id=?`,
		"removed":         `DELETE FROM downloads WHERE id=?`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM downloads`); err != nil {
				t.Fatal(err)
			}
			d, err := s.Create(ctx, Download{UserID: 1, InfoHash: strings.Repeat("ab", 20), Magnet: "m"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetFilePath(ctx, 1, d.ID, "/old"); err != nil {
				t.Fatal(err)
			}
			d.FilePath = "/old"
			if change == "" {
				if err := s.SetPromotedPath(ctx, *d, "/new"); err != nil {
					t.Fatal(err)
				}
				if got, err := s.Get(ctx, 1, d.ID); err != nil || got.FilePath != "/new" {
					t.Fatalf("path = %+v, %v", got, err)
				}
				return
			}
			if _, err := s.db.ExecContext(ctx, change, d.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.SetPromotedPath(ctx, *d, "/new"); !errors.Is(err, sql.ErrNoRows) {
				t.Errorf("err = %v, want ErrNoRows", err)
			}
			if got, err := s.Get(ctx, 1, d.ID); err == nil && got.FilePath == "/new" {
				t.Error("the row was pointed at the new place")
			}
		})
	}
}
