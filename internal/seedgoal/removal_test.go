package seedgoal

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestGoalRemovalWithoutPublications(t *testing.T) {
	db := goalDB(t, 0)
	for name, setup := range map[string]string{
		"unrelated": `INSERT INTO seed_goals(user_id,info_hash) VALUES(2,$1)`,
		"ledger":    `INSERT INTO seed_goals(user_id,info_hash) VALUES(1,$1)`,
		"drive":     `INSERT INTO publication_tracker_domains VALUES(1,$1,'amigos-share.club')`,
		"local": `INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet)
 VALUES(1,$1,1,'',100,'pack','magnet:?tr=https://amigos-share.club')`,
		"scoped": `SELECT $1::text`,
	} {
		t.Run(name, func(t *testing.T) {
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.Exec(setup, reviewHash); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`ALTER TABLE publication_intents RENAME TO publication_intents_away`); err != nil {
				t.Fatal(err)
			}
			r := Source{Key: Key{Owner: 1, Hash: reviewHash}, Gone: true, Done: true, Scoped: name == "scoped"}
			err = Record(t.Context(), tx, []Source{r}, nil)
			if name == "unrelated" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42P01" {
				t.Fatalf("expected missing publication table, got %v", err)
			}
		})
	}
}
