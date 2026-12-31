package cast

import (
	"bytes"
	"fmt"
	"math"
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
// SRT a TV reads. nil when no cue is found. An optional offset in milliseconds
// shifts every cue (positive delays the subtitle, negative advances it); cues
// entirely before the start are dropped and no cue starts before zero.
func ToSRT(sub []byte, offsetMs ...int) []byte {
	offset := 0
	if len(offsetMs) > 0 {
		offset = offsetMs[0]
	}
	srt, _ := ToSRTResult(sub, offset)
	return srt
}

// ToSRTResult is ToSRT with a second answer: cleared is true when the input had
// at least one valid cue and the offset removed every one of them.
func ToSRTResult(sub []byte, offset int) (srt []byte, cleared bool) {
	sub = bytes.TrimPrefix(sub, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(sub) {
		sub = latin1(sub)
	}
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(sub))
	var out strings.Builder
	n, cues := 0, 0
	for _, block := range regexp.MustCompile(`\n[ \t]*\n`).Split(text, -1) {
		c, ok := parseCue(block)
		if !ok {
			continue
		}
		cues++
		times, ok := c.shifted(int64(offset))
		if !ok {
			continue
		}
		n++
		out.WriteString(strconv.Itoa(n) + "\n" + times + "\n" + c.body + "\n\n")
	}
	if n == 0 {
		return nil, cues > 0
	}
	return []byte(out.String()), false
}

type cue struct {
	from, to     string // as written in the file
	fromMs, toMs int64
	body         string
}

// parseCue reads one block; ok is false when it is not a cue that can be shown.
func parseCue(block string) (c cue, ok bool) {
	lines := strings.Split(strings.Trim(block, "\n"), "\n")
	at := timingLine(lines)
	if at < 0 || at+1 >= len(lines) {
		return cue{}, false
	}
	m := cueTiming.FindStringSubmatch(lines[at])
	c = cue{from: m[1], to: m[2], body: strings.TrimSpace(cueTag.ReplaceAllString(strings.Join(lines[at+1:], "\n"), ""))}
	var okFrom, okTo bool
	c.fromMs, okFrom = parseSRTClock(c.from)
	c.toMs, okTo = parseSRTClock(c.to)
	return c, c.body != "" && okFrom && okTo && c.toMs > c.fromMs
}

// shifted is the cue's SRT timing line moved by offset milliseconds; ok is
// false when nothing of the cue is left after zero.
func (c cue) shifted(offset int64) (line string, ok bool) {
	if offset == 0 {
		return srtClock(c.from) + " --> " + srtClock(c.to), true
	}
	from, okFrom := shiftSRTClock(c.fromMs, offset)
	to, okTo := shiftSRTClock(c.toMs, offset)
	from = max(from, 0)
	if !okFrom || !okTo || to <= from {
		return "", false
	}
	return formatSRTClock(from) + " --> " + formatSRTClock(to), true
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

// parseSRTClock reads a cue timestamp (HH:MM:SS,mmm or VTT without hours) as
// milliseconds, rejecting out-of-range fields and overflow.
func parseSRTClock(v string) (int64, bool) {
	v = strings.Replace(v, ".", ",", 1)
	comma := strings.LastIndexByte(v, ',')
	if comma < 0 || len(v)-comma-1 != 3 {
		return 0, false
	}
	clock := strings.Split(v[:comma], ":")
	var hours, minutes, seconds int64
	var ok bool
	switch len(clock) {
	case 2:
		if minutes, ok = parseClockPart(clock[0]); !ok {
			return 0, false
		}
		if seconds, ok = parseClockPart(clock[1]); !ok {
			return 0, false
		}
	case 3:
		if hours, ok = parseClockPart(clock[0]); !ok {
			return 0, false
		}
		if minutes, ok = parseClockPart(clock[1]); !ok {
			return 0, false
		}
		if seconds, ok = parseClockPart(clock[2]); !ok {
			return 0, false
		}
	default:
		return 0, false
	}
	millis, ok := parseClockPart(v[comma+1:])
	if !ok || minutes > 59 || seconds > 59 || millis > 999 {
		return 0, false
	}
	rest := minutes*60000 + seconds*1000 + millis
	if hours > (math.MaxInt64-rest)/3600000 {
		return 0, false
	}
	return hours*3600000 + rest, true
}

func parseClockPart(v string) (int64, bool) {
	if v == "" {
		return 0, false
	}
	var n int64
	for i := range len(v) {
		c := v[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		d := int64(c - '0')
		if n > (math.MaxInt64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

func shiftSRTClock(ms, offset int64) (int64, bool) {
	if offset > 0 && ms > math.MaxInt64-offset {
		return 0, false
	}
	return ms + offset, true
}

// formatSRTClock writes milliseconds as HH:MM:SS,mmm (hours may exceed two digits).
func formatSRTClock(ms int64) string {
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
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
