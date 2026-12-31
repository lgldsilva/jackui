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
	"pt-BR":     "ônibus celular banheiro geladeira cadê grana",
	"pt-PT":     "autocarro telemóvel frigorífico fixe ecrã",
}

type cueEvidence struct {
	words        wordSet
	langCues     map[string]int
	dialogueCues int
}

func newCueEvidence() cueEvidence {
	return cueEvidence{words: make(wordSet), langCues: make(map[string]int)}
}

type wordToken struct {
	lower      string
	title      bool
	breakAfter bool
}

func isTitleWord(runes []rune) bool {
	if len(runes) < 2 || !unicode.IsUpper(runes[0]) {
		return false
	}
	for _, r := range runes[1:] {
		if unicode.IsLower(r) {
			return true
		}
	}
	return false
}

func tokenizeLine(line string) []wordToken {
	var tokens []wordToken
	var word []rune
	var tag bool
	flush := func(punct bool) {
		if len(word) > 0 && len(word) <= 24 {
			tokens = append(tokens, wordToken{
				lower:      strings.ToLower(string(word)),
				title:      isTitleWord(word),
				breakAfter: punct,
			})
		} else if punct && len(tokens) > 0 {
			tokens[len(tokens)-1].breakAfter = true
		}
		word = word[:0]
	}
	for _, r := range line {
		switch {
		case r == '<' || r == '{':
			flush(true)
			tag = true
		case r == '>' || r == '}':
			tag = false
		case tag:
			continue
		case unicode.IsLetter(r):
			word = append(word, r)
		default:
			flush(!unicode.IsSpace(r))
		}
	}
	flush(true)
	return tokens
}

func (e *cueEvidence) addCue(lines []string) {
	if len(lines) == 0 {
		return
	}
	for _, line := range lines {
		if strings.ContainsAny(line, "♪♫") {
			return
		}
	}
	e.dialogueCues++
	cueWords := make(wordSet)
	for _, line := range lines {
		cueWords.addTokens(tokenizeLine(line))
	}
	for word := range cueWords {
		e.words[word] = true
	}
	for _, code := range []string{"pt", "en", "es", "pt-BR", "pt-PT"} {
		if cueWords.score(code) > 0 {
			e.langCues[code]++
		}
	}
}

func (w wordSet) addTokens(tokens []wordToken) {
	for i, tok := range tokens {
		if !knownWords[tok.lower] {
			continue
		}
		if tok.title && !tok.breakAfter && i+1 < len(tokens) && tokens[i+1].title {
			continue
		}
		w[tok.lower] = true
	}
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
	winUnique := e.words.score(winner)
	for _, code := range []string{"pt", "en", "es"} {
		if code == winner {
			continue
		}
		other := e.words.score(code)
		if other >= 2 && winUnique < 3*other {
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
	if e.dialogueCues >= 2 && e.langCues[lang] < 2 {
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
	if e.dialogueCues >= 2 && e.langCues[dominant] < 2 {
		return unknown
	}
	if strings.EqualFold(dominant, expected) {
		return "yes"
	}
	return "no"
}
