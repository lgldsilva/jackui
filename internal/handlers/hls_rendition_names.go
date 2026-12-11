package handlers

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// EXT-X-MEDIA NAME / LANGUAGE come from container tags (free text). RFC 8216
// §4.3.4.1: renditions of one GROUP-ID MUST NOT share a NAME — Media3 (Android
// TV, #380) refuses the group — and §4.2: a quoted-string has no escapes, so a
// double quote or a line break would end the attribute or split the tag.

// hlsQuotedValue makes free text safe inside an HLS quoted-string: a double
// quote becomes ', control characters become spaces, whitespace runs collapse.
func hlsQuotedValue(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '"':
			return '\''
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// trackLabel is the human label of track i (Title → Language → "<kind> N"),
// already safe for a quoted-string. It is NOT unique: see renditionNames.
func trackLabel(a streamer.Track, i int, kind string) string {
	if t := hlsQuotedValue(a.Title); t != "" {
		return t
	}
	if l := hlsQuotedValue(a.Language); l != "" {
		return l
	}
	return fmt.Sprintf("%s %d", kind, i+1)
}

// renditionNames returns one NAME per track, unique within the group. A label
// carried by a single track is kept as is; every track of a repeated label is
// numbered "Label (1)", "Label (2)"… skipping any name already taken (a literal
// "Label (1)" title keeps its name).
func renditionNames(tracks []streamer.Track, kind string) []string {
	labels := make([]string, len(tracks))
	count := make(map[string]int, len(tracks))
	for i, t := range tracks {
		labels[i] = trackLabel(t, i, kind)
		count[labels[i]]++
	}
	taken := make(map[string]bool, len(tracks))
	for _, l := range labels {
		if count[l] == 1 {
			taken[l] = true
		}
	}
	next := map[string]int{}
	out := make([]string, len(tracks))
	for i, l := range labels {
		if count[l] == 1 {
			out[i] = l
			continue
		}
		out[i] = nextFreeName(l, next, taken)
	}
	return out
}

// nextFreeName numbers label past every name already taken and reserves it.
func nextFreeName(label string, next map[string]int, taken map[string]bool) string {
	for {
		next[label]++
		name := fmt.Sprintf("%s (%d)", label, next[label])
		if !taken[name] {
			taken[name] = true
			return name
		}
	}
}

// languageTag is the RFC 5646 shape LANGUAGE requires (RFC 8216 §4.3.4.1):
// "por", "eng", "pt-BR". Container tags outside it are dropped, not mangled.
var languageTag = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

// writeRenditionLanguage appends LANGUAGE when the track carries a valid tag.
// A POSIX-locale separator ("pt_BR") is rewritten to the RFC 5646 hyphen
// ("pt-BR") first; anything else outside the shape is dropped.
func writeRenditionLanguage(b *strings.Builder, lang string) {
	if l := strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"); languageTag.MatchString(l) {
		fmt.Fprintf(b, `,LANGUAGE="%s"`, l)
	}
}
