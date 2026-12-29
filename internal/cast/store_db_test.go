package cast

import (
	"errors"
	"reflect"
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
	tv, err := s.Create(ctx, Device{Name: "Sala", Location: "http://127.0.0.2/d", Host: "127.0.0.2", UDN: "u", Users: []int{3, 2, 3}})
	if err != nil || tv.ID == 0 {
		t.Fatalf("create: %+v %v", tv, err)
	}
	stored := func(id int64) Device {
		t.Helper()
		d, err := s.GetWithUsers(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// Two boxes of one model may share the UDN, never the address.
	box, err := s.Create(ctx, Device{Name: "Caixa", Location: "http://127.0.0.3/d", Host: "127.0.0.3", UDN: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Create(ctx, Device{Name: "x", Location: "http://127.0.0.2/e", Host: "127.0.0.2", UDN: "v"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("same address: %v", err)
	}
	if _, err = s.Update(ctx, Device{ID: 999}, Device{Name: "x", Host: "127.0.0.9"}); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("update of nothing: %v", err)
	}
	if _, err = s.Update(ctx, stored(tv.ID), Device{Name: "x", Location: tv.Location, Host: tv.Host, UDN: "u", Users: []int{404}}); !errors.Is(err, ErrNoUser) {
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
	if _, err := s.Update(ctx, stored(tv.ID), tv); err != nil {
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
	read, err := s.Create(ctx, Device{Name: "Sala", Location: "http://127.0.0.2:1921/", Host: "127.0.0.2", UDN: "u"})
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

func TestStoreUpdateRefusesWhatChangedMeanwhile(t *testing.T) {
	const old, there, typed = "http://127.0.0.2:1921/", "http://127.0.0.2:1873/", "http://127.0.0.2:1500/"
	for name, c := range map[string]struct {
		meanwhile func(d *Device)
		edit      func(d *Device)
		want      string // the address saved; "" is a conflict
	}{
		"nothing":              {func(*Device) {}, func(*Device) {}, old},
		"users":                {func(d *Device) { d.Users = []int{} }, func(*Device) {}, ""},
		"name":                 {func(d *Device) { d.Name = "Quarto" }, func(*Device) {}, ""},
		"identity":             {func(d *Device) { d.UDN = "v" }, func(*Device) {}, ""},
		"port, not edited":     {func(d *Device) { d.Location = there }, func(d *Device) { d.Users = []int{} }, there},
		"port, found twice":    {func(d *Device) { d.Location = there }, func(d *Device) { d.Location = there }, there},
		"port, edited too":     {func(d *Device) { d.Location = there }, func(d *Device) { d.Location = typed }, ""},
		"port, other identity": {func(d *Device) { d.Location = there }, func(d *Device) { d.UDN = "v" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			db := dbtest.NewDB(t)
			dbtest.SeedUsers(t, db, 2)
			s := NewStore(db)
			ctx := t.Context()
			first, err := s.Create(ctx, Device{Name: "Sala", Location: old, Host: "127.0.0.2", UDN: "u", Users: []int{2}})
			if err != nil {
				t.Fatal(err)
			}
			other, mine := first, first
			c.meanwhile(&other)
			if _, err := s.Update(ctx, first, other); err != nil {
				t.Fatal(err)
			}
			c.edit(&mine)
			_, err = s.Update(ctx, first, mine)
			got, readErr := s.GetWithUsers(ctx, first.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if c.want == "" {
				mine = other // untouched
			} else {
				mine.Location = c.want
			}
			mine.Version = mine.version()
			if errors.Is(err, ErrChanged) != (c.want == "") || !reflect.DeepEqual(got, mine) {
				t.Fatalf("%v; saved %+v, want %+v", err, got, mine)
			}
		})
	}
}

// Name and users always change together here: a reading that mixes two edits
// would let Update undo one of them.
func TestStoreReadsATVAsOfOneMoment(t *testing.T) {
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 2)
	s := NewStore(db)
	ctx := t.Context()
	d, err := s.Create(ctx, Device{Name: "ana", Location: "http://127.0.0.2/d", Host: "127.0.0.2", UDN: "u", Users: []int{2}})
	if err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		shared, private := d, d
		private.Name, private.Users = "nobody", []int{}
		for {
			for _, edit := range [][2]Device{{shared, private}, {private, shared}} {
				if _, err := s.Update(ctx, edit[0], edit[1]); err != nil {
					done <- err
					return
				}
			}
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
		}
	}()
	for range 1500 {
		got, err := s.GetWithUsers(ctx, d.ID)
		if err != nil || (got.Name == "ana") != (len(got.Users) == 1) {
			t.Errorf("mixed reading: %+v %v", got, err)
			break
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWithUsers(ctx, 999); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("no such TV: %v", err)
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
	_, save := s.Create(ctx, Device{})
	_, update := s.Update(ctx, Device{}, Device{})
	_, read := s.GetWithUsers(ctx, 1)
	_, grants := s.grants(ctx)
	for name, err := range map[string]error{"list": list, "get": get, "granted": granted, "save": save, "update": update, "read": read, "delete": s.Delete(ctx, 1), "relocate": s.Relocate(ctx, Device{}, ""), "grants": grants} {
		if err == nil || errors.Is(err, ErrNoDevice) {
			t.Errorf("%s: %v", name, err)
		}
	}
	broken := NewStore(dbtest.NewFailRowsDB(t, nil, errors.New("cut")).DB)
	if _, err := broken.List(ctx); err == nil {
		t.Error("a list cut short is not a list")
	}
}
