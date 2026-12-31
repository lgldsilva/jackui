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
	for _, name := range []string{"Anime.S01E00.S01E03", "Anime.S02E01 [13].pt.srt", "Anime.S02E01v2.pt.srt", "Anime.S02E01-E02", "Anime.S01E13.S02E01", "Anime.2x01v2"} {
		for _, target := range []CheckTarget{{FileName: name}, {Release: name}} {
			target.Video, target.Season, target.Episode = "Anime.S02E01.mkv", 1, 13
			if got := Check(text, target); got.Video != unknown {
				t.Errorf("file=%q release=%q got %q, want unknown", target.FileName, target.Release, got.Video)
			}
		}
	}
	for _, name := range []string{"Anime.pt.srt", "Anime.5.1x264.srt", "Anime.1920x1080.srt", "Anime.x264.srt", "Anime Season 2 E.srt", "Anime.2024.srt"} {
		target := CheckTarget{Video: "Anime.S02E01.mkv", FileName: name, Season: 1, Episode: 13}
		if got := Check(text, target); got.Video != unknown {
			t.Errorf("absent episode %q got %q, want unknown", name, got.Video)
		}
	}
}

func TestCheckCommonEpisodeSpellings(t *testing.T) {
	text := vttFromCues("Olá!")
	spellings := []string{
		"S02E01", "s2e1", "S02 E01", "S02 E 01",
		"S02.E01", "S02.E.01", "S02-E01",
		"2x01",
		"2 x 01",
		"T02E01",
		"Season 2 Episode 1",
		"Season 2 E 01",
		"Temporada 2 E 01",
		"Temporada 2 Episódio 1",
		"2ª Temporada Episódio 1",
		"2ª Temporada E01",
		"2ª Temporada E 01",
		"2a.Temporada.E01",
		"2ª Temporada - 01",
		"2ª Temp. E01",
		"Temporada 2 - 01",
		"Temporada 2 Cap. 01",
		"2nd Season - 01",
		"2nd Season E01",
	}
	for _, spelling := range spellings {
		name := "Anime " + spelling + ".pt.srt"
		t.Run(spelling, func(t *testing.T) {
			mark := episodeOf(name)
			if !mark.ambiguous && (mark.season != 2 || mark.episode != 1) {
				t.Fatalf("episodeOf(%q) = %+v, want {2 1 false} or ambiguous", name, mark)
			}
			targets := []CheckTarget{
				{Video: "Anime.S02E01.mkv", FileName: name, Season: 1, Episode: 13},
				{Video: "Anime.S02E01.mkv", Release: name, Season: 1, Episode: 13},
				{Video: "Anime " + spelling + ".mkv", FileName: "Anime.S02E01.pt.srt", Season: 1, Episode: 13},
			}
			for _, target := range targets {
				if got := Check(text, target); got.Video != unknown {
					t.Errorf("target=%+v got %q, want unknown", target, got.Video)
				}
			}
		})
	}
}

func TestCheckNonEpisodeNames(t *testing.T) {
	for _, name := range []string{"Anime Temporada 2.srt", "Anime.Season.2.1080p.srt", "Anime 2ª Temporada 1080p.srt", "Anime.1920x1080.srt", "Anime.x264.srt", "Anime.5.1x264.srt", "Anime Season 2 E.srt", "Anime.2024.srt"} {
		if mark := episodeOf(name); mark.episode != 0 || mark.ambiguous {
			t.Errorf("negative control episodeOf(%q) = %+v, want absent", name, mark)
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

func TestCheckIgnoresCodecsBeforeCountingEpisodes(t *testing.T) {
	for _, video := range []string{
		"Serie.S01E02.WEB-DL.DDP5.1.x264.mkv",
		"Serie.S01E02.WEB-DL.DDP5.1.x265.mkv",
		"Serie.S01E02.WEB-DL.DDP5.1.x 264.mkv",
		"Serie.S01 E 02.x264.mkv",
		"Serie.S01E02.1.x264.mkv",
		"Serie.S01E02.DDP5.1.x265_group.mkv",
		"Serie.1.x264.1.x265.S01E02.mkv",
	} {
		if mark := episodeOf(video); mark != (episodeMarker{season: 1, episode: 2}) {
			t.Errorf("%q = %+v, want S01E02", video, mark)
		}
		target := CheckTarget{Video: video, FileName: "Serie.S01E03.pt.srt"}
		if got := Check(vttFromCues("Olá!"), target); got.Video != "other" {
			t.Errorf("%q: got %s, want other", video, got.Video)
		}
	}
}

func TestCheckSeasonListProvesNoEpisode(t *testing.T) {
	for _, name := range []string{"Temporadas 2 e 3", "Temporada 2 e 3", "Serie - Temporada 01 e 03", "Serie Season 1 - 3"} {
		if mark := episodeOf(name); !mark.ambiguous {
			t.Errorf("episodeOf(%q) = %+v, want ambiguous", name, mark)
		}
	}
}

// The absolute number and the one within the season name the same episode.
func TestCheckTwoNumberingsProveNothing(t *testing.T) {
	text := vttFromCues("Olá!")
	seasons := []string{"Temporada 2 E 01", "Temporada 2 - 01", "2ª Temporada E 01", "Temporada 2 E 01v2", "2nd Season - 01v2", "Temporada 2 E01", "S02E01"}
	for _, season := range seasons {
		for _, name := range []string{"Anime - S01E13 (" + season + ").pt.srt", "Anime - " + season + " (S01E13).pt.srt"} {
			for _, target := range []CheckTarget{
				{Video: "Anime.S02E01.mkv", FileName: name, Release: "Anime WEB-DL", Season: 1, Episode: 13},
				{Video: "Anime.S02E01.mkv", Release: name, Season: 1, Episode: 13},
			} {
				if got := Check(text, target); got.Video != unknown {
					t.Errorf("%q got %q, want unknown", name, got.Video)
				}
			}
		}
	}
	if mark := episodeOf("Anime - Temporada 2 E 01v2.pt.srt"); !mark.ambiguous {
		t.Errorf("a revised release got %+v, want ambiguous", mark)
	}
	if mark := episodeOf("Serie Temporada 2 S02E05.pt.srt"); mark != (episodeMarker{season: 2, episode: 5}) {
		t.Errorf("season in words beside a full mark got %+v, want S02E05", mark)
	}
}

func TestCheckSeasonBesideCodecStillAmbiguous(t *testing.T) {
	text := vttFromCues("Olá!")
	names := []string{
		"Anime - 2nd Season - 01.x265.pt.srt",
		"Anime - Temporada 2 E 01.x264.pt.srt",
		"Anime.Temporada.2.01.x264.srt",
		"Anime - 2ª Temporada - 01.x265.pt.srt",
		"Anime - 2nd Season - 01.x264.pt.srt",
		"Anime - Temporada 2 E 01.x265.pt.srt",
	}
	for _, name := range names {
		if mark := episodeOf(name); !mark.ambiguous {
			t.Errorf("episodeOf(%q) = %+v, want ambiguous", name, mark)
		}
		for _, target := range []CheckTarget{
			{Video: "Anime.S02E01.mkv", FileName: name, Release: "Anime WEB-DL", Season: 1, Episode: 13},
			{Video: "Anime.S02E01.mkv", FileName: "Anime.pt.srt", Release: name, Season: 1, Episode: 13},
		} {
			if got := Check(text, target); got.Video != unknown {
				t.Errorf("file=%q release=%q got %q, want unknown", target.FileName, target.Release, got.Video)
			}
		}
	}
	if mark := episodeOf("Anime.S02E01.x264.srt"); mark != (episodeMarker{season: 2, episode: 1}) {
		t.Errorf("explicit mark before codec got %+v, want S02E01", mark)
	}
}

// Sites number many series in absolute terms: their season and episode alone
// say nothing about a file whose own name does not.
func TestCheckMetadataAloneNeverRejects(t *testing.T) {
	text := vttFromCues("Olá!")
	for _, name := range []string{"[Grupo] Anime S2 - 01 (1080p).pt.srt", "Anime - S02 - 01.pt.srt", "Anime 01.pt.srt", "Anime.pt.srt", "Anime Cap 1.pt.srt", ""} {
		for _, target := range []CheckTarget{{FileName: name, Release: "Anime WEB-DL"}, {Release: name}} {
			target.Video, target.Season, target.Episode = "Anime.S02E01.mkv", 1, 13
			if got := Check(text, target); got.Video != unknown {
				t.Errorf("file=%q release=%q got %q, want unknown", target.FileName, target.Release, got.Video)
			}
		}
	}
	for _, target := range []CheckTarget{{FileName: "Anime.S02E03.pt.srt"}, {Release: "Anime.S02E03.WEB-DL"}} {
		target.Video = "Anime.S02E01.mkv"
		if got := Check(text, target); got.Video != "other" {
			t.Errorf("%+v got %q, want other", target, got.Video)
		}
	}
}

// The video's own episode number anywhere else in a name is a second reading
// of it (absolute numbering, a range), so the name proves nothing.
func TestCheckOwnEpisodeNumberElsewhereNeverRejects(t *testing.T) {
	text := vttFromCues("Olá!")
	for _, target := range []CheckTarget{
		{Video: "Anime.S02E01.mkv", FileName: "Anime - S02 - 01 (S01E13).pt.srt", Release: "Anime WEB-DL"},
		{Video: "Anime.S02E01.mkv", FileName: "Anime - S01E13 (S02 - 01).pt.srt"},
		{Video: "Anime.S02E01.mkv", FileName: "[Grupo] Anime S2 - 01 (1080p).pt.srt", Release: "Anime.S01E13.WEBRip"},
		{Video: "Anime.S02E01.mkv", FileName: "Anime 01v2.pt.srt", Release: "Anime.S01E13.WEBRip"},
		{Video: "Serie.S01E02.mkv", FileName: "Serie.S01E01-02.x264.srt"},
		{Video: "Serie.S01E02.mkv", Release: "Serie.S01E01-02.x265.WEB"},
		{Video: "Serie.S01E02.mkv", FileName: "Serie.S01E01-02DDP5.1.pt.srt"},
		{Video: "Anime - 13 (S02E01).mkv", FileName: "Anime.S02E13.pt.srt", Season: 2, Episode: 13},
		{Video: "Anime - 13 (S02E01).mkv", FileName: "Anime.S01E13.pt.srt", Release: "Anime.S01E13.WEB-DL"},
		{Video: "Anime - S02 - 01 (S01E13).mkv", FileName: "Anime.S02E01.pt.srt", Season: 2, Episode: 1},
		{Video: "Anime.S02E01.mkv", FileName: "Anime.S02.1.pt.srt", Release: "Anime.S01E13"},
		{Video: "Anime.S02E01.mkv", FileName: "Anime - S02 - 01.2CH.pt.srt", Release: "Anime.S01E13"},
	} {
		if target.Season == 0 {
			target.Season, target.Episode = 1, 13
		}
		if got := Check(text, target); got.Video != unknown {
			t.Errorf("%+v got %q, want unknown", target, got.Video)
		}
	}
	for _, name := range []string{"Show.S01E03.1080p.WEB-DL.DDP5.1.H.264.srt", "Show.S01E03.2021.x265.10bit.srt", "Show.S01E03.AAC2.0.srt"} {
		if got := Check(text, CheckTarget{Video: "Show.S01E01.mkv", FileName: name}); got.Video != "other" {
			t.Errorf("%q got %q, want other", name, got.Video)
		}
	}
}

// Absolute numbering: S01E13 may be S02E01 of a show with a 12-episode first
// season. Then the lower season always carries the higher episode.
func TestCheckAbsoluteNumbering(t *testing.T) {
	text := vttFromCues("Olá!")
	for _, tc := range []struct{ video, file, want string }{
		{"Anime.S02E01.mkv", "Anime.S01E13.pt.srt", unknown},
		{"Anime.S01E13.mkv", "Anime.S02E01.pt.srt", unknown},
		{"Anime.S03E02.mkv", "Anime.S01E26.pt.srt", unknown},
		{"Drama.S02E01.mkv", "Drama - 1.2CH (S01E01).pt.srt", unknown},
		{"Show.S02E01.mkv", "Show.S01E01.pt.srt", "other"},
		{"Show.S01E01.mkv", "Show.S02E02.pt.srt", "other"},
		{"Show.S02E05.mkv", "Show.S02E13.pt.srt", "other"},
	} {
		if got := Check(text, CheckTarget{Video: tc.video, FileName: tc.file}); got.Video != tc.want {
			t.Errorf("%s with %s got %q, want %q", tc.video, tc.file, got.Video, tc.want)
		}
	}
}
