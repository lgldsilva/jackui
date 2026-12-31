package subtitles

import (
	"bytes"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const MaxCheckBytes = 2 << 20
const unknown = "unknown"

type CheckTarget struct {
	Video    string  `json:"video"`
	Duration float64 `json:"duration"`
	Language string  `json:"language"`
	FileName string  `json:"fileName"`
	Release  string  `json:"release"`
	Season   int     `json:"season"`
	Episode  int     `json:"episode"`
	Forced   bool    `json:"forced,omitempty"`
}

type Verdict struct {
	Language string `json:"language"`
	Video    string `json:"video"`
}

func Check(text []byte, target CheckTarget) Verdict {
	if len(text) == 0 || len(text) > MaxCheckBytes {
		return Verdict{unknown, unknown}
	}
	ev, end := readCues(text)
	return Verdict{ev.compareTarget(target), target.videoSignal(end)}
}

func (v Verdict) rejection() string {
	switch {
	case v.Language == "no" && v.Video == "other":
		return "wrong_both"
	case v.Language == "no":
		return "wrong_language"
	case v.Video == "other":
		return "wrong_episode"
	default:
		return ""
	}
}

var timing = regexp.MustCompile(`^(?:[0-9]{1,3}:)?[0-5][0-9]:[0-5][0-9][.,][0-9]{3}[ \t]+-->[ \t]+(?:([0-9]{1,3}):)?([0-5][0-9]):([0-5][0-9])[.,]([0-9]{3})(?:[ \t]|$)`)

func readCues(text []byte) (cueEvidence, float64) {
	ev := newCueEvidence()
	var end float64
	var cue, skip bool
	var lines []string
	flush := func() {
		ev.addCue(lines)
		lines = lines[:0]
	}
	for line := range bytes.Lines(bytes.TrimPrefix(text, []byte(utf8BOM))) {
		line = bytes.TrimSpace(line)
		switch {
		case len(line) == 0:
			flush()
			cue, skip = false, false
		case skip:
			continue
		case !cue && (bytes.HasPrefix(line, []byte("NOTE")) || bytes.Equal(line, []byte("STYLE")) || bytes.Equal(line, []byte("REGION"))):
			skip = true
		case bytes.Contains(line, []byte("-->")):
			match := timing.FindSubmatch(line)
			cue = match != nil
			if cue {
				end = max(end, endSeconds(match))
			}
		case cue:
			lines = append(lines, string(line))
		}
	}
	flush()
	return ev, end
}

func endSeconds(groups [][]byte) float64 {
	number := func(i int) float64 {
		n, _ := strconv.Atoi(string(groups[i]))
		return float64(n)
	}
	return number(1)*3600 + number(2)*60 + number(3) + number(4)/1000
}

func (t CheckTarget) videoSignal(end float64) string {
	season, episode := episodeOf(t.Video)
	if episode > 0 && t.hasConsistentEpisodeMismatch(season, episode) {
		return "other"
	}
	// Sparse or forced tracks often end early. Allow short credit overruns too.
	if t.Duration > 0 && end > 0 && (end-t.Duration > max(60, t.Duration*0.1) || end < t.Duration*0.6) {
		return "suspect"
	}
	return unknown
}

func (t CheckTarget) hasConsistentEpisodeMismatch(season, episode int) bool {
	fileMatch, fileDiff := nameSignal(t.FileName, season, episode)
	relMatch, relDiff := nameSignal(t.Release, season, episode)
	metaMatch := t.Season > 0 && t.Episode > 0 && t.Season == season && t.Episode == episode
	metaDiff := different(t, season, episode)
	return (fileDiff || relDiff || metaDiff) && !(fileMatch || relMatch || metaMatch)
}

func different(t CheckTarget, season, episode int) bool {
	return t.Season > 0 && t.Season != season || t.Episode > 0 && t.Episode != episode
}

func nameSignal(name string, season, episode int) (matched, differed bool) {
	s, e := episodeOf(name)
	if e <= 0 {
		return false, false
	}
	return s == season && e == episode, s != season || e != episode
}

var episodeMark = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:[st]([0-9]{1,3})[ ._-]*e([0-9]{1,4})|([0-9]{1,2})x([0-9]{2,3}))`)
var continuation = regexp.MustCompile(`(?i)^(?:[a-z0-9]|[^a-z0-9]+(?:and |to |até |a |e |y )?e?[0-9]{1,3}(?:[^a-z0-9]|$))`)

func episodeOf(name string) (int, int) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	marks := episodeMark.FindAllStringSubmatchIndex(name, 2)
	if len(marks) != 1 {
		return 0, 0
	}
	m := marks[0]
	if continuation.MatchString(name[m[1]:]) {
		return 0, 0
	}
	pair := m[2:6]
	if pair[0] < 0 {
		pair = m[6:]
		codec := name[pair[2]:pair[3]]
		if codec == "264" || codec == "265" {
			return 0, 0
		}
	}
	season, _ := strconv.Atoi(name[pair[0]:pair[1]])
	episode, _ := strconv.Atoi(name[pair[2]:pair[3]])
	return season, episode
}
