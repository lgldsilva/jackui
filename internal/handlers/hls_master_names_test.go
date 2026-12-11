package handlers

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// mediaAttr matches one attribute of an EXT-X-MEDIA tag. A quoted-string has no
// escapes (RFC 8216 §4.2): it runs to the next double quote.
var mediaAttr = regexp.MustCompile(`([A-Z0-9-]+)=("[^"]*"|[^,]*)`)

// mediaNamesByGroup returns every EXT-X-MEDIA NAME of type typ, keyed by GROUP-ID.
func mediaNamesByGroup(t *testing.T, master, typ string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, line := range strings.Split(master, "\n") {
		if !strings.HasPrefix(line, "#EXT-X-MEDIA:TYPE="+typ+",") {
			continue
		}
		attrs := map[string]string{}
		for _, m := range mediaAttr.FindAllStringSubmatch(strings.TrimPrefix(line, "#EXT-X-MEDIA:"), -1) {
			attrs[m[1]] = m[2]
		}
		name, ok := attrs["NAME"]
		if !ok || len(name) < 2 || name[0] != '"' || name[len(name)-1] != '"' {
			t.Fatalf("NAME is not a quoted-string: %q", line)
		}
		out[attrs["GROUP-ID"]] = append(out[attrs["GROUP-ID"]], name[1:len(name)-1])
	}
	return out
}

// assertUniqueNames fails when two renditions of one group share a NAME —
// RFC 8216 §4.3.4.1 ("MUST NOT have the same NAME"); Media3 rejects the group.
func assertUniqueNames(t *testing.T, master, typ string, want int) {
	t.Helper()
	groups := mediaNamesByGroup(t, master, typ)
	total := 0
	for g, names := range groups {
		seen := map[string]bool{}
		for _, n := range names {
			if seen[n] {
				t.Fatalf("group %s repeats NAME %q:\n%s", g, n, master)
			}
			if strings.TrimSpace(n) == "" {
				t.Fatalf("group %s has a blank NAME:\n%s", g, master)
			}
			seen[n] = true
		}
		total += len(names)
	}
	if total != want {
		t.Fatalf("got %d %s renditions, want %d:\n%s", total, typ, want, master)
	}
}

// Regression (#380): a dual-audio release whose two tracks carry the same
// language and no distinct title produced NAME="por" twice in GROUP-ID "aud".
func TestBuildMasterPlaylistAudioNamesUniqueWithinGroup(t *testing.T) {
	audio := []streamer.Track{
		{Index: 1, Language: "por"},
		{Index: 2, Language: "por"},
		{Index: 3, Title: "Commentary", Language: "eng"},
		{Index: 4, Title: "Commentary", Language: "eng"},
		{Index: 5},
	}
	master := string(bmp(transcode.VariantLadder(1920, 1080), 1920, 1080, audio, nil, "", false))
	assertUniqueNames(t, master, "AUDIO", len(audio))
	got := mediaNamesByGroup(t, master, "AUDIO")["\"aud\""]
	want := []string{"por (1)", "por (2)", "Commentary (1)", "Commentary (2)", "Audio 5"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %q, want %q", got, want)
	}
}

func TestBuildMasterPlaylistSubtitleNamesUniqueWithinGroup(t *testing.T) {
	subs := []streamer.Track{
		{Index: 6, Language: "por"},
		{Index: 7, Language: "por", Title: "  "},
		{Index: 8, Title: "Forced"},
		{Index: 9},
	}
	master := string(bmp(transcode.VariantLadder(1920, 1080), 1920, 1080, nil, subs, "", false))
	assertUniqueNames(t, master, "SUBTITLES", len(subs))
	got := mediaNamesByGroup(t, master, "SUBTITLES")["\"sub\""]
	want := []string{"por (1)", "por (2)", "Forced", "Subtitle 4"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %q, want %q", got, want)
	}
}

// A container title is free text: a double quote or a line break must not end
// the quoted-string early or split the tag (RFC 8216 §4.2: no escapes exist).
func TestBuildMasterPlaylistRenditionAttributesStayQuoted(t *testing.T) {
	audio := []streamer.Track{
		{Index: 1, Title: `Dir "cut"`, Language: "en\"g"},
		{Index: 2, Title: "Line\nbreak\\x", Language: "por"},
	}
	master := string(bmp(nil, 0, 0, audio, nil, "", false))
	for _, line := range strings.Split(master, "\n") {
		if strings.HasPrefix(line, "#EXT-X-MEDIA:") && strings.Count(line, `"`)%2 != 0 {
			t.Fatalf("unbalanced quotes: %q", line)
		}
		if line == "break" || strings.HasPrefix(line, `break`) {
			t.Fatalf("a title line break split the tag:\n%s", master)
		}
	}
	got := mediaNamesByGroup(t, master, "AUDIO")["\"aud\""]
	want := []string{"Dir 'cut'", `Line break\x`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %q, want %q", got, want)
	}
	if strings.Contains(master, `LANGUAGE="en`) || !strings.Contains(master, `LANGUAGE="por"`) {
		t.Fatalf("an invalid LANGUAGE tag must be dropped, a valid one kept:\n%s", master)
	}
}

// Property: whatever titles/languages the container carries — including ones
// that already look like a disambiguated name — NAMEs stay unique and non-blank.
func TestRenditionNamesAlwaysUnique(t *testing.T) {
	pool := []string{"", " ", "por", "eng", "Portuguese", "Portuguese (1)", "Portuguese (2)", "Audio 1", "Audio 2", `"`, "\n"}
	rng := rand.New(rand.NewSource(380))
	for iter := 0; iter < 2000; iter++ {
		n := 1 + rng.Intn(9)
		tracks := make([]streamer.Track, n)
		for i := range tracks {
			tracks[i] = streamer.Track{Index: i + 1, Title: pool[rng.Intn(len(pool))], Language: pool[rng.Intn(len(pool))]}
		}
		names := renditionNames(tracks, "Audio")
		if len(names) != n {
			t.Fatalf("len = %d, want %d", len(names), n)
		}
		seen := map[string]bool{}
		for _, name := range names {
			if seen[name] || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\"\r\n") {
				t.Fatalf("tracks %+v → names %q", tracks, names)
			}
			seen[name] = true
		}
	}
}

func TestRenditionNamesKeepsDistinctNamesUntouched(t *testing.T) {
	got := renditionNames([]streamer.Track{{Title: "Português", Language: "por"}, {Language: "eng"}, {}}, "Audio")
	want := []string{"Português", "eng", "Audio 3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %q, want %q", got, want)
	}
}

// A literal title that equals a generated suffix must not be stolen: the
// unique name keeps it, the duplicates skip past it.
func TestRenditionNamesSkipsTakenSuffix(t *testing.T) {
	got := renditionNames([]streamer.Track{{Title: "Portuguese"}, {Title: "Portuguese"}, {Title: "Portuguese (1)"}}, "Audio")
	want := []string{"Portuguese (2)", "Portuguese (3)", "Portuguese (1)"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %q, want %q", got, want)
	}
}

func TestWriteRenditionLanguageKeepsOnlyValidTags(t *testing.T) {
	for lang, want := range map[string]string{
		"por": `,LANGUAGE="por"`, "pt-BR": `,LANGUAGE="pt-BR"`, " eng ": `,LANGUAGE="eng"`,
		"pt_BR": `,LANGUAGE="pt-BR"`, "zh_Hant_TW": `,LANGUAGE="zh-Hant-TW"`,
		"": "", "en US": "", "e": "", `en"g`: "", "português": "", "pt_": "", "_BR": "", "pt__BR": "",
	} {
		var b strings.Builder
		writeRenditionLanguage(&b, lang)
		if b.String() != want {
			t.Errorf("writeRenditionLanguage(%q) = %q, want %q", lang, b.String(), want)
		}
	}
}
