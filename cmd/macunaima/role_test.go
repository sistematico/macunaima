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
	meta["groundingSupports"] = []any{map[string]any{"segment": map[string]int{"endIndex": len(lines[0])}, "groundingChunkIndices": []int{0}}}
	if got := read(); strings.Count(got, "Fonte") != 1 {
		t.Fatal(got)
	}
	delete(meta, "groundingSupports")
	data, _ := json.Marshal(map[string]any{"candidates": []any{candidate}})
	if _, ok := readRole(strings.NewReader(string(data)), c, day); ok {
		t.Fatal("resposta sem fontes aceita")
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
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups(id,title,log_channel_id,spam_enabled) VALUES(-1,'Grupo',-901,true),(-2,'Outro',-902,false)`); err != nil {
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
			if strings.Contains(r.FormValue("text"), noRole) {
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
	if !result.retryAt.IsZero() || strings.Count(result.text, "google.com/search") != 2 {
		t.Fatalf("pausa HTTP 429: %+v", result)
	}
	var rolePaused, spamAvailable bool
	if err := db.QueryRow(ctx, `SELECT role_after>now()+interval '599 seconds',next_request_at<=now()+interval '1 second' FROM macunaima_gemini_quota`).Scan(&rolePaused, &spamAvailable); err != nil || !rolePaused || !spamAvailable {
		t.Fatal("pausa não isolada", err)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at='-infinity'`); err != nil {
		t.Fatal(err)
	}
	if err := m.reserveRequest(ctx, geminiRequest{groupID: -1, spamOnly: true}); err != nil {
		t.Fatal("spam bloqueado", err)
	}
	if m.todayRole(ctx, msg, nil, now).text == "" || calls != 1 {
		t.Fatal("pausa da agenda ignorada")
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET role_after=now()+interval '500 ms',next_request_at='-infinity'`); err != nil {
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
		if !strings.Contains(reply, noRole) {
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
		if e.Kind == "Agenda /role indisponível" {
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
			if !strings.Contains(card, "HTTP 429") || !strings.Contains(card, "Campo Grande/MS") {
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
	delay, err := m.roleWait(t.Context())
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

func TestRoleTicketmaster(t *testing.T) {
	m := moderator{ticketmasterKey: "test", geminiKey: "unused"}
	now := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	msg := telegramMessage{Chat: telegramChat{ID: -1}}
	calls := 0
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		result := `{"ok":true,"result":{"username":"campo_grande_ms"}}`
		if !strings.HasSuffix(r.URL.Path, "/getChat") {
			calls++
			q := r.URL.Query()
			if r.URL.Host != "app.ticketmaster.com" || q.Get("countryCode") != "BR" || q.Get("city") != "Campo Grande" || q.Get("apikey") != "test" {
				t.Fatal("consulta incorreta")
			}
			if calls > 1 {
				return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
			}
			event := `{"name":"Show A & B","url":"https://example.org/show","dates":{"start":{"localDate":"2027-01-01","localTime":"20:30:00"},"status":{"code":"onsale"}},"_embedded":{"venues":[{"name":"Arena","city":{"name":"Campo Grande"},"country":{"countryCode":"BR"},"state":{"stateCode":"MS"}}]}}`
			invalid := strings.ReplaceAll(event, "/show", "/outro")
			result = `{"page":{"totalElements":4},"_embedded":{"events":[` + strings.Join([]string{strings.ReplaceAll(invalid, "MS", "RN"), strings.ReplaceAll(invalid, "onsale", "cancelled"), strings.ReplaceAll(invalid, "2027-01-01", "2027-01-02"), event}, ",") + `]}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	result := m.todayRole(t.Context(), msg, nil, now)
	if !strings.Contains(result.text, "Amanhã · 01/01/2027") || !strings.Contains(result.text, "Show A &amp; B</b> · 20:30") || strings.Count(result.text, "Fonte") != 1 || calls != 1 {
		t.Fatal(result)
	}
	result = m.todayRole(t.Context(), msg, nil, now)
	if calls != 2 || !strings.Contains(result.text, "google.com/search") || !result.expires.After(now) {
		t.Fatal(result)
	}
}
