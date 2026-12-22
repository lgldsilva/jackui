package streamer

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// unescaped is a text with its percent-encoding undone, however many times it
// was applied, and where each byte came from.
type unescaped struct {
	s  string
	at []int // offsets in the original; nil when nothing was encoded
}

func (u unescaped) raw(i int) int {
	if u.at == nil {
		return i
	}
	return u.at[i]
}

func unescape(text string) unescaped {
	if !strings.Contains(text, "%") {
		return unescaped{s: text}
	}
	s, at := make([]byte, 0, len(text)), make([]int, 0, len(text)+1)
	for i := 0; i < len(text); {
		c, size := unescapeByte(text[i:])
		s, at = append(s, c), append(at, i)
		i += size
	}
	return unescaped{string(s), append(at, len(text))}
}

// unescapeByte reads the byte that begins s: / is also %2F, %252F, %25252F…
func unescapeByte(s string) (c byte, size int) {
	if s[0] != '%' {
		return s[0], 1
	}
	i := 1
	for strings.HasPrefix(s[i:], "25") && isHexPair(s[i+2:]) {
		i += 2
	}
	if !isHexPair(s[i:]) {
		return '%', 1
	}
	return unhex(s[i])<<4 | unhex(s[i+1]), i + 2
}

func isHexPair(s string) bool {
	const digits = "0123456789abcdefABCDEF"
	return len(s) > 1 && strings.IndexByte(digits, s[0]) >= 0 && strings.IndexByte(digits, s[1]) >= 0
}

func unhex(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return c&0x0f + 9
}

// Names that announce a key. The first need no more than a space after them;
// the others are common words, or their endings, and need a clearer sign.
var (
	keyNames     = []string{"passkey", "authkey", "torrentpass", "apikey", "rsskey", "authtoken", "accesstoken"}
	secretNames  = []string{"auth", "token", "pass", "password", "passwd", "pwd", "secret"}
	secretEnding = append([]string{"key"}, secretNames...)
)

// blankKeys puts a * in the place of each value that follows the name of a key,
// up to the next space or quote.
func blankKeys(text string) string {
	u := unescape(text)
	var out strings.Builder
	done, before := 0, ""
	for i := 0; i < len(u.s); {
		word := leading(u.s[i:], isAlnum)
		if word == "" {
			_, size := utf8.DecodeRuneInString(u.s[i:])
			i += size
			continue
		}
		i += len(word)
		sep := leading(u.s[i:], func(r rune) bool { return r != '*' && !isAlnum(r) })
		value := i + len(sep)
		if value == len(u.s) || !namesKey(before, word, sep) {
			before = ""
			if len(sep) == 1 && strings.Contains("_- ", sep) {
				before = word
			}
			continue
		}
		start := u.raw(value)
		secret := leading(text[start:], func(r rune) bool { return !endsURL(r) })
		out.WriteString(text[done:start] + "*" + closing(secret))
		done, before = start+len(secret), ""
		for i = value; u.raw(i) < done; {
			i++
		}
	}
	return out.String() + text[done:]
}

// namesKey tells whether word, or the word before joined to it (torrent_pass),
// names a key, given what separates it from what may be its value.
func namesKey(before, word, sep string) bool {
	name := strings.ToLower(strings.TrimRight(word, "0123456789"))
	if sep != "" && (slices.Contains(keyNames, name) || slices.Contains(keyNames, strings.ToLower(before)+name)) {
		return true
	}
	if strings.Contains(sep, "=") {
		return slices.ContainsFunc(secretEnding, func(end string) bool { return strings.HasSuffix(name, end) })
	}
	if last := strings.LastIndexFunc(word, unicode.IsUpper); last > 0 {
		name = strings.ToLower(word[last:]) // accessToken
	}
	return strings.ContainsAny(sep, ":|>/") && slices.Contains(secretNames, name)
}

func isAlnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// leading is the part of s before the first rune that is not in.
func leading(s string, in func(rune) bool) string {
	return s[:len(s)-len(strings.TrimLeftFunc(s, in))]
}
