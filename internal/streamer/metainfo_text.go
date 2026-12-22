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

// cleanText bounds a .torrent's free text, blanks the keys in it and leaves only
// the origin of its URLs: sites put the downloader's own links there. The cut
// comes first, so that the work is bounded too; each step then goes over the
// text once and never makes it longer. Cleaning again seldom changes anything,
// and can only take more out.
func cleanText(text string) string {
	if len(text) > maxMetainfoText {
		text = text[:maxMetainfoText]
	}
	text = blankKeys(strings.ToValidUTF8(text, ""))
	var out strings.Builder
	out.Grow(len(text))
	for text != "" {
		word := leading(text, func(r rune) bool { return !endsURL(r) })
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

// cleanWord leaves out what follows the origin of word's first link, a second
// one glued to it included, except for closing punctuation. Of a link that is
// itself percent-encoded only the scheme stays.
func cleanWord(word string) string {
	u := unescape(word)
	end, found := len(u.s), func() string { return word }
	if i := strings.Index(asciiLower(u.s), "magnet:?"); i >= 0 {
		// A magnet's every part can identify its owner.
		end, found = i, func() string { return word[:u.raw(i)] + u.plain(word, i, i+len("magnet:")) }
	}
	if i := u.escapedSlashes(end); i >= 0 {
		end, found = i, func() string { return word[:u.raw(i)] }
	}
	if i := strings.Index(u.s[:end], schemeEnd); i >= 0 {
		start, host := schemeStart(u.s[:i]), i+len(schemeEnd)
		end, found = start, func() string {
			from, to := splitHost(u.s[host:])
			return word[:u.raw(start)] + strings.ToLower(word[u.raw(start):u.raw(host)]) +
				word[u.raw(host+from):u.raw(host+to)] + closing(word[u.raw(host+to):])
		}
	}
	if user, host, to, ok := bareHost(u.s[:end]); ok {
		return word[:u.raw(user)] + word[u.raw(host):u.raw(to)] + closing(word[u.raw(to):])
	}
	return found()
}

// plain is what of u.s[from:to] was written without encoding, up to the first
// byte that was not.
func (u unescaped) plain(word string, from, to int) string {
	i := from
	for i < to && u.raw(i+1)-u.raw(i) == 1 {
		i++
	}
	return word[u.raw(from):u.raw(i)]
}

// escapedSlashes finds before end the "//" of a URL, or the "://" if all of it
// is, in percent-encoding; -1 when there is none.
func (u unescaped) escapedSlashes(end int) int {
	if u.at == nil {
		return -1
	}
	for i := 0; i+1 < end; i++ {
		if u.s[i] != '/' || u.s[i+1] != '/' || u.raw(i+2)-u.raw(i) == 2 {
			continue
		}
		if i > 0 && u.s[i-1] == ':' && u.raw(i)-u.raw(i-1) > 1 {
			return i - 1
		}
		return i
	}
	return -1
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

// splitHost finds the host and port that begin s, without the user before them.
func splitHost(s string) (from, to int) {
	authority := s
	if i := strings.IndexAny(s, `/\?#`); i >= 0 {
		authority = s[:i]
	}
	from = strings.LastIndexByte(authority, '@') + 1
	s = s[from:]
	n := len(leading(s, inHost))
	if strings.HasPrefix(s, "[") {
		n = strings.IndexByte(s, ']') + 1
		if _, err := netip.ParseAddr(strings.Trim(s[:n], "[]")); err != nil || strings.Contains(s[:n], "%") {
			return from, from
		}
	}
	return from, from + n + portLen(s[n:])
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
	if next, _ := utf8.DecodeRuneInString(s[1+digits:]); next != '.' && inHost(next) {
		return 0
	}
	return 1 + digits
}

// bareHost finds the first host of a link without a scheme (t.org/x, //t.org/x)
// and where the user before it, if any, begins.
func bareHost(s string) (user, host, to int, ok bool) {
	from := 0
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(`/\?#`, s[i]) < 0 {
			continue
		}
		name := s[from:i]
		if j := strings.LastIndexByte(name, ':'); j >= 0 && portLen(name[j:]) == len(name)-j {
			name = name[:j]
		}
		host = from + len(strings.TrimRightFunc(name, inHost))
		if isDomain(s[host : from+len(name)]) {
			if host > from && s[host-1] == '@' {
				return from, host, i, true
			}
			return host, host, i, true
		}
		from = i + 1
	}
	return 0, 0, 0, false
}

// isDomain tells t.org and 10.0.0.1 from v1.0 and and.
func isDomain(s string) bool {
	s = asciiLower(strings.TrimSuffix(s, "."))
	if s == "localhost" || (strings.Count(s, ".") == 3 && strings.Trim(s, ".0123456789") == "") {
		return true
	}
	dot := strings.LastIndexByte(s, '.')
	top := s[dot+1:]
	return dot > 0 && len(top) > 1 &&
		(top == "i2p" || strings.HasPrefix(top, "xn--") || strings.TrimFunc(top, unicode.IsLetter) == "")
}

func closing(s string) string {
	return s[len(strings.TrimRight(s, ").,;:!?]}'")):]
}
