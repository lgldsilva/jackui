package cast

import (
	"bytes"
	"fmt"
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
		start, end := srtClock(m[1]), srtClock(m[2])
		if offset != 0 {
			startMs := parseSRTClock(m[1]) + int64(offset)
			endMs := parseSRTClock(m[2]) + int64(offset)
			if endMs <= 0 {
				continue
			}
			if startMs < 0 {
				startMs = 0
			}
			if endMs <= startMs {
				continue
			}
			start, end = formatSRTClock(startMs), formatSRTClock(endMs)
		}
		n++
		out.WriteString(strconv.Itoa(n) + "\n" + start + " --> " + end + "\n" + body + "\n\n")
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

// parseSRTClock reads a cue timestamp (HH:MM:SS,mmm or VTT without hours) as
// milliseconds. The timing regex already guarantees its shape.
func parseSRTClock(v string) int64 {
	v = strings.Replace(v, ".", ",", 1)
	dot := strings.LastIndexByte(v, ',')
	clock := strings.Split(v[:dot], ":")
	parts := make([]int64, 3)
	for i, p := range clock {
		parts[3-len(clock)+i] = parseDigits(p)
	}
	return parts[0]*3600000 + parts[1]*60000 + parts[2]*1000 + parseDigits(v[dot+1:])
}

func parseDigits(v string) int64 {
	var n int64
	for i := range len(v) {
		n = n*10 + int64(v[i]-'0')
	}
	return n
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
