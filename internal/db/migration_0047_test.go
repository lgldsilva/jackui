package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0047RoundTrip(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 1)
	for i, dir := range []string{"down", "up"} {
		sql, err := os.ReadFile("migrations/0047_seed_goals." + dir + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(sql)); err != nil {
			t.Fatal(dir, err)
		}
		if _, err := db.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet) VALUES(1,repeat('a',40),$1,'',100,'pack','')`, i); err != nil {
			t.Fatal(dir, err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM seed_selection_fences WHERE user_id=1 AND info_hash=repeat('a',40)`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
