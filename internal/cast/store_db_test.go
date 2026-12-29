package cast

import (
	"errors"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestStoreDevicesAndGrants(t *testing.T) {
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 2, 3)
	s := NewStore(db)
	ctx := t.Context()
	if list, err := s.List(ctx); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("empty list: %v %v", list, err)
	}
	tv, err := s.Save(ctx, Device{Name: "Sala", Location: "http://127.0.0.2/d", Host: "127.0.0.2", UDN: "u", Users: []int{3, 2, 3}})
	if err != nil || tv.ID == 0 {
		t.Fatalf("create: %+v %v", tv, err)
	}
	// Two boxes of one model may share the UDN, never the address.
	box, err := s.Save(ctx, Device{Name: "Caixa", Location: "http://127.0.0.3/d", Host: "127.0.0.3", UDN: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, Device{Name: "x", Location: "http://127.0.0.2/e", Host: "127.0.0.2", UDN: "v"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("same address: %v", err)
	}
	if _, err = s.Save(ctx, Device{ID: 999, Name: "x", Host: "127.0.0.9"}); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("update of nothing: %v", err)
	}
	if _, err = s.Save(ctx, Device{ID: tv.ID, Name: "x", Location: tv.Location, Host: tv.Host, UDN: "u", Users: []int{404}}); !errors.Is(err, ErrNoUser) {
		t.Fatalf("unknown user: %v", err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "Caixa" || len(list[0].Users) != 0 || list[1].Name != "Sala" || !slices.Equal(list[1].Users, []int{2, 3}) {
		t.Fatalf("a failed save must change nothing: %+v %v", list, err)
	}
	for _, c := range []struct {
		id    int64
		user  int
		admin bool
		want  bool
	}{{tv.ID, 2, false, true}, {box.ID, 2, false, false}, {box.ID, 2, true, true}, {999, 2, true, false}} {
		if got, err := s.Granted(ctx, c.id, c.user, c.admin); err != nil || got != c.want {
			t.Errorf("Granted%+v = %v, %v", c, got, err)
		}
	}
	tv.Users = []int{3}
	if _, err := s.Save(ctx, tv); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Granted(ctx, tv.ID, 2, false); ok {
		t.Fatal("a removed user keeps the TV")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Granted(ctx, tv.ID, 3, false); ok {
		t.Fatal("a deleted user keeps the TV")
	}
	if got, err := s.Get(ctx, tv.ID); err != nil || got.Location != tv.Location || got.UDN != "u" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if err := s.Delete(ctx, tv.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, tv.ID); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.Get(ctx, tv.ID); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("get after delete: %v", err)
	}
}

// A search that ends after an administrator's edit does not undo it.
func TestStoreRelocateOnlyWhatWasRead(t *testing.T) {
	s := NewStore(dbtest.NewDB(t))
	ctx := t.Context()
	read, err := s.Save(ctx, Device{Name: "Sala", Location: "http://127.0.0.2:1921/", Host: "127.0.0.2", UDN: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		from     Device
		to, want string
	}{
		{read, "http://127.0.0.2:1873/", "http://127.0.0.2:1873/"},
		{read, "http://127.0.0.2:1500/", "http://127.0.0.2:1873/"},
		{Device{ID: read.ID, Location: "http://127.0.0.2:1873/", UDN: "v"}, "http://127.0.0.2:1500/", "http://127.0.0.2:1873/"},
	} {
		if err := s.Relocate(ctx, c.from, c.to); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Get(ctx, read.ID); err != nil || got.Location != c.want || got.Name != "Sala" {
			t.Fatalf("%+v: %+v %v", c, got, err)
		}
	}
}

func TestStoreReportsDatabaseFailures(t *testing.T) {
	db := dbtest.NewDB(t)
	_ = db.Close()
	s := NewStore(db)
	ctx := t.Context()
	_, list := s.List(ctx)
	_, get := s.Get(ctx, 1)
	_, granted := s.Granted(ctx, 1, 1, false)
	_, save := s.Save(ctx, Device{})
	_, grants := s.grants(ctx)
	for name, err := range map[string]error{"list": list, "get": get, "granted": granted, "save": save, "delete": s.Delete(ctx, 1), "relocate": s.Relocate(ctx, Device{}, ""), "grants": grants} {
		if err == nil || errors.Is(err, ErrNoDevice) {
			t.Errorf("%s: %v", name, err)
		}
	}
	broken := NewStore(dbtest.NewFailRowsDB(t, nil, errors.New("cut")).DB)
	if _, err := broken.List(ctx); err == nil {
		t.Error("a list cut short is not a list")
	}
}
