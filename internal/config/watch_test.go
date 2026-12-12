package config

import (
	"strings"
	"testing"
)

const watchAliasesJSON = `{"drive":{"kind":"drive","account":"acct@example.com","destination":"library","node":"edge-1"},
 "homelab":{"kind":"local","base":"/storage/media","subdir":"Incoming"}}`

func TestWatchIsOffByDefaultAndReadsTheEnv(t *testing.T) {
	cfg := &Config{}
	applyWatchEnv(cfg)
	if cfg.Watch.Enabled || cfg.Watch.Interval() != defaultWatchIntervalSec {
		t.Fatalf("watch must be off by default: %+v", cfg.Watch)
	}
	t.Setenv("JACKUI_WATCH_ENABLED", "true")
	t.Setenv("JACKUI_WATCH_ROOT", "/watch")
	t.Setenv("JACKUI_WATCH_INTERVAL", "45")
	t.Setenv("JACKUI_WATCH_OWNER", " admin ")
	t.Setenv("JACKUI_WATCH_ALIASES", watchAliasesJSON)
	applyWatchEnv(cfg)
	w := cfg.Watch
	if !w.Enabled || w.Root != "/watch" || w.Interval() != 45 || w.Owner != "admin" || w.AliasesJSON != watchAliasesJSON {
		t.Fatalf("watch=%+v", w)
	}
	aliases, err := w.Aliases()
	if err != nil || len(aliases) != 2 || aliases["drive"].Node != "edge-1" || aliases["homelab"].Base != "/storage/media" {
		t.Fatalf("aliases %+v err=%v", aliases, err)
	}
}

func validWatch() WatchConfig {
	return WatchConfig{Enabled: true, Root: "/watch", Owner: "admin", AliasesJSON: watchAliasesJSON}
}

func TestWatchValidate(t *testing.T) {
	if err := (WatchConfig{AliasesJSON: "{bad"}).Validate(); err != nil {
		t.Fatalf("disabled must always validate: %v", err)
	}
	if err := validWatch().Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	cases := map[string]func(*WatchConfig){
		"relative root":   func(w *WatchConfig) { w.Root = "watch" },
		"unclean root":    func(w *WatchConfig) { w.Root = "/watch/../x" },
		"no owner":        func(w *WatchConfig) { w.Owner = " " },
		"short interval":  func(w *WatchConfig) { w.IntervalSec = 2 },
		"no aliases":      func(w *WatchConfig) { w.AliasesJSON = "" },
		"empty aliases":   func(w *WatchConfig) { w.AliasesJSON = "{}" },
		"bad json":        func(w *WatchConfig) { w.AliasesJSON = "{bad" },
		"unknown field":   func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"local","base":"/b","x":1}}` },
		"bad alias name":  func(w *WatchConfig) { w.AliasesJSON = `{"_done":{"kind":"local","base":"/b"}}` },
		"upper alias":     func(w *WatchConfig) { w.AliasesJSON = `{"Drive":{"kind":"local","base":"/b"}}` },
		"bad kind":        func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"ftp"}}` },
		"local no base":   func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"local"}}` },
		"local rel base":  func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"local","base":"b"}}` },
		"local drive key": func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"local","base":"/b","account":"x"}}` },
		"local subdir":    func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"local","base":"/b","subdir":"../x"}}` },
		"drive no acct":   func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"drive","destination":"l"}}` },
		"drive no dest":   func(w *WatchConfig) { w.AliasesJSON = `{"a":{"kind":"drive","account":"x"}}` },
		"drive base": func(w *WatchConfig) {
			w.AliasesJSON = `{"a":{"kind":"drive","account":"x","destination":"l","base":"/b"}}`
		},
		"drive bad node": func(w *WatchConfig) {
			w.AliasesJSON = `{"a":{"kind":"drive","account":"x","destination":"l","node":"Bad Node"}}`
		},
		"too many": func(w *WatchConfig) { w.AliasesJSON = manyAliases(maxWatchAliases + 1) },
	}
	for name, mut := range cases {
		w := validWatch()
		mut(&w)
		err := w.Validate()
		if err == nil {
			t.Errorf("%s: want an error", name)
			continue
		}
		if strings.Contains(err.Error(), "acct@example.com") {
			t.Errorf("%s: error leaks a value: %v", name, err)
		}
	}
}

func manyAliases(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = `"a` + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `":{"kind":"local","base":"/b"}`
	}
	return "{" + strings.Join(parts, ",") + "}"
}
