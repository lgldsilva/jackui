package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestStatedYear(t *testing.T) {
	previous := &ChatPrevious{Title: "Duna", Year: 2021}
	for _, tc := range []struct {
		message  string
		previous *ChatPrevious
		year     int
		want     int
	}{
		{"quero baixar strnger things t4 ep 9 legendado", nil, 2016, 0},
		{"tenho blade runner 2049?", nil, 2017, 0},
		{"tenho 1917 legendado em 1080p?", nil, 2019, 0},
		{"e o 2?", previous, 2024, 0},
		{"Duna 2021", nil, 2021, 2021},
		{"Duna (2021) em 4K", nil, 2021, 2021},
		{"Rei.Leao.1994.1080p", nil, 1994, 1994},
		{"e em 4K?", previous, 2021, 2021},
		{"o Titanic de 97", nil, 1997, 1997},
		{"o Titanic de '97", nil, 1997, 1997},
		{"baixa o Superman do ano passado", nil, 2025, 2025},
		{"the Superman from last year", nil, 2025, 2025},
		{"o Batman do fim dos anos 80", nil, 1989, 1989},
		{"o Batman da década de oitenta", nil, 1989, 1989},
		{"DUNA DO MESMO ANO", nil, 2021, 2021},
		{"Todo mundo em pânico no feriado mexicano", nil, 2000, 0},
		{"Duna em 1080p", nil, 0, 0},
		{"tenho Duna_2021_1080p?", nil, 2021, 2021},
		{"tenho 12 Anos de Escravidão?", nil, 2013, 0},
		{"Cem Anos de Solidão", nil, 2024, 0},
		{"aquele filme de 5 anos atrás", nil, 2021, 2021},
		{"Superman deste ano", nil, 2025, 2025},
		{"a movie from two years ago", nil, 2024, 2024},
		{"filme dos anos 90 com Keanu", nil, 1999, 1999},
	} {
		if got := statedYear(tc.message, tc.previous, tc.year); got != tc.want {
			t.Errorf("statedYear(%q, %d) = %d, want %d", tc.message, tc.year, got, tc.want)
		}
	}
}

func TestInterpretDropsAYearNobodyAskedFor(t *testing.T) {
	reply := `{"action":"search","title":"Stranger Things","year":2016,"kind":"tv","season":4,"episode":9}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
	}))
	defer srv.Close()
	c := NewChat(config.ChatAIConfig{BaseURL: srv.URL, Model: "m"}, nil)
	for message, want := range map[string]int{"stranger things t4 ep 9": 0, "stranger things de 2016 t4 ep 9": 2016} {
		got, err := c.Interpret(context.Background(), message, nil)
		if err != nil || got.Year != want || got.Title != "Stranger Things" || got.Episode != 9 {
			t.Errorf("Interpret(%q) = %+v, %v; want year %d", message, got, err, want)
		}
	}
}
