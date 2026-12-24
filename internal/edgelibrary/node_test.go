package edgelibrary

import (
	"context"
	"errors"
	"os"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/mountcheck"
)

type fakePublished struct {
	libs []Library
	err  error
}

func (f *fakePublished) List(context.Context) ([]Library, error) { return f.libs, f.err }

type fakeBrowser struct {
	mounts []config.ExternalMount
	sets   int
}

func (f *fakeBrowser) SetMounts(m []config.ExternalMount) { f.mounts, f.sets = m, f.sets+1 }

func driveMount() config.ExternalMount {
	return config.ExternalMount{Name: "Drive", Path: "/mnt/gdrive", PlaybackLibraryID: "lib",
		PlaybackPoints: []config.PlaybackPoint{{Path: "/mnt/gdrive/a", Source: "r:A"}, {Path: "/mnt/gdrive/b", Source: "r:B", FSType: "fuse.other"}}}
}

func published() Library {
	return Library{Name: "Drive", LibraryID: "lib", Path: "/mnt/gdrive/", AllowedUsers: []string{"admin"}, Restricted: true, MountKey: "primary-key"}
}

func okVerify(mountcheck.Expectation) (mountcheck.Mount, error) { return mountcheck.Mount{ID: 1}, nil }

func okStat(string) (os.FileInfo, error) { return nil, nil }

func TestNodeServesOnlyWhatThePrimaryPublished(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Library, *config.ExternalMount)
		want State
	}{
		"matching":         {func(*Library, *config.ExternalMount) {}, Ready},
		"not published":    {func(l *Library, _ *config.ExternalMount) { l.Name = "Else" }, Unavailable},
		"other library":    {func(l *Library, _ *config.ExternalMount) { l.LibraryID = "else" }, Unavailable},
		"no rule key":      {func(l *Library, _ *config.ExternalMount) { l.MountKey = "" }, Unavailable},
		"other path":       {func(l *Library, _ *config.ExternalMount) { l.Path = "/mnt" }, Unavailable},
		"nothing to check": {func(_ *Library, m *config.ExternalMount) { m.PlaybackPoints = nil }, Unavailable},
		"plain mount":      {func(_ *Library, m *config.ExternalMount) { m.PlaybackLibraryID = "" }, Relayed},
	} {
		t.Run(name, func(t *testing.T) {
			lib, mount, browser := published(), driveMount(), &fakeBrowser{}
			// The local file's own audience must never be used.
			mount.AllowedUsers, mount.UserSubpath = []string{"intruder"}, true
			tc.edit(&lib, &mount)
			n := NewNode(NodeConfig{Published: &fakePublished{libs: []Library{lib}}, Mounts: []config.ExternalMount{mount}, Browser: browser, Verify: okVerify, Stat: okStat})
			if got := n.State("Drive"); tc.want == Ready && got != Unavailable {
				t.Fatalf("before the first refresh: %v, want Unavailable", got)
			}
			if err := n.Refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := n.State("Drive"); got != tc.want {
				t.Fatalf("state = %v, want %v", got, tc.want)
			}
			key, ok := n.MountKey("Drive")
			if tc.want != Ready {
				if len(browser.mounts) != 0 || ok {
					t.Fatalf("a mount that is not served reached the browser: %+v (key %v)", browser.mounts, ok)
				}
				return
			}
			m := browser.mounts[0]
			if !ok || key != "primary-key" || !reflect.DeepEqual(m.AllowedUsers, []string{"admin"}) || !m.Restricted || m.UserSubpath {
				t.Fatalf("audience %+v key %q: want the published one", m, key)
			}
		})
	}
}

func TestNodeAmbiguousNameIsRefused(t *testing.T) {
	twin := config.ExternalMount{Name: "Drive", Path: "/elsewhere"}
	n := NewNode(NodeConfig{Published: &fakePublished{libs: []Library{published()}}, Mounts: []config.ExternalMount{driveMount(), twin}, Browser: &fakeBrowser{}, Verify: okVerify, Stat: okStat})
	if err := n.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := n.State("Drive"); got != Unavailable {
		t.Fatalf("state = %v", got)
	}
}

func TestNodeRevocationAndStaleAudience(t *testing.T) {
	pub, browser := &fakePublished{libs: []Library{published()}}, &fakeBrowser{}
	n := NewNode(NodeConfig{Published: pub, Mounts: []config.ExternalMount{driveMount()}, Browser: browser, Verify: okVerify, Stat: okStat})
	now := time.Unix(1000, 0)
	n.now = func() time.Time { return now }
	refresh := func() error { return n.Refresh(t.Context()) }
	for range 2 {
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
	}
	if browser.sets != 2 {
		t.Fatalf("SetMounts ran %d times: an unchanged audience must not flush the listings", browser.sets)
	}
	pub.libs[0].AllowedUsers = []string{"ana"}
	if err := refresh(); err != nil || !reflect.DeepEqual(browser.mounts[0].AllowedUsers, []string{"ana"}) {
		t.Fatalf("revocation not applied: %+v (%v)", browser.mounts, err)
	}
	pub.err = errors.New("no database")
	now = now.Add(staleAfter)
	if refresh() == nil || n.State("Drive") != Ready {
		t.Fatal("a short database outage must not close the library")
	}
	now = now.Add(time.Second)
	if n.State("Drive") != Unavailable || !errors.Is(n.Check("Drive", "", ""), ErrUnavailable) {
		t.Fatal("an audience nobody could read for this long must close the library")
	}
	pub.err, pub.libs = nil, nil
	if err := refresh(); err != nil || len(browser.mounts) != 0 {
		t.Fatalf("withdrawn library still served: %+v (%v)", browser.mounts, err)
	}
}

func TestNodeCheckVerifiesTheMountsBehindThePath(t *testing.T) {
	var asked []mountcheck.Expectation
	broken := ""
	verify := func(e mountcheck.Expectation) (mountcheck.Mount, error) {
		asked = append(asked, e)
		if e.Point == broken {
			return mountcheck.Mount{}, mountcheck.ErrNotReadOnly
		}
		return mountcheck.Mount{ID: 1}, nil
	}
	lib := published()
	n := NewNode(NodeConfig{Published: &fakePublished{libs: []Library{lib}}, Mounts: []config.ExternalMount{driveMount()}, Browser: &fakeBrowser{}, Verify: verify, Stat: okStat})
	if err := n.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := mountcheck.Expectation{Point: "/mnt/gdrive/a", FSType: "fuse.rclone", Source: "r:A", Root: "/"}
	b := mountcheck.Expectation{Point: "/mnt/gdrive/b", FSType: "fuse.other", Source: "r:B", Root: "/"}
	for _, tc := range []struct {
		rel, broken string
		want        []mountcheck.Expectation
		ok          bool
	}{
		{"a/film.mkv", "", []mountcheck.Expectation{a}, true},
		{"a/film.mkv", b.Point, []mountcheck.Expectation{a}, true},
		{"b/x", b.Point, []mountcheck.Expectation{b}, false},
		{"", "", []mountcheck.Expectation{a, b}, true},
		{"", b.Point, []mountcheck.Expectation{a, b}, false},
		{"a/../b/x", b.Point, []mountcheck.Expectation{b}, false},
		{"../../a", "", nil, true},
		{"ab/x", "", nil, false},
	} {
		asked, broken = nil, tc.broken
		err := n.Check("Drive", "ana", tc.rel)
		if tc.rel == "../../a" {
			tc.want = []mountcheck.Expectation{a} // stays inside the mount
		}
		if (err == nil) != tc.ok || !reflect.DeepEqual(asked, tc.want) {
			t.Errorf("Check(%q) = %v after asking %+v; want ok=%v asking %+v", tc.rel, err, asked, tc.ok, tc.want)
		}
	}
	if !errors.Is(n.Check("Nope", "", ""), ErrUnavailable) {
		t.Error("an unknown mount must not pass")
	}
}

func TestNodeCheckPerUserFolder(t *testing.T) {
	lib, m := published(), driveMount()
	lib.UserSubpath = true
	m.PlaybackPoints = []config.PlaybackPoint{{Path: "/mnt/gdrive/ana", Source: "r:Ana"}}
	n := NewNode(NodeConfig{Published: &fakePublished{libs: []Library{lib}}, Mounts: []config.ExternalMount{m}, Browser: &fakeBrowser{}, Verify: okVerify, Stat: okStat})
	if err := n.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n.Check("Drive", "ana", "x") != nil || n.Check("Drive", "bia", "x") == nil {
		t.Fatal("the check must follow the caller's own folder")
	}
}

func TestNodeRunStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	n := NewNode(NodeConfig{Published: &fakePublished{err: errors.New("x")}, Browser: &fakeBrowser{}})
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	cancel()
	<-done
}

// rclone died: the kernel still lists the mount, every access fails.
func TestNodeCheckNoticesADeadMount(t *testing.T) {
	dead := func(string) (os.FileInfo, error) { return nil, syscall.ENOTCONN }
	n := NewNode(NodeConfig{Published: &fakePublished{libs: []Library{published()}}, Mounts: []config.ExternalMount{driveMount()}, Browser: &fakeBrowser{}, Verify: okVerify, Stat: dead})
	if err := n.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := n.Check("Drive", "", "a/x"); !errors.Is(err, ErrUnavailable) || !errors.Is(err, syscall.ENOTCONN) {
		t.Fatalf("err = %v", err)
	}
}
