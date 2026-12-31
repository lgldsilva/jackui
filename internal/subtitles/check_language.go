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
	"pt-BR":     "ônibus celular banheiro trem geladeira garoto garotinha cadê grana",
	"pt-PT":     "autocarro telemóvel comboio frigorífico miúdo miúda fixe rapariga ecrã",
}

func (w wordSet) add(line string) {
	var tag bool
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 && word.Len() <= 24 {
			key := word.String()
			if knownWords[key] {
				w[key] = true
			}
		}
		word.Reset()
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
		case unicode.IsLetter(r):
			word.WriteRune(unicode.ToLower(r))
		default:
			flush()
		}
	}
	flush()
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

// Shared words contribute to volume but cannot establish the language alone.
func (w wordSet) detected() string {
	first, second := 0, 0
	lang := ""
	for _, code := range []string{"pt", "en", "es"} {
		n := w.score(code) + w.score(code+"-shared")
		if n > first {
			lang, first, second = code, n, first
		} else {
			second = max(n, second)
		}
	}
	if first < 5 || first < 2*second || w.score(lang) < 2 {
		return ""
	}
	return lang
}

func (w wordSet) compare(expected string) string {
	actual := w.detected()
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
	br, pt := w.score("pt-BR"), w.score("pt-PT")
	if min(br, pt) > 0 || max(br, pt) < 2 {
		return unknown
	}
	if (br > pt) == (expected == "pt-br") {
		return "yes"
	}
	return "no"
}
