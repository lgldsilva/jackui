package subtitles

import (
	"strings"
	"unicode"
)

// Repeating a name or a refrain should not win a vote.
type wordSet map[string]bool

var vocabulary = map[string]string{
	"pt":        "não eu você ele ela nós vocês eles elas meu minha isso isto aquele aquela aqui uma já são estou estava tem temos tenho foi vai vou sei das ao um com sem mais muito também então tudo quando fazer onde",
	"pt-shared": "é está da do dos nos na os as mas gente para porque se que",
	"es":        "yo tú usted él ella nosotros ustedes ellos ellas mi mis sus esa eso aquí una es hay ya están estoy tiene tienes tengo fue voy sé del al en el la con sin pero muy también entonces cuando hacer dónde si puedo quiero un y más han",
	"es-shared": "no los las todo para porque que lo le tu he",
	"en":        "i you she we they it this that these my your our his her and the an to of in for on with from here there is are was were be have has had does did will would can could not but if when what how why where who know want go so at",
	"en-shared": "he a do as",
	// Directions and notices often address the reader in the second person.
	// Require independent conversational evidence before deciding the language.
	"en-speech": "i we my our she he they her his was were did",
	"pt-speech": "eu nós meu minha ele ela eles elas gente sei estou tenho vou temos estava era foi",
	"es-speech": "yo nosotros mi mis él ella ellos ellas sé estoy tengo voy quiero puedo fue",
	"pt-BR":     "ônibus celular",
	"pt-PT":     "autocarro telemóvel",
}

type cueEvidence struct {
	words     wordSet
	langCues  map[string]int
	totalCues int
	longCue   bool
}

func newCueEvidence() cueEvidence {
	return cueEvidence{words: make(wordSet), langCues: make(map[string]int)}
}

type wordToken struct {
	lower       string
	capitalized bool
}

func tokenizeLine(line string) []wordToken {
	var tokens []wordToken
	var word []rune
	var tag, ended bool
	flush := func() {
		if len(word) > 0 && len(word) <= 24 {
			token := wordToken{lower: strings.ToLower(string(word)), capitalized: unicode.IsUpper(word[0])}
			tokens = append(tokens, token)
		}
		word = word[:0]
	}
	for _, r := range line {
		switch {
		case r == '<' || r == '{':
			flush()
			tag = true
		case r == '>' || r == '}':
			tag = false
		case tag:
			continue
		case r == '/' || r == '|' || unicode.IsSymbol(r) || len(tokens) > 0 && unicode.Is(unicode.Pd, r):
			return nil
		case r == '.' || r == '!' || r == '?' || r == '…':
			flush()
			ended = true
		case ended && unicode.IsLetter(r):
			// Another sentence may be a parallel translation.
			return nil
		case unicode.IsLetter(r):
			word = append(word, r)
		default:
			flush()
		}
	}
	if !ended {
		return nil
	}
	return tokens
}

// Count every cue in the denominator. Signs, names and parallel translations
// must not let a single line of foreign dialogue speak for the whole track.
func (e *cueEvidence) addCue(lines []string) {
	if len(lines) == 0 {
		return
	}
	e.totalCues++
	if len(lines) != 1 || strings.ContainsAny(lines[0], "[]") || strings.Count(lines[0], "<lang ") > 1 {
		return
	}
	tokens := tokenizeLine(lines[0])
	words := dialogueWords(tokens)
	if len(words) == 0 {
		return
	}
	e.longCue = e.longCue || len(tokens) >= 8
	question := strings.ContainsRune(lines[0], '?')
	for word := range words {
		e.words[word] = true
	}
	for _, code := range []string{"pt", "en", "es"} {
		if words.supportsDialogue(code, question) {
			e.langCues[code]++
		}
	}
	for _, code := range []string{"pt-BR", "pt-PT"} {
		if words.score(code) > 0 {
			e.langCues[code]++
		}
	}
}

// A question elsewhere in the track cannot turn a sign into dialogue.
func (w wordSet) supportsDialogue(code string, question bool) bool {
	unique := w.score(code)
	return unique > 0 && unique+w.score(code+"-shared") >= 3 && (question || w.score(code+"-speech") > 0)
}

func dialogueWords(tokens []wordToken) wordSet {
	words := make(wordSet)
	lower := 0
	for i, tok := range tokens {
		if !tok.capitalized {
			lower++
		} else if i != 0 || len(tokens) < 2 || tokens[1].capitalized {
			continue
		}
		if knownWords[tok.lower] {
			words[tok.lower] = true
		}
	}
	if lower < 4 || 2*lower <= len(tokens) {
		return nil
	}
	return words
}

var knownWords = func() wordSet {
	set := make(wordSet)
	for _, list := range vocabulary {
		for word := range strings.FieldsSeq(list) {
			set[word] = true
		}
	}
	return set
}()

func (w wordSet) score(language string) int {
	n := 0
	for word := range strings.FieldsSeq(vocabulary[language]) {
		if w[word] {
			n++
		}
	}
	return n
}

func (e cueEvidence) bilingualConflict(winner string) bool {
	for _, code := range []string{"pt", "en", "es"} {
		if code == winner {
			continue
		}
		other := e.words.score(code)
		if other >= 2 {
			return true
		}
	}
	return false
}

// Shared words contribute to volume but cannot establish the language alone.
func (e cueEvidence) detected() string {
	first, second := 0, 0
	lang := ""
	for _, code := range []string{"pt", "en", "es"} {
		n := e.words.score(code) + e.words.score(code+"-shared")
		if n > first {
			lang, first, second = code, n, first
		} else {
			second = max(n, second)
		}
	}
	if first < 5 || first < 2*second || e.words.score(lang) < 2 {
		return ""
	}
	// A single cue must carry an entire sentence. In longer tracks require
	// independent support in a majority of cues, never just scattered words.
	if e.totalCues == 1 && !e.longCue || 2*e.langCues[lang] <= e.totalCues {
		return ""
	}
	if e.bilingualConflict(lang) {
		return ""
	}
	return lang
}

func (e cueEvidence) compareTarget(target CheckTarget) string {
	if target.Forced {
		return unknown
	}
	return e.compare(target.Language)
}

func (e cueEvidence) compare(expected string) string {
	actual := e.detected()
	expected = strings.ToLower(strings.ReplaceAll(expected, "_", "-"))
	base, _, _ := strings.Cut(expected, "-")
	switch base {
	case "por":
		base = "pt"
	case "eng":
		base = "en"
	case "spa":
		base = "es"
	case "pt", "en", "es":
	default:
		return unknown
	}
	if actual == "" {
		return unknown
	}
	if actual != base {
		return "no"
	}
	if expected != "pt-pt" && expected != "pt-br" {
		return "yes"
	}
	return e.compareVariant(expected)
}

func (e cueEvidence) compareVariant(expected string) string {
	br, pt := e.words.score("pt-BR"), e.words.score("pt-PT")
	if min(br, pt) > 0 || max(br, pt) < 2 {
		return unknown
	}
	dominant := "pt-PT"
	if br > pt {
		dominant = "pt-BR"
	}
	if e.totalCues >= 2 && e.langCues[dominant] < 2 {
		return unknown
	}
	if strings.EqualFold(dominant, expected) {
		return "yes"
	}
	return "no"
}
