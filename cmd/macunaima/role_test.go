package main

import (
	"context"
	"errors"
	"fmt"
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

func roleArticlePage(published, body string) string {
	return `<html><script type="application/ld+json">{"datePublished":"` + published + `T07:25:00-04:00"}</script><h1>Agenda</h1><p>` + body + strings.Repeat(" texto", 60) + `</p></html>`
}

func symplaTestCard(id, name, date, place string) string {
	return `<article class="event-card"><h3><a href="https://www.sympla.com.br/evento/x/` + id + `" class="a">` + name + `</a></h3><p><span>` + date + `</span></p><p>` + place + `</p><p>A partir de</p><p>R$ 45,00</p></article>`
}

func TestSympla(t *testing.T) {
	c, _ := groupCity("campo_grande_ms", "", "")
	today := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ line, day, until, hour string }{
		{"Seg, 28 dez · 18h", "2026-12-28", "", "18h"},
		{"Sáb, 2 jan 2027 · 18h30", "2027-01-02", "", "18h30"},
		{"31 dez 2026 a 1 jan 2027", "2026-12-31", "", ""},
		{"25 a 30 dez", "2026-12-28", "30/12", ""},
		{"23 dez 2026 a 31 jan 2027", "2026-12-28", "31/01", ""},
		{"27 a 28 dez", "", "", ""},
		{"10 mar 2025 a 5 abr 2027", "", "", ""},
		{"Seg, 4 jan 2027 · 18h", "", "", ""},
		{"30 fev", "", "", ""},
		{"R$ 45,00", "", "", ""},
	} {
		day, until, hour := symplaDates(tc.line, today)
		if day != tc.day || until != tc.until || hour != tc.hour {
			t.Errorf("%q: %q %q %q", tc.line, day, until, hour)
		}
	}
	page := symplaTestCard("1", "Show A &amp; B", "Ter, 29 dez · 19h", "Campo Grande · MS") +
		symplaTestCard("2", "Show distante", "Ter, 29 dez · 19h", "Dourados · MS") +
		symplaTestCard("3", "Homônima", "Ter, 29 dez · 19h", "Campo Grande · RN") +
		symplaTestCard("4", "Curso de vendas", "Ter, 29 dez · 19h", "Campo Grande · MS") +
		strings.ReplaceAll(symplaTestCard("5", "Site falso", "Ter, 29 dez · 19h", "Campo Grande · MS"), "www.sympla.com.br", "sympla.com.br.example.org")
	events := readSympla(page, c, today)
	if len(events) != 1 || events[0].Name != "Show A & B" || events[0].Price != "a partir de R$ 45,00" {
		t.Fatalf("%+v", events)
	}
	text := formatRole(c, today, events)
	if !strings.Contains(text, "Amanhã · 29/12/2026") || !strings.Contains(text, "Show A &amp; B</b> · 19h") {
		t.Fatal(text)
	}
}

func TestPortalEvents(t *testing.T) {
	today := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	listing := "https://example.org/lazer"
	links := articleLinks(`<a href="/lazer/show-1">Show de rock acontece no sábado</a><a href="/lazer/agenda">Veja onde curtir o Réveillon</a>
<a href="/lazer/namoro">Cantor assume namoro com modelo</a><a href="https://example.net/lazer/agenda">Agenda completa da semana</a><a href="/politica/agenda">Agenda do prefeito na semana</a>`, listing)
	if strings.Join(links, " ") != "https://example.org/lazer/agenda https://example.org/lazer/show-1" {
		t.Fatal(links)
	}
	if _, ok := readArticle(roleArticlePage("2026-12-10", "antiga"), links[0], today); ok {
		t.Fatal("matéria antiga aceita")
	}
	article, ok := readArticle(roleArticlePage("2026-12-28", "<a\nhref=\"https://example.org/x\">link</a> <strong>Boate Non</strong> a partir das 23h, R$ 20, Rua Pimenta Bueno, 127"), links[0], today)
	if !ok || strings.Contains(article.Text, "href") {
		t.Fatal("matéria recusada ou com marcação")
	}
	row := func(day, name, place, hour string) string {
		return `{"fonte":0,"data":"` + day + `","nome":"` + name + `","local":"` + place + `","horario":"` + hour + `","preco":"R$ 20"}`
	}
	events, err := readPortalEvents("["+strings.Join([]string{
		row("2026-12-31", "Boate Non", "Rua Pimenta Bueno, 127", "21h"),
		row("2026-12-31", "Festa inventada", "Rua Pimenta Bueno, 127", "23h"),
		row("2026-12-31", "Boate Non", "Local inventado", "23h"),
		row("2027-01-04", "Boate Non", "Rua Pimenta Bueno, 127", "23h"),
		strings.Replace(row("2026-12-31", "Boate Non", "Rua Pimenta Bueno, 127", "23h"), `"fonte":0`, `"fonte":7`, 1),
	}, ",")+"]", []roleArticle{article}, today)
	if err != nil || len(events) != 1 || events[0].Hour != "" || events[0].Price != "R$ 20" || events[0].URL != links[0] {
		t.Fatalf("%+v %v", events, err)
	}
	if strings.Contains(string(rolePayload(city{name: "Campo Grande", uf: "MS"}, today, []roleArticle{article})), "google_search") {
		t.Fatal("a Pesquisa Google não faz parte do plano gratuito")
	}
}

func TestSelectRole(t *testing.T) {
	today := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	events := []roleEvent{
		{Day: "2026-12-31", Name: "Réveillon Aquarium", Place: "Shopping", URL: "a"},
		{Day: "2026-12-31", Name: "RÉVEILLON AQUARIUM | LOVE", URL: "b"},
		{Day: "2026-12-28", Name: "Museu", Until: "31/01", URL: "c"},
	}
	for i := range 12 {
		events = append(events, roleEvent{Day: "2026-12-28", Name: fmt.Sprintf("Show %d", i), URL: fmt.Sprint(i)})
	}
	got := selectRole(events, today)
	if len(got) != roleItems || got[0].Name != "Show 0" || got[7].Place != "Shopping" {
		t.Fatalf("%+v", got)
	}
}

func TestRoleSources(t *testing.T) {
	sources, err := readRoleSources("sao paulo/sp=https://example.org/a, https://example.org/b; Campo Grande/MS=https://example.org/c")
	if err != nil || len(sources["São Paulo/SP"]) != 2 || len(sources["Campo Grande/MS"]) < 2 {
		t.Fatal(sources, err)
	}
	for _, raw := range []string{"Cidade Nenhuma/SP=https://example.org", "Campo Grande/MS=http://example.org", "Campo Grande/MS"} {
		if _, err := readRoleSources(raw); err == nil {
			t.Errorf("%q aceito", raw)
		}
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
		result := m.todayRole(t.Context(), job, cache, now, false)
		if !strings.HasPrefix(result.text, want) {
			t.Fatal(result)
		}
	}
}

func TestRoleWaitsForQuota(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := moderator{roles: make(chan telegramMessage, 4), store: dashboardStore{db: db}, geminiKey: "test", geminiQuota: geminiQuota{requestInterval: time.Second, requestsPerDay: 20},
		roleSources: map[string][]string{"Campo Grande/MS": {"https://example.org/lazer"}}}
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
			result = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"[]"}]}}]}`
		case r.URL.Host == "www.sympla.com.br":
			result = "<html></html>"
		case r.URL.Path == "/lazer":
			result = `<a href="/lazer/agenda">Veja a agenda do fim de semana</a>`
		case r.URL.Path == "/lazer/agenda":
			result = roleArticlePage(time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly), "sem eventos")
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
	result := m.todayRole(ctx, msg, nil, now, false)
	if !result.retryAt.IsZero() || strings.Count(result.text, "google.com/search") != 2 {
		t.Fatalf("pausa HTTP 429: %+v", result)
	}
	var rolePaused, allPaused bool
	if err := db.QueryRow(ctx, `SELECT role_after>now()+interval '59 minutes',next_request_at>now()+interval '599 seconds' FROM macunaima_gemini_quota`).Scan(&rolePaused, &allPaused); err != nil || !rolePaused || !allPaused {
		t.Fatal("pausa incompleta", err)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at='-infinity'`); err != nil {
		t.Fatal(err)
	}
	if err := m.reserveRequest(ctx, geminiRequest{groupID: -1, spamOnly: true}); err != nil {
		t.Fatal("spam bloqueado", err)
	}
	if m.todayRole(ctx, msg, nil, now, false).text == "" || calls != 1 {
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
		if e.Kind == "Falha na leitura dos portais" {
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
	// O resultado salvo atende a cidade sem outra chamada, inclusive após reiniciar.
	if m.todayRole(t.Context(), msg, nil, now, false); calls != 2 {
		t.Fatalf("%d consultas com agenda salva", calls)
	}
	var roles int
	if err := db.QueryRow(t.Context(), `SELECT role_requests FROM macunaima_gemini_quota`).Scan(&roles); err != nil || roles != 2 {
		t.Fatalf("%d reservas da agenda: %v", roles, err)
	}
	if _, err := db.Exec(t.Context(), `UPDATE macunaima_gemini_quota SET role_after='-infinity',next_request_at='-infinity'`); err != nil {
		t.Fatal(err)
	}
	if err := m.reserveRequest(t.Context(), geminiRequest{groupID: -1, agenda: true}); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatal("teto diário da agenda ignorado", err)
	}
	if err := m.reserveRequest(t.Context(), geminiRequest{groupID: -1, spamOnly: true}); err != nil {
		t.Fatal("teto da agenda bloqueou a moderação", err)
	}
	if _, err := db.Exec(t.Context(), `UPDATE macunaima_gemini_quota SET requests=20,next_request_at='-infinity'`); err != nil {
		t.Fatal(err)
	}
	delay, err := m.roleWait(t.Context())
	if err != nil || delay <= 0 || delay > 25*time.Hour {
		t.Fatalf("espera diária %s: %v", delay, err)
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
	result := m.todayRole(t.Context(), msg, nil, now, false)
	if !strings.Contains(result.text, "Amanhã · 01/01/2027") || !strings.Contains(result.text, "Show A &amp; B</b> · 20:30") || strings.Count(result.text, "Fonte") != 1 || calls != 1 {
		t.Fatal(result)
	}
	result = m.todayRole(t.Context(), msg, nil, now, false)
	if calls != 2 || !strings.Contains(result.text, "google.com/search") || !result.expires.After(now) {
		t.Fatal(result)
	}
}
