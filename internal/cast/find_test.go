package cast

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/cast/casttest"
)

type move struct {
	from Device
	to   string
}

// saves makes the manager record where TVs are found.
func (f *fixture) saves(err error) chan move {
	got := make(chan move, 1)
	f.m.cfg.Moved = func(_ context.Context, d Device, location string) error {
		got <- move{d, location}
		return err
	}
	return got
}

// An LG webOS 3.5 went from port 1921 to 1873 from one day to the next, and every
// attempt to play ended in tv_unreachable.
func TestTVOnAnotherPortPlaysAndIsRemembered(t *testing.T) {
	for name, saveErr := range map[string]error{"saved": nil, "not saved": errors.New("no database")} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(tm *Timing) { tm.Start = 10 * time.Second })
			got := f.saves(saveErr)
			where := f.tv.Move(t)
			f.playing()
			if m := <-got; m.to != where || m.from.ID != 7 || m.from.Location != f.tv.Location {
				t.Fatalf("saved %+v, want %s", m, where)
			}
		})
	}
}

func TestTVInItsPlaceIsNotSaved(t *testing.T) {
	f := newFixture(t)
	got := f.saves(nil)
	f.playing()
	if len(got) != 0 {
		t.Fatalf("saved %+v", <-got)
	}
}

func TestAnotherTVOnAnotherPortIsNotCommanded(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Start = 10 * time.Second })
	got := f.saves(nil)
	f.tv.Do(func(s *casttest.State) { s.UDN = "uuid:other" })
	f.tv.Move(t)
	f.ends(f.start().ID, "tv_unreachable")
	if n := len(f.tv.Now().Actions); n != 0 || len(got) != 0 {
		t.Fatalf("commanded %d times, saved %d", n, len(got))
	}
}

// The TV's other services take ports of the same range: the old one may answer.
func TestFindWhenTheOldPortIsTaken(t *testing.T) {
	for name, change := range map[string]func(*casttest.State){
		"another service":  func(s *casttest.State) { s.Description = `<root><device><UDN>x</UDN></device></root>` },
		"another renderer": func(s *casttest.State) { s.UDN = "uuid:x" },
	} {
		t.Run(name, func(t *testing.T) {
			old, tv := casttest.NewTV(t, "127.0.0.4"), casttest.NewTV(t, "127.0.0.4")
			old.Do(change)
			where := tv.Move(t)
			ep, at, err := loopbackClient().Find(t.Context(), Device{Location: old.Location, UDN: "uuid:tv"})
			if err != nil || at != where || ep.UDN != "uuid:tv" || !strings.HasPrefix(ep.ControlURL, strings.TrimSuffix(where, "desc.xml")) {
				t.Fatalf("%+v at %q: %v", ep, at, err)
			}
		})
	}
}

func TestOnlyADeviceThatIsOnIsSearched(t *testing.T) {
	_, refused := loopbackClient().Describe(t.Context(), "http://127.0.0.9:1/d")
	for name, c := range map[string]struct {
		ep   Endpoint
		err  error
		want bool
	}{
		"in its place":  {Endpoint{UDN: "u"}, nil, false},
		"other device":  {Endpoint{UDN: "x"}, nil, true},
		"refused":       {Endpoint{}, refused, true},
		"not a TV":      {Endpoint{}, ErrNotRenderer, true},
		"HTTP error":    {Endpoint{}, errors.Join(ErrUnreachable, fault{http.StatusNotFound}), true},
		"silence":       {Endpoint{}, errors.Join(ErrUnreachable, context.DeadlineExceeded), false},
		"not permitted": {Endpoint{}, ErrAddress, false},
	} {
		if got := moved(c.ep, c.err, "u"); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestSearchIsConfinedAndEnds(t *testing.T) {
	if _, _, ok := loopbackClient().search(t.Context(), Device{Location: "http://192.0.2.1/d"}); ok {
		t.Fatal("searched outside the network")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, ok := loopbackClient().search(ctx, Device{Location: "http://127.0.0.9:1/d", UDN: "u"}); ok {
		t.Fatal("found after the end")
	}
}

// Saving the address waits on a locked row: the film starts all the same.
func TestStuckSaveDoesNotUseUpTheStart(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Start = 3 * time.Second })
	f.m.cfg.Moved = func(ctx context.Context, _ Device, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	f.tv.Move(t)
	f.playing()
}

func TestRedirectOnlyTheTVThatMoved(t *testing.T) {
	f := newFixture(t)
	v := f.playing()
	s := f.m.sessions[v.ID]
	was := s.controlURL()
	for name, change := range map[string]func(d *Device){
		"registration": func(d *Device) { d.ID = 8 }, "address": func(d *Device) { d.Host = "127.0.0.3" }, "identity": func(d *Device) { d.UDN = "uuid:x" },
	} {
		d := f.device()
		change(&d)
		if f.m.Redirect(d, "http://127.0.0.2:1/other"); s.controlURL() != was {
			t.Fatalf("redirected to a TV with another %s", name)
		}
	}
	// Never commanded: settle must not start commanding it.
	idle := &session{}
	idle.redirect("http://127.0.0.2:1/x")
	if idle.controlURL() != "" {
		t.Fatal("a session that commanded nothing got a TV to command")
	}
}
