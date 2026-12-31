package subtitles

import (
	"fmt"
	"strings"
	"testing"
)

// Original dialogue. Each row has independent truth labels for both axes.
var checkPairs = []struct {
	declared, spoken, video, sub, line string
	other                              bool
}{
	{"pt", "en", "S01E01", "S01E02", "You left the ladder here and I cannot find my way back.", true},
	{"pt", "es", "S01E02", "S01E02", "No quiero que los niños vuelvan sin sus zapatos de la escuela.", false},
	{"en", "pt", "S01E03", "S01E01", "Eu não sei se você ainda tem aquela chave do portão.", true},
	{"es", "en", "S01E04", "1x04", "Why are you carrying the blue chair when we have no table?", false},
	{"es", "pt", "S02E01", "S01E01", "Ele disse que não vai sair daqui sem o mapa da mina.", true},
	{"en", "es", "S02E02", "S02E02", "¿Dónde están las cartas que yo te dejé en el buzón?", false},
	{"pt", "en", "S02E03", "2x07", "We can take the bus if you do not want to walk.", true},
	{"pt", "es", "S02E04", "T02E04", "La puerta está abierta pero los gatos no quieren salir al sol.", false},
	{"en", "pt", "S03E01", "S03E11", "Você pode me dizer por que ela não veio aqui hoje?", true},
	{"es", "pt", "S03E02", "S03E02", "A gente vai embora quando o sino da torre tocar de novo.", false},
	{"en", "es", "S03E03", "S03E04", "Hay una luz en el río y nadie sabe lo que es.", true},
	{"es", "en", "S03E04", "S03E04", "She will be here before we can finish the new sign.", false},
	{"pt", "en", "S04E01", "S04E02", "Do you think they know what we did with the spare sails?", true},
	{"en", "pt", "S04E02", "4x02", "Não era para você ter contado isso ao dono do barco.", false},
	{"es", "pt", "S04E03", "S04E05", "Eu estava com medo de que o trem não fosse parar.", true},
	{"pt", "es", "S04E04", "S04E04", "Yo no sé si tienes otra copia del libro en tu casa.", false},
	{"pt", "pt", "S05E01", "S05E02", "Ela não sabe que o farol da ilha já está aceso.", true},
	{"en", "en", "S05E02", "S05E03", "I will bring my tools if you can open the shed.", true},
	{"es", "es", "S05E03", "S05E04", "El perro de la vecina se fue con los otros al parque.", true},
	{"pt", "pt", "S05E04", "S06E04", "Nós temos que levar as caixas para dentro antes da chuva.", true},
	{"en", "en", "S06E01", "6x03", "There is a hole in the roof and it gets bigger every day.", true},
	{"es", "es", "S06E02", "S06E01", "No le digas a tu madre que he perdido las llaves del coche.", true},
	{"pt", "pt", "S06E03", "T06E04", "O que você quer fazer com os pedaços que sobraram do vidro?", true},
	{"en", "en", "S06E04", "S06E05", "You could ask him why he put the garden on our roof.", true},
	{"es", "es", "S07E01", "S07E01", "Los vecinos han dicho que no hay más agua en la fuente.", false},
	{"pt", "pt", "S07E02", "S07E02", "Se a loja fechar agora eu não vou conseguir comprar o pão.", false},
	{"en", "en", "S07E03", "S07E03", "The rain was so loud that I could not hear your bell.", false},
	{"es", "es", "S07E04", "S07E04", "Ella tiene que ir al mercado antes de que se vaya el tren.", false},
	{"pt", "pt", "S08E01", "8x01", "Não deixe os livros na mesa porque ela vai pintar tudo.", false},
	{"en", "en", "S08E02", "S08E02", "Where did you hide my hat and why is it wet?", false},
	{"es", "es", "S08E03", "S08E03", "¿Qué haces aquí si ya no tienes nada que vender en la plaza?", false},
	{"pt", "pt", "S08E04", "S08E04", "Eu nunca vi um peixe tão grande assim fora da água.", false},
	{"en", "en", "S09E01", "S09E01", "He has the key but we still need to find a lock.", false},
	{"es", "es", "S09E02", "9x02", "Si quieres podemos dejar las bolsas en el patio de mi hermana.", false},
	{"pt", "pt", "S09E03", "S09E03", "O rádio não funciona desde que você mexeu nos fios da antena.", false},
	{"en", "en", "S09E04", "S09E04", "They were waiting for us on the wrong side of the lake.", false},
	{"es", "es", "S10E01", "S10E01", "Tengo un regalo para ti pero no lo abras hasta la noche.", false},
	{"pt", "pt", "S10E02", "S10E02", "Silêncio!", false},
	{"en", "en", "S10E03", "S10E03", "North!", false},
	{"es", "es", "S10E04", "S10E04", "¡Peligro!", false},
}

type proof struct{ negative, caught, falseReject, conclusive int }

func (p *proof) count(negative, rejected, conclusive bool) {
	if negative {
		p.negative++
	}
	if rejected && negative {
		p.caught++
	}
	if rejected && !negative {
		p.falseReject++
	}
	if conclusive {
		p.conclusive++
	}
}
func (p proof) verify(t *testing.T, axis string) {
	n := len(checkPairs)
	t.Logf("%s: negatives %d/%d, caught %d/%d, false rejections %d, conclusive %d/%d", axis, p.negative, n, p.caught, p.negative, p.falseReject, p.conclusive, n)
	if n < 40 || 3*p.negative < n || 5*p.caught < 4*p.negative || p.falseReject != 0 {
		t.Errorf("%s failed", axis)
	}
}
func TestCheckProof(t *testing.T) {
	var lang, video proof
	for i, p := range checkPairs {
		text := "1\r\n00:00:01,000 --> 00:00:06,500\r\n<i>" + p.line + "</i>"
		if i%2 == 0 {
			text = "WEBVTT\n\n00:01.000 --> 00:06.500 align:start\n<v Ava>" + p.line
		}
		result := Check([]byte(text), CheckTarget{Video: p.video + ".mkv", FileName: p.sub + ".srt", Language: p.declared})
		lang.count(p.declared != p.spoken, result.Language == "no", result.Language != "unknown")
		video.count(p.other, result.Video == "other", result.Video != "unknown")
		if result.Language == "yes" && p.spoken != p.declared || result.Language == "no" && p.spoken == p.declared || result.Video == "other" && !p.other {
			t.Errorf("pair %d: %+v", i, result)
		}
	}
	lang.verify(t, "language")
	video.verify(t, "episode")
	if 10*lang.conclusive < 7*len(checkPairs) {
		t.Fatal("too few language decisions")
	}
}
func TestCheckLanguage(t *testing.T) {
	for _, c := range []struct{ lang, line, want string }{
		{"pt-BR", "Eu não sei se você vai gostar do nosso novo vizinho.", "unknown"},
		{"pt-PT", "O ônibus chegou e eu não sei onde deixei meu celular e o trem já vai sair.", "no"},
		{"pt-BR", "O meu telemóvel não está no autocarro e eu não sei onde o deixei.", "no"},
		{"por", "Eu não sei se ele tem dinheiro para o resto da viagem.", "yes"},
		{"fr", "We are not ready to go with you just yet.", "unknown"},
		{"pt", "<v the you are that not this we>Sim.", "unknown"},
		{"pt", "the the the the the the the the", "unknown"},
		{"pt", "We are here with you and they know. Eu não sei se você tem o mapa da ilha.", "unknown"},
	} {
		text := "WEBVTT\n\nNOTE you are the one that we have seen\n\n00:02.000 --> 00:03.000\n" + c.line
		if got := Check([]byte(text), CheckTarget{Language: c.lang}); got.Language != c.want {
			t.Errorf("%s got %+v want %s", c.line, got, c.want)
		}
	}
}
func TestCheckVideo(t *testing.T) {
	text := []byte("1\n00:01:00,000 --> 00:45:10,000\nOi!")
	for _, c := range []struct {
		video, file string
		duration    float64
		want        string
	}{
		{"S01E01", "S01E02", 0, "other"}, {"S01E01", "S01E01", 0, "unknown"},
		{"S01E01", "S01E01", 2700, "unknown"}, {"S01E01", "S01E01", 1200, "suspect"},
		{"S01E02", "S01E01-E02", 0, "unknown"}, {"S01E01E02", "S01E02", 0, "unknown"},
		{"S01E01", "5.1x264.1920x1080", 0, "unknown"}, {"S01E02/film", "S01E01", 0, "unknown"},
	} {
		got := Check(text, CheckTarget{Video: c.video, FileName: c.file, Duration: c.duration})
		if got.Video != c.want {
			t.Errorf("%+v got %+v", c, got)
		}
	}
	for _, n := range []int{2 << 20, 2<<20 + 1} {
		input := fmt.Sprintf("00:00:01.000 --> 00:04:12.000\n%s", "We are going to the coast and you can come with us.")
		input += strings.Repeat(" ", n-len(input))
		if got := Check([]byte(input), CheckTarget{Language: "pt"}); (got.Language == "no") != (n == 2<<20) {
			t.Errorf("size %d: %+v", n, got)
		}
	}
}

func TestCheckIgnoresAmbiguousEvidence(t *testing.T) {
	text := []byte("WEBVTT\n\n00:01.000 --> 00:03.000\nNo lago eu te vi por aqui e no portão te vi de novo.")
	for _, name := range []string{"S02E03E04", "S02E03-04", "S02E03-E04", "S02E03_04", "S02E03x04", "S02E03+04", "S02E03+E04", "S02E03 & E04", "S02E03 & 04", "S02E03–E04", "S02E03.S02E04"} {
		got := Check(text, CheckTarget{Video: "S02E04", FileName: name, Language: "pt"})
		if got.Video == "other" || got.Language == "no" {
			t.Errorf("%s false rejection %+v", name, got)
		}
	}
	for _, name := range []string{"Serie_S01E03_pt.srt", "Serie.S1E3.pt.srt", "Serie.1x03.srt"} {
		got := Check(text, CheckTarget{Video: "Serie.S01E04.mkv", FileName: name})
		if got.Video != "other" {
			t.Errorf("%s missed wrong episode", name)
		}
	}
}

func TestCheckSharedWordsDoNotReject(t *testing.T) {
	for _, tc := range []struct{ language, line string }{
		{"pt", "Se te vir no cais por volta das seis, que tal um passeio para casa?"},
		{"es", "Si no sales de aquí, que se lo diga al señor de la tienda."},
		{"pt", "No fim, tu viste todo o esforço que fiz para salvá-lo."},
		{"es", "Se nos da bien a los dos. ¿Os gusta?"},
		{"pt", "No café te espero por um minuto, para que a festa comece."},
		{"pt", "No café te espero por um minuto, para que a gente siga em frente."},
		{"en", "No, my dear, a rose is a rose."},
	} {
		v := Check([]byte("00:01.000 --> 00:02.000\n"+tc.line), CheckTarget{Language: tc.language})
		if v.Language == "no" {
			t.Errorf("false rejection %q", tc.line)
		}
	}
}
