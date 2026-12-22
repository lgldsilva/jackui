package streamer

import (
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anacrolix/torrent/metainfo"
)

// maxMetainfoText bounds each free text of a .torrent.
const maxMetainfoText = 4096

const schemeEnd = "://"

// cleanMetainfo is a copy of mi whose free texts went through cleanText, and
// without what the engine puts there.
func cleanMetainfo(mi *metainfo.MetaInfo) *metainfo.MetaInfo {
	out, a := *mi, authorshipOf(mi)
	out.Comment, out.CreatedBy, out.CreationDate = a.comment, a.createdBy, a.createdAt
	return &out
}

// cleanText bounds a .torrent's free text and leaves only the origin of the
// URLs in it: sites put the downloader's own links there. The cut comes first,
// so that the work is bounded too, and it runs once over the text, never making
// it longer. Cleaning again changes nothing.
func cleanText(text string) string {
	if len(text) > maxMetainfoText {
		text = text[:maxMetainfoText]
	}
	text = strings.ToValidUTF8(text, "")
	var out strings.Builder
	out.Grow(len(text))
	for text != "" {
		word := text
		if end := strings.IndexFunc(text, endsURL); end >= 0 {
			word = text[:end]
		}
		out.WriteString(cleanWord(word))
		text = text[len(word):]
		if text != "" {
			_, size := utf8.DecodeRuneInString(text)
			out.WriteString(text[:size])
			text = text[size:]
		}
	}
	return out.String()
}

// endsURL is true for what no URL contains. Punctuation is not on the list: a
// key may follow it.
func endsURL(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`<>"`, r)
}

// cleanWord leaves out what follows the origin of word's first URL, a second
// URL glued to it included, except for closing punctuation.
func cleanWord(word string) string {
	before, link := word, ""
	if i := escapedLink(word); i >= 0 {
		before, link = word[:i], word[i:]
	}
	if i := strings.Index(before, schemeEnd); i >= 0 {
		start := schemeStart(before[:i])
		before, link = word[:start], word[start:]
	}
	if kept, cut := cleanBare(before); cut {
		return kept + closing(word)
	}
	scheme, rest, ok := strings.Cut(link, schemeEnd)
	switch {
	case link == "":
		return word
	case ok && !strings.ContainsAny(scheme, ":%"):
		host, left := splitHost(rest)
		return before + strings.ToLower(scheme) + schemeEnd + host + closing(left)
	case link[0] != '%': // magnet
		return before + link[:strings.IndexByte(link, ':')+1]
	}
	return before
}

// escapedLink finds a magnet link, all of which can identify its owner, or the
// "//" of a URL in percent-encoding; -1 when there is none.
func escapedLink(word string) int {
	low := asciiLower(word)
	at := -1
	for _, mark := range []string{"magnet:?", "%3a%2f", "%2f%2f"} {
		if i := strings.Index(low, mark); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	return at
}

// asciiLower keeps every byte where it is, which strings.ToLower does not.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func schemeStart(s string) int {
	return len(strings.TrimRightFunc(s, func(r rune) bool {
		return r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("+-.", r))
	}))
}

// splitHost returns the host and port that begin s, without the user before
// them, and what follows.
func splitHost(s string) (host, left string) {
	authority := s
	if i := strings.IndexAny(s, `/\?#`); i >= 0 {
		authority = s[:i]
	}
	s = s[strings.LastIndexByte(authority, '@')+1:]
	n := len(s) - len(strings.TrimLeftFunc(s, inHost))
	if strings.HasPrefix(s, "[") {
		n = strings.IndexByte(s, ']') + 1
		if _, err := netip.ParseAddr(strings.Trim(s[:n], "[]")); err != nil || strings.Contains(s[:n], "%") {
			return "", s
		}
	}
	n += portLen(s[n:])
	return s[:n], s[n:]
}

func inHost(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '.' || r == '_'
}

// portLen is the length of the ":port" that begins s, or 0.
func portLen(s string) int {
	if s == "" || s[0] != ':' {
		return 0
	}
	digits := len(s) - 1 - len(strings.TrimLeft(s[1:], "0123456789"))
	if digits == 0 || digits > 5 {
		return 0
	}
	if next, _ := utf8.DecodeRuneInString(s[1+digits:]); inHost(next) {
		return 0
	}
	return 1 + digits
}

// cleanBare is cleanWord for links without a scheme (t.org/x, //t.org/x): cut
// tells whether it found one.
func cleanBare(word string) (kept string, cut bool) {
	from := 0
	for i := 0; i < len(word); i++ {
		if strings.IndexByte(`/\?#`, word[i]) < 0 {
			continue
		}
		part := word[from:i]
		name := part
		if j := strings.LastIndexByte(part, ':'); j >= 0 && portLen(part[j:]) == len(part)-j {
			name = part[:j]
		}
		start := len(strings.TrimRightFunc(name, inHost))
		if isDomain(name[start:]) {
			before := word[:from+start]
			if strings.HasSuffix(before, "@") {
				before = word[:from]
			}
			return before + part[start:], true
		}
		from = i + 1
	}
	return word, false
}

// isDomain tells t.org and 10.0.0.1 from v1.0 and and.
func isDomain(s string) bool {
	if strings.Count(s, ".") == 3 && strings.Trim(s, ".0123456789") == "" {
		return true
	}
	dot := strings.LastIndexByte(s, '.')
	top := s[dot+1:]
	return dot > 0 && len(top) > 1 && strings.TrimFunc(top, unicode.IsLetter) == ""
}

func closing(s string) string {
	return s[len(strings.TrimRight(s, ").,;:!?]}'")):]
}
