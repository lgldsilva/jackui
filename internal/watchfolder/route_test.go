package watchfolder

import (
	"strings"
	"testing"
)

func TestParseRoute(t *testing.T) {
	cases := []struct {
		rel     string
		alias   string
		subdir  string
		paused  bool
		name    string
		reason  Reason
		ignored bool
	}{
		{rel: "homelab/a.torrent", alias: "homelab", name: "a.torrent"},
		{rel: "homelab/Movies/Kids/a.torrent", alias: "homelab", subdir: "Movies/Kids", name: "a.torrent"},
		{rel: "drive/_paused/Cartoons/a.magnet", alias: "drive", subdir: "Cartoons", paused: true, name: "a.magnet"},
		{rel: "drive/Cartoons/_paused/x.torrent", alias: "drive", subdir: "Cartoons", paused: true, name: "x.torrent"},
		{rel: "homelab/_seed/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonModifierUnsupported},
		{rel: "homelab/_review/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonModifierUnsupported},
		{rel: "homelab/_weird/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonModifierUnsupported},
		{rel: "homelab/Bad:Name/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonBadFolderName},
		{rel: "homelab/ lead/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonBadFolderName},
		{rel: "homelab/Ação/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonBadFolderName},
		{rel: "homelab/" + strings.Repeat("d", 129) + "/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonBadFolderName},
		{rel: "homelab/1/2/3/4/5/6/7/8/9/a.torrent", alias: "homelab", name: "a.torrent", reason: ReasonBadFolderName},
		{rel: "homelab/Filme Ação.torrent", alias: "homelab", name: "Filme Ação.torrent"},
		{rel: "homelab/" + strings.Repeat("n", 201) + ".torrent", alias: "homelab", name: strings.Repeat("n", 201) + ".torrent", reason: ReasonBadFileName},
		{rel: "homelab/bad\x01.torrent", alias: "homelab", name: "bad\x01.torrent", reason: ReasonBadFileName},
		{rel: "homelab/bad\xff.torrent", alias: "homelab", name: "bad\xff.torrent", reason: ReasonBadFileName},
		{rel: "a.torrent", ignored: true},
		{rel: "", ignored: true},
	}
	for _, c := range cases {
		r, ok := parseRoute(c.rel)
		if ok == c.ignored {
			t.Errorf("%q: ok=%v", c.rel, ok)
			continue
		}
		if c.ignored {
			continue
		}
		if r.Alias != c.alias || (c.reason == "" && r.Subdir() != c.subdir) || r.Paused != c.paused || r.Name != c.name || r.Reason != c.reason {
			t.Errorf("%q: got %+v (subdir %q)", c.rel, r, r.Subdir())
		}
	}
}

func TestRouteDirAndModifiers(t *testing.T) {
	r, _ := parseRoute("drive/_paused/Cartoons/a.torrent")
	if r.Dir() != "drive/_paused/Cartoons" || r.Modifiers() != "_paused" {
		t.Fatalf("dir %q mods %q", r.Dir(), r.Modifiers())
	}
	r, _ = parseRoute("drive/a.torrent")
	if r.Dir() != "drive" || r.Modifiers() != "" || r.Subdir() != "" {
		t.Fatalf("plain route %+v", r)
	}
}

func TestCandidateName(t *testing.T) {
	for name, want := range map[string]bool{
		"a.torrent": true, "A.TORRENT": true, "x.Magnet": true,
		"a.torrent.part": false, "a.tmp": false, "a.crdownload": false, "a.torrent~": false,
		".hidden.torrent": false, "~$lock.torrent": false, "a.nfo": false, ".torrent": false,
	} {
		if got := candidateName(name); got != want {
			t.Errorf("candidateName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestReasonsHaveMessages(t *testing.T) {
	for _, r := range allReasons {
		if r.Message() == "" || r.Message() == string(r) {
			t.Errorf("reason %q has no message", r)
		}
	}
	if Reason("nope").Message() == "" {
		t.Error("unknown reasons still need a generic message")
	}
}
