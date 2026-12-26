package cast

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	cueTiming = regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{2}[.,]\d{3})\s+-->\s+((?:\d+:)?\d{1,2}:\d{2}[.,]\d{3})`)
	cueTag    = regexp.MustCompile(`</?(?:c|v|lang|ruby|rt)(?:[.\s][^>]*)?>|<\d[\d:.]*>`)
)

// ToSRT turns WebVTT (or SRT, whatever its line endings) into the plain UTF-8
// SRT a TV reads. nil when no cue is found.
func ToSRT(sub []byte) []byte {
	sub = bytes.TrimPrefix(sub, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(sub) {
		sub = latin1(sub)
	}
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(sub))
	var out strings.Builder
	n := 0
	for _, block := range regexp.MustCompile(`\n[ \t]*\n`).Split(text, -1) {
		lines := strings.Split(strings.Trim(block, "\n"), "\n")
		at := timingLine(lines)
		if at < 0 || at+1 >= len(lines) {
			continue
		}
		m := cueTiming.FindStringSubmatch(lines[at])
		body := strings.TrimSpace(cueTag.ReplaceAllString(strings.Join(lines[at+1:], "\n"), ""))
		if body == "" {
			continue
		}
		n++
		out.WriteString(strconv.Itoa(n) + "\n" + srtClock(m[1]) + " --> " + srtClock(m[2]) + "\n" + body + "\n\n")
	}
	if n == 0 {
		return nil
	}
	return []byte(out.String())
}

// timingLine is the cue's timing line: the first or, after an id, the second.
func timingLine(lines []string) int {
	for i := 0; i < len(lines) && i < 2; i++ {
		if cueTiming.MatchString(lines[i]) {
			return i
		}
	}
	return -1
}

// srtClock writes a timestamp as HH:MM:SS,mmm (VTT may leave the hours out).
func srtClock(v string) string {
	v = strings.Replace(v, ".", ",", 1)
	if strings.Count(v, ":") == 1 {
		v = "00:" + v
	}
	if strings.IndexByte(v, ':') == 1 {
		v = "0" + v
	}
	return v
}

func latin1(b []byte) []byte {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return []byte(string(r))
}
