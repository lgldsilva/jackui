package subtitles

import "testing"

func TestCheckRequiresDialogue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"parallel", []string{"Where are you going?\nAonde vai?", "I have to go home.\nPreciso ir pra casa.", "Can we talk?\nPodemos conversar?"}},
		{"parallel without known words", []string{"We have to get out of here.\nPrecisamos sair logo.", "Where did you leave your coat?\nEsqueceu o casaco?"}},
		{"uppercase locations", []string{"NO CENTRO DE LOS ANGELES", "HOTEL LA PAZ", "EL PASO, TEXAS", "DEL RIO, TEXAS"}},
		{"uppercase dialogue", []string{"WE HAVE TO GET OUT OF HERE.", "WHERE DID YOU LEAVE YOUR COAT?"}},
		{"title case", []string{"The End Of The World", "You Are Here", "In The Name Of Love"}},
		{"directions", []string{"← To the city center and the airport", "↑ For your safety stay in the vehicle"}},
		{"inline parallel", []string{"We have to get out of here. Precisamos sair logo.", "Where did you leave your coat? Esqueceu o casaco?"}},
		{"tagged parallel", []string{
			"<lang en>We have to get out of here.</lang> <lang pt>Precisamos sair logo.</lang>",
			"<lang en>Where did you leave your coat?</lang> <lang pt>Esqueceu o casaco?</lang>",
		}},
		{"question after signs", []string{"You are now leaving the city.", "For your safety stay in the vehicle.", "Já terminou de comer a sopa?"}},
		{"dash parallel", []string{"We have to get out of here — Precisamos sair logo.", "Where did you leave your coat — Esqueceu o casaco?"}},
		{"punctuated signs", []string{"You are now leaving the city.", "For your safety stay in the vehicle."}},
		{"bracketed captions", []string{"[We have to get out of here.]", "[Where did you leave your coat?]"}},
		{"long directions", []string{"For your safety please stay in the vehicle at all times.", "You are now leaving the city and entering the national park."}},
		{"sentence case signs", []string{"You are now leaving the city", "For your safety stay in the vehicle"}},
		{"short signs", []string{"You are here", "To the exit", "For your safety", "In case of fire"}},
		{"mostly signs", []string{"EXIT", "STOP", "OPEN", "We have to get out of here.", "Where did you leave your coat?"}},
		{"concentrated", []string{"We have to get out of here.", "You!", "Oi!"}},
		{"one short cue", []string{"You are here with me and him."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, declared := range []string{"pt", "en", "es"} {
				if got := Check(vttFromCues(tc.lines...), CheckTarget{Language: declared}); got.Language != unknown {
					t.Errorf("declared %s got %q, want unknown", declared, got.Language)
				}
			}
		})
	}
}

func TestCheckAmbiguousEpisodeVetoesMetadata(t *testing.T) {
	text := vttFromCues("Olá!")
	for _, name := range []string{"Anime.S02E01 [13].pt.srt", "Anime.S02E01v2.pt.srt", "Anime.S02E01-E02", "Anime.S01E13.S02E01", "Anime.2x01v2"} {
		for _, target := range []CheckTarget{{FileName: name}, {Release: name}} {
			target.Video, target.Season, target.Episode = "Anime.S02E01.mkv", 1, 13
			if got := Check(text, target); got.Video != unknown {
				t.Errorf("file=%q release=%q got %q, want unknown", target.FileName, target.Release, got.Video)
			}
		}
	}
	for _, name := range []string{"Anime.pt.srt", "Anime.5.1x264.srt"} {
		target := CheckTarget{Video: "Anime.S02E01.mkv", FileName: name, Season: 1, Episode: 13}
		if got := Check(text, target); got.Video != "other" {
			t.Errorf("absent episode %q got %q, want other", name, got.Video)
		}
	}
}

func TestCheckUncertainRegionalWords(t *testing.T) {
	for _, tc := range []struct{ lang, first, second string }{
		{"pt-BR", "Eu não sei se o caminhão já chegou ao frigorífico.", "Fixe a placa na entrada antes que ele volte."},
		{"pt-BR", "Eu não sei se o caminhão já chegou ao frigorífico.", "Você vai esperar o autocarro na esquina do parque?"},
		{"pt-PT", "Eu não sei onde ele vai gastar essa grana.", "Cadê a chave que você deixou aqui ontem?"},
	} {
		text := vttFromCues(tc.first, tc.second)
		if got := Check(text, CheckTarget{Language: "pt"}); got.Language != "yes" {
			t.Errorf("base language got %q, want yes", got.Language)
		}
		if got := Check(text, CheckTarget{Language: tc.lang}); got.Language != unknown {
			t.Errorf("%s: %s got %q, want unknown", tc.lang, tc.first, got.Language)
		}
	}
}
