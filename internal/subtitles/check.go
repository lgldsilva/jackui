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
	video, videoRest := readEpisode(t.Video)
	if video.episode > 0 && t.hasConsistentEpisodeMismatch(video, videoRest) {
		return "other"
	}
	// Sparse or forced tracks often end early. Allow short credit overruns too.
	if t.Duration > 0 && end > 0 && (end-t.Duration > max(60, t.Duration*0.1) || end < t.Duration*0.6) {
		return "suspect"
	}
	return unknown
}

type episodeMarker struct {
	season, episode int
	ambiguous       bool
}

// Audio channels (DDP5.1, AAC2.0) are no episode number.
var audioChannels = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:ddpa?|dd\+?|e?ac-?3|aac|dts(?:-?(?:hd|ma|x))*|ma|truehd|atmos|l?pcm|flac|opus)[ ._-]*[1-9]\.[0-2](?:[^0-9]|$)`)
var standaloneNumber = regexp.MustCompile(`[0-9]+`)

// maybeAbsolute reports whether one marker may count episodes across seasons
// (S01E13 for S02E01): the lower season then has the higher episode.
func maybeAbsolute(a, b episodeMarker) bool {
	if a.season > b.season {
		a, b = b, a
	}
	return b.episode > 0 && a.season < b.season && a.episode > b.episode
}

// mentions reports whether n shows up outside the marker: another numbering or
// a range, so the marker alone does not prove a different episode.
func mentions(rest string, n int) bool {
	for _, raw := range standaloneNumber.FindAllString(audioChannels.ReplaceAllString(rest, " "), -1) {
		if got, err := strconv.Atoi(raw); err == nil && got == n {
			return true
		}
	}
	return false
}

func (t CheckTarget) hasConsistentEpisodeMismatch(video episodeMarker, videoRest string) bool {
	if t.Season == video.season && t.Episode == video.episode {
		return false
	}
	// Metadata may confirm the episode, never deny it alone: sites often
	// number a series in absolute terms.
	mismatch := false
	for _, name := range []string{t.FileName, t.Release} {
		mark, rest := readEpisode(name)
		// Ranges and release suffixes may include this episode. Only an
		// absent marker leaves the decision entirely to other sources.
		if mark.ambiguous || mark == video || mentions(rest, video.episode) || mark.episode > 0 && mentions(videoRest, mark.episode) || maybeAbsolute(mark, video) {
			return false
		}
		mismatch = mismatch || mark.episode > 0
	}
	return mismatch
}

var episodeMark = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:[st]([0-9]{1,3})[ ._-]*e[ ._-]*([0-9]{1,4})|([0-9]{1,2})[ ._-]*x[ ._-]*([0-9]{2,3})|(?:season|temporada)[ ._-]*([0-9]{1,3})[ ._-]+(?:(?:episode|epis[oóÓ]dio|ep\.?)[ ._-]*|e)([0-9]{1,4})|([0-9]{1,3})[ªaºo]?[ ._-]*temporada[ ._-]+(?:(?:epis[oóÓ]dio|ep\.?)[ ._-]*|e)([0-9]{1,4}))`)

// A season written in words beside another number: an episode in a spelling
// not read above, or a list of seasons. Either way it proves nothing.
var looseSeason = regexp.MustCompile(`(?i)(?:(?:seasons?|temporadas?|temp\.?)[ ._-]*[0-9]{1,3}|[0-9]{1,3}(?:[ªaºo]|st|nd|rd|th)?[ ._-]*(?:season|temporada|temp\.?))[^a-z0-9][^0-9]{0,12}[0-9]{1,3}(?:v[0-9])?(?:[^a-z0-9]|$)`)

var continuation = regexp.MustCompile(`(?i)^(?:[a-z0-9]|[^a-z0-9]+(?:and |to |até |a |e |y )?e?[0-9]{1,3}(?:[^a-z0-9]|$))`)

func episodePair(match []int) (seasonIdx, epIdx int, isX bool) {
	for i := 2; i+1 < len(match); i += 4 {
		if match[i] >= 0 {
			return i, i + 2, i == 6
		}
	}
	return -1, -1, false
}

// Audio channel + codec (DDP5.1.x264) is neither an episode nor a range.
func parseEpisodeMark(name string, m []int) (episodeMarker, bool) {
	seasonIdx, epIdx, isX := episodePair(m)
	if seasonIdx < 0 {
		return episodeMarker{}, false
	}
	raw := name[m[epIdx]:m[epIdx+1]]
	if isX && (raw == "264" || raw == "265") {
		return episodeMarker{}, false
	}
	season, _ := strconv.Atoi(name[m[seasonIdx]:m[seasonIdx+1]])
	episode, _ := strconv.Atoi(raw)
	return episodeMarker{season: season, episode: episode}, true
}

func episodeOf(name string) episodeMarker {
	mark, _ := readEpisode(name)
	return mark
}

// readEpisode also returns the name without the marker it read.
func readEpisode(name string) (episodeMarker, string) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	var found episodeMarker
	seen := false
	unread := ""
	for {
		m := episodeMark.FindStringSubmatchIndex(name)
		if m == nil {
			break
		}
		mark, valid := parseEpisodeMark(name, m)
		if seen && (valid || continuation.MatchString(name[:m[0]])) {
			return episodeMarker{ambiguous: true}, ""
		}
		if valid {
			found, seen = mark, true
			unread += name[:m[0]] + "|"
		} else {
			unread += name[:m[1]]
		}
		name = name[m[1]:]
	}
	if seen && continuation.MatchString(name) || looseSeason.MatchString(unread+name) {
		return episodeMarker{ambiguous: true}, ""
	}
	return found, unread + name
}
