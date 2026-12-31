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
}

type Verdict struct {
	Language string `json:"language"`
	Video    string `json:"video"`
}

func Check(text []byte, target CheckTarget) Verdict {
	if len(text) == 0 || len(text) > MaxCheckBytes {
		return Verdict{unknown, unknown}
	}
	words, end := readCues(text)
	return Verdict{words.compare(target.Language), target.videoSignal(end)}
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

func readCues(text []byte) (wordSet, float64) {
	words := make(wordSet)
	var end float64
	var cue, skip bool
	for line := range bytes.Lines(bytes.TrimPrefix(text, []byte(utf8BOM))) {
		line = bytes.TrimSpace(line)
		switch {
		case len(line) == 0:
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
			words.add(string(line))
		}
	}
	return words, end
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
	if episode > 0 && (different(t, season, episode) || differentName(t.FileName, season, episode) || differentName(t.Release, season, episode)) {
		return "other"
	}
	// Sparse or forced tracks often end early. Allow short credit overruns too.
	if t.Duration > 0 && end > 0 && (end-t.Duration > max(60, t.Duration*0.1) || end < t.Duration*0.6) {
		return "suspect"
	}
	return unknown
}

func different(t CheckTarget, season, episode int) bool {
	return t.Season > 0 && t.Season != season || t.Episode > 0 && t.Episode != episode
}

func differentName(name string, season, episode int) bool {
	s, e := episodeOf(name)
	return e > 0 && (s != season || e != episode)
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
