package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGroupCity(t *testing.T) {
	for _, tc := range []struct{ username, title, description, want string }{
		{"@campo_grande_ms", "Rolê", "Viagem a Recife", "Campo Grande/MS"},
		{"", "Amigos de Campo Grande", "Mato Grosso do Sul", "Campo Grande/MS"},
		{"", "Grupo local", "Feiras em Sao Jose dos Campos - SP", "São José dos Campos/SP"},
		{"", "Campo Grande", "", ""},
		{"", "Campo Grande/RN", "", "Campo Grande/RN"},
		{"", "Recife e Salvador", "", ""},
		{"", "Amigos", "", ""},
	} {
		c, ok := groupCity(tc.username, tc.title, tc.description)
		got := ""
		if ok {
			got = c.name + "/" + c.uf
		}
		if got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}

func TestRoleAgenda(t *testing.T) {
	c, _ := groupCity("campo_grande_ms", "", "")
	day := c.date(time.Date(2026, 12, 28, 3, 30, 0, 0, time.UTC))
	if day != "2026-12-27" {
		t.Fatal(day)
	}
	lines := []string{
		day + " | Campo Grande/MS | Teatro A & B | Palco | 20h",
		day + " | Terenos/MS | Cinema Filme | Sala 1 | 19h",
		day + " | Dourados/MS | Cinema distante | Sala | 14h",
		day + " | Terenos/MS | Feira vizinha | Praça | 10h",
		"2026-12-28 | Campo Grande/MS | Show amanhã | Praça | 18h",
		day + " | Campo Grande/MS | Sem fonte | Praça | 21h",
	}
	var supports []any
	for _, line := range lines[:5] {
		supports = append(supports, map[string]any{"segment": map[string]string{"text": line}, "groundingChunkIndices": []int{-1, 9, 0}})
	}
	meta := map[string]any{"webSearchQueries": []string{"agenda"}, "groundingChunks": []any{map[string]any{"web": map[string]string{"uri": "https://example.org/agenda"}}}, "groundingSupports": supports}
	candidate := map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]string{"text": strings.Join(lines, "\n")}}}, "groundingMetadata": meta}
	read := func() string {
		data, _ := json.Marshal(map[string]any{"candidates": []any{candidate}})
		got, ok := readRole(strings.NewReader(string(data)), c, day)
		if !ok {
			t.Fatal("resposta inválida")
		}
		return got
	}
	got := read()
	if strings.Count(got, "Fonte") != 2 || !strings.Contains(got, "Teatro A &amp; B") || !strings.Contains(got, "Cinema Filme") {
		t.Fatal(got)
	}
	delete(meta, "groundingSupports")
	if got := read(); got != noRole {
		t.Fatal(got)
	}
}

func TestRoleByGroup(t *testing.T) {
	m := moderator{roles: make(chan telegramMessage, 2), geminiKey: "test", bot: telegramBot{Username: "macunaima"}}
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		result := `{"status":"member"}`
		if strings.HasSuffix(r.URL.Path, "/getChat") {
			result = `{"title":"Grupo","username":"campo_grande_ms"}`
			if r.URL.Query().Get("chat_id") == "-3" {
				result = `{"title":"Grupo sem cidade"}`
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	now := time.Now()
	c, _ := groupCity("campo_grande_ms", "", "")
	cache := map[int64]roleResult{
		-1: {c, c.date(now), "agenda A", now.Add(time.Minute)},
		-2: {c, c.date(now), "agenda B", now.Add(time.Minute)},
	}
	for id, want := range map[int64]string{-1: "agenda A", -2: "agenda B", -3: noRole} {
		msg := &telegramMessage{ID: 5, Chat: telegramChat{ID: id}, From: &telegramUser{ID: 8}, Text: "/role@macunaima"}
		if !m.handleCommand(t.Context(), dashboardGroup{ID: id}, msg, time.Now()) {
			t.Fatal("comando ignorado")
		}
		job := <-m.roles
		if job.Chat.ID != id {
			t.Fatal(job)
		}
		result := m.todayRole(t.Context(), job.Chat, cache, now)
		if !strings.HasPrefix(result.text, want) {
			t.Fatal(result)
		}
	}
}
