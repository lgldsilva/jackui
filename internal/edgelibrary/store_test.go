package edgelibrary

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestStoreReplaceIsTheWholeSet(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	drive := Library{Name: "Drive", LibraryID: "a", Path: "/mnt/gdrive", AllowedUsers: []string{"admin"}, Restricted: true, UserSubpath: true, MountKey: "k1"}
	open := Library{Name: "Open", LibraryID: "b", Path: "/mnt/open", AllowedUsers: []string{}}
	replace := func(libs ...Library) {
		t.Helper()
		if err := s.Replace(ctx, libs); err != nil {
			t.Fatal(err)
		}
		got, err := s.List(ctx)
		if err != nil || len(got) != len(libs) || (len(libs) > 0 && !reflect.DeepEqual(got, libs)) {
			t.Fatalf("published %+v, read %+v (%v)", libs, got, err)
		}
	}
	replace(drive, open)
	stamp := func() (at time.Time) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT updated_at FROM edge_libraries WHERE name='Drive'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := stamp()
	replace(drive, open)
	if !stamp().Equal(before) {
		t.Error("an unchanged library must not be rewritten")
	}
	drive.AllowedUsers = []string{"admin", "ana"}
	replace(drive)
	if stamp().Equal(before) {
		t.Error("a changed audience must be written")
	}
	hung := drive
	hung.MountKey = ""
	if err := s.Replace(ctx, []Library{hung}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.List(ctx); err != nil || got[0].MountKey != "k1" {
		t.Fatalf("an unreadable mount must keep the last key: %+v (%v)", got, err)
	}
	hung.Path = "/mnt/other"
	if err := s.Replace(ctx, []Library{hung}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.List(ctx); err != nil || got[0].MountKey != "" {
		t.Fatalf("another path must not inherit the key: %+v (%v)", got, err)
	}
	replace()
}

func TestStoreWithoutDatabase(t *testing.T) {
	if _, err := NewStore(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestPublisherPublishesOnlyMarkedMounts(t *testing.T) {
	s, err := NewStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	mounts := []config.ExternalMount{
		{Name: "Disk", Path: "/disk"},
		{Name: "Drive", Path: "/drive", PlaybackLibraryID: "d", AllowedUsers: []string{"admin"}},
		{Name: "Dead", Path: "/dead", PlaybackLibraryID: "x", Restricted: true},
	}
	p := NewPublisher(s, func() []config.ExternalMount { return mounts }, func(m string) (string, error) {
		if m == "Dead" {
			return "half-read", errors.New("not mounted")
		}
		return "key-" + m, nil
	})
	if err := p.Publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []Library{
		{Name: "Dead", LibraryID: "x", Path: "/dead", AllowedUsers: []string{}, Restricted: true},
		{Name: "Drive", LibraryID: "d", Path: "/drive", AllowedUsers: []string{"admin"}, MountKey: "key-Drive"},
	}
	if got, err := s.List(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%v), want %+v", got, err, want)
	}
}

func TestPublisherRunPublishesAgainWhenKicked(t *testing.T) {
	(*Publisher)(nil).Kick() // an edge has no publisher
	s, err := NewStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	calls := make(chan struct{}, 10)
	p := NewPublisher(s, func() []config.ExternalMount { calls <- struct{}{}; return nil }, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	for i := range 2 {
		select {
		case <-calls:
		case <-time.After(10 * time.Second):
			t.Fatalf("publication %d never came", i+1)
		}
		p.Kick()
	}
	cancel()
	<-done
}

func TestPublisherReservesWriteTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := dbtest.NewFailRowsDB(t, nil, nil)
		s, err := NewStore(db.DB)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), publishTimeout)
		defer cancel()
		healthy := make(chan struct{})
		p := NewPublisher(s, func() []config.ExternalMount {
			return []config.ExternalMount{
				{Name: "dead", PlaybackLibraryID: "a"}, {Name: "live", PlaybackLibraryID: "b"},
			}
		}, func(name string) (string, error) {
			if name == "dead" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			close(healthy)
			return "ok", nil
		})
		if err := p.Publish(ctx); err != nil || db.Execs() != 3 {
			t.Fatalf("publish = %v, writes = %d, want both mounts before deadline", err, db.Execs())
		}
		select {
		case <-healthy:
		default:
			t.Fatal("healthy mount skipped")
		}
	})
}
