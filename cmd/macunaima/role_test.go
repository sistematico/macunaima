package main

import (
	"context"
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
		"2026-12-29 | Campo Grande/MS | Fora do prazo | Praça | 18h",
		day + " | Campo Grande/MS | Sem fonte | Praça | 21h",
	}
	var supports []any
	for _, line := range lines[:6] {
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
	if strings.Count(got, "Fonte") != 3 || !strings.Contains(got, "Amanhã · 28/12/2026") || !strings.Contains(got, "Show amanhã") || !strings.Contains(got, "Teatro A &amp; B") || !strings.Contains(got, "Cinema Filme") {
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
		-1: {place: c, day: c.date(now), text: "agenda A", expires: now.Add(time.Minute)},
		-2: {place: c, day: c.date(now), text: "agenda B", expires: now.Add(time.Minute)},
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
		result := m.todayRole(t.Context(), job, cache, now)
		if !strings.HasPrefix(result.text, want) {
			t.Fatal(result)
		}
	}
}

func TestRoleWaitsForQuota(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := moderator{roles: make(chan telegramMessage, 4), store: dashboardStore{db: db}, geminiKey: "test", geminiQuota: geminiQuota{requestInterval: time.Second, requestsPerDay: 10}}
	msg := telegramMessage{ID: 17, Chat: telegramChat{ID: -1}}
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups(id,title,log_channel_id) VALUES(-1,'Grupo',-901),(-2,'Outro',-902)`); err != nil {
		t.Fatal(err)
	}
	sent := make(chan string, 2)
	calls := 0
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		result := `{"ok":true,"result":{"username":"campo_grande_ms"}}`
		switch {
		case r.URL.Host == "generativelanguage.googleapis.com":
			calls++
			if calls == 1 {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"600"}}, Body: http.NoBody}, nil
			}
			result = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"NENHUM"}]}}]}`
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			want := "-901"
			if r.FormValue("text") == noRole {
				want = "-1"
			}
			if id := r.FormValue("chat_id"); id != want {
				t.Errorf("envio fora do grupo ou canal: %s", id)
			}
			sent <- r.FormValue("text")
			result = `{"ok":true,"result":{"message_id":99}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	now := time.Now()
	result := m.todayRole(ctx, msg, nil, now)
	if result.retryAt.Sub(now) < 599*time.Second || result.text != "" {
		t.Fatalf("pausa HTTP 429: %+v", result)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at=now()+interval '500 ms'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); m.processRoles(ctx) }()
	defer func() { cancel(); <-done }()
	m.roleCommand(ctx, &msg)
	m.roleCommand(ctx, &msg)
	select {
	case reply := <-sent:
		t.Fatalf("resposta durante a pausa: %s", reply)
	case <-time.After(150 * time.Millisecond):
	}
	select {
	case reply := <-sent:
		if reply != noRole {
			t.Fatal(reply)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("pedido não retomado")
	}
	cancel()
	<-done
	if calls != 2 {
		t.Fatalf("%d consultas", calls)
	}
	events, err := m.store.events(t.Context(), -1, 0)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]bool{"Comando /role recebido": true, "Consulta /role iniciada": true, "Pedido /role agrupado": true, "Consulta /role retomada": true, "Consulta /role concluída": true, "Resposta /role enviada": true, "Aguardando cota para /role": true}
	for _, e := range events {
		if e.GroupID != -1 || e.ChannelID != -901 || e.MessageID != 17 || e.Delivered {
			t.Fatalf("destino ou mensagem incorreta: %+v", e)
		}
		if e.Kind == "Aguardando cota para /role" {
			if !strings.Contains(e.Detail, "HTTP 429") {
				continue
			}
			card := auditCard(e.ID, e.GroupID, e.groupEvent)
			if err := m.sendAudit(t.Context(), e.ID, e.GroupID, e.groupEvent); err != nil {
				t.Fatal(err)
			}
			if published := <-sent; published != card {
				t.Fatal("publicação da espera diverge do registro")
			}
			if !strings.Contains(card, "nova tentativa em") || !strings.Contains(card, "UTC") || !strings.Contains(card, "Campo Grande/MS") {
				t.Fatalf("espera incompleta: %s", card)
			}
		}
		delete(expected, e.Kind)
	}
	if len(expected) > 0 {
		t.Fatalf("eventos ausentes: %v", expected)
	}
	again, err := m.store.events(t.Context(), -1, 0)
	if err != nil || len(again) != len(events) {
		t.Fatal("entrega da auditoria gerou outro evento")
	}
	if other, err := m.store.events(t.Context(), -2, 0); err != nil || len(other) != 0 {
		t.Fatalf("auditoria em outro grupo: %v %v", other, err)
	}
	if _, err := db.Exec(t.Context(), `UPDATE macunaima_gemini_quota SET requests=10,next_request_at='-infinity'`); err != nil {
		t.Fatal(err)
	}
	delay, err := m.geminiWait(t.Context())
	if err != nil || delay <= 0 || delay > 25*time.Hour {
		t.Fatalf("espera diária %s: %v", delay, err)
	}
}

func TestRoleNewYear(t *testing.T) {
	prompt := rolePrompt(city{name: "Curitiba", uf: "PR"}, time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(prompt, "2026-12-31") || !strings.Contains(prompt, "2027-01-01") {
		t.Fatal(prompt)
	}
}
