package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDashboardGroupIsolation(t *testing.T) {
	dsn := os.Getenv("MACUNAIMA_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("defina MACUNAIMA_TEST_DATABASE_URL para testar com PostgreSQL")
	}

	ctx := t.Context()
	schema := pgx.Identifier{"panel_test_" + strings.ToLower(rand.Text())}.Sanitize()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("configuração inválida do banco de teste")
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("criar esquema de teste: %v", err)
	}
	defer db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("configuração inválida do banco de teste")
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	testDB, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("falha ao abrir o banco de teste")
	}
	defer testDB.Close()
	if _, err := testDB.Exec(ctx, dashboardSchema); err != nil {
		t.Fatalf("preparar tabelas: %v", err)
	}

	const basePath = "/macunaima"
	var auditAttempts atomic.Int32
	panel := dashboard{
		store: dashboardStore{db: testDB}, bot: telegramBot{ID: 123, Username: "MacunaimaBot"},
		csrf: "teste-csrf", basePath: basePath, spamReady: true,
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			result := `{"status":"administrator"}`
			id := r.URL.Query().Get("chat_id")
			switch {
			case r.URL.Host == "generativelanguage.googleapis.com":
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || r.Header.Get("x-goog-api-key") != "teste" {
					t.Fatal("requisição Gemini inválida")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
					`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"spam\": true}"}]}}]}`))}, nil
			case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
				if err := r.ParseForm(); err != nil || r.Form.Get("chat_id") != "-101" || r.Form.Get("message_id") != "42" {
					t.Fatalf("remoção inesperada: %v", r.Form)
				}
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/sendMessage"):
				if err := r.ParseForm(); err != nil || r.Form.Get("chat_id") != "-303" ||
					!strings.Contains(r.Form.Get("text"), "Mensagem removida") {
					t.Errorf("publicação inesperada: %v", r.Form)
				}
				if auditAttempts.Add(1) == 1 {
					return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
				}
				if !strings.Contains(r.Form.Get("text"), "Publicação reenviada após falha") {
					t.Error("a publicação deve informar a falha anterior")
				}
				result = `{"message_id":77}`
			case strings.HasSuffix(r.URL.Path, "/getChat"):
				title := "Grupo Rio"
				if id == "-202" {
					title = "Grupo Serra"
				}
				result = `{"id":` + id + `,"title":"` + title + `","type":"supergroup"}`
				if id == "-303" {
					result = `{"id":-303,"type":"channel"}`
				}
			case id == "-303" && r.URL.Query().Get("user_id") == "123":
				result = `{"status":"administrator","can_post_messages":true}`
			case r.URL.Query().Get("user_id") == "456":
				result = `{"status":"member"}`
			case r.URL.Query().Get("user_id") == "1234":
				result = `{"status":"administrator"}`
			case r.URL.Query().Get("user_id") == "789":
				return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
			case r.URL.Query().Get("user_id") != "123":
				t.Error("consulta inesperada a getChatMember")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`)),
			}, nil
		})},
	}
	handler := panel.handler("admin", "senha-teste")
	do := func(method, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, basePath+path, strings.NewReader(form.Encode()))
		request.SetBasicAuth("admin", "senha-teste")
		if form != nil {
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if htmx {
			request.Header.Set("HX-Request", "true")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}

	for _, id := range []string{"-101", "-202", "-101"} {
		response := do("POST", "/groups", url.Values{"chat_id": {id}, "csrf": {panel.csrf}}, true)
		if response.Code != 200 || response.Header().Get("HX-Redirect") != basePath+"/groups/"+id {
			t.Fatalf("cadastro de %s: %d %s", id, response.Code, response.Body)
		}
	}
	update := url.Values{"spam": {"on"}, "warning_limit": {"5"}}
	if response := do("POST", "/groups/-101", update, true); response.Code != 403 {
		t.Fatalf("gravação sem CSRF: HTTP %d", response.Code)
	}
	update.Set("csrf", panel.csrf)
	if response := do("POST", "/groups/-101", update, true); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("spam ativado sem canal de logs: HTTP %d", response.Code)
	}
	update.Set("log_channel_id", "-303")
	update.Set("nudity", "on")
	for range 2 {
		response := do("POST", "/groups/-101", update, true)
		if body := response.Body.String(); response.Code != 200 ||
			!strings.Contains(body, "Preferências salvas.") ||
			strings.Count(body, "Preferências atualizadas") != 1 ||
			strings.Count(body, "Grupo cadastrado") != 1 {
			t.Fatalf("salvar preferências: %d %s", response.Code, body)
		}
	}

	other := do("GET", "/groups/-202", nil, false)
	if body := other.Body.String(); other.Code != 200 ||
		!strings.Contains(body, `value="3"`) ||
		strings.Contains(body, "Preferências atualizadas") {
		t.Fatalf("preferências ou histórico vazaram entre grupos: %d %s", other.Code, body)
	}
	for _, query := range []string{"rIo", "-101"} {
		response := do("GET", "/?q="+query, nil, true)
		if body := response.Body.String(); response.Code != 200 ||
			!strings.Contains(body, "Grupo Rio") ||
			!strings.Contains(body, `href="/macunaima/groups/-101"`) ||
			strings.Contains(body, "Grupo Serra") ||
			strings.Contains(body, "<html") {
			t.Fatalf("busca parcial %q: %d %s", query, response.Code, body)
		}
	}
	full := do("GET", "/", nil, false)
	if !strings.Contains(full.Body.String(), `src="/macunaima/static/htmx-4.0.2.min.js"`) {
		t.Fatalf("caminho do HTMX sem prefixo: %s", full.Body)
	}
	if asset := do("GET", "/static/panel.css", nil, false); asset.Code != http.StatusOK {
		t.Fatalf("CSS sob o prefixo: HTTP %d", asset.Code)
	}
	native := do("POST", "/groups/-101", update, false)
	if native.Code != http.StatusSeeOther || native.Header().Get("Location") != basePath+"/groups/-101?saved=1" {
		t.Fatalf("redirecionamento sem HTMX: HTTP %d, %q", native.Code, native.Header().Get("Location"))
	}

	service := moderator{store: panel.store, bot: panel.bot, client: panel.client, geminiKey: "teste"}
	var message telegramMessage
	if err := json.Unmarshal([]byte(`{"message_id":42,"chat":{"id":-101,"type":"supergroup"},"from":{"id":456},"text":"Mensagem de teste"}`), &message); err != nil {
		t.Fatal(err)
	}
	service.moderate(ctx, &message)
	message.ID, message.From.ID = 43, 1234
	service.moderate(ctx, &message)
	message.ID, message.From.ID = 44, 789
	service.moderate(ctx, &message)
	group, events, err := panel.store.group(ctx, -101)
	if err != nil || !group.NudityEnabled || group.LogChannelID != -303 {
		t.Fatalf("configuração após a moderação: %+v %v", group, err)
	}
	expected := map[int64]string{42: "Mensagem removida", 43: "Mensagem isenta", 44: "Falha ao verificar o autor"}
	for _, event := range events {
		if event.ChannelID != -303 || event.Delivered {
			t.Errorf("evento fora da fila do grupo: %+v", event)
		}
		if event.Kind == expected[event.MessageID] {
			delete(expected, event.MessageID)
		}
	}
	if len(expected) != 0 {
		t.Errorf("eventos de moderação ausentes: %v", expected)
	}

	if _, err := testDB.Exec(ctx, `UPDATE macunaima_group_events
		SET next_attempt_at = now() + interval '1 hour' WHERE kind <> 'Mensagem removida'`); err != nil {
		t.Fatal(err)
	}
	delivery, stop := context.WithTimeout(ctx, 5*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.deliverAudit(delivery)
	}()
	defer func() {
		stop()
		<-done
	}()
	waitDelivery := func(expectDelivered bool) {
		t.Helper()
		for delivery.Err() == nil {
			var delivered bool
			var failure string
			err := testDB.QueryRow(delivery, `SELECT delivered_at IS NOT NULL, delivery_error
				FROM macunaima_group_events WHERE kind = 'Mensagem removida'`).Scan(&delivered, &failure)
			if err == nil && failure != "" && delivered == expectDelivered {
				return
			}
			pause(delivery, 20*time.Millisecond)
		}
		t.Fatalf("estado de entrega não confirmado, publicado=%v", expectDelivered)
	}
	waitDelivery(false)
	if _, err := testDB.Exec(ctx, `UPDATE macunaima_group_events
		SET next_attempt_at = now() WHERE kind = 'Mensagem removida'`); err != nil {
		t.Fatal(err)
	}
	waitDelivery(true)
}

func TestDashboardPublicRoute(t *testing.T) {
	handler := (dashboard{basePath: "/macunaima"}).handler("admin", "senha-teste")
	for path, expected := range map[string]int{
		"/": http.StatusNotFound, "/macunaima": http.StatusPermanentRedirect, "/macunaima/": http.StatusUnauthorized,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != expected {
			t.Errorf("%s: HTTP %d, esperado %d", path, response.Code, expected)
		}
		if expected == http.StatusUnauthorized && !strings.HasPrefix(response.Header().Get("WWW-Authenticate"), `Basic realm="Macunaima"`) {
			t.Error("a rota pública deve identificar a autenticação do painel")
		}
	}
}

func TestSpamInputUsesTelegramLinkPreferences(t *testing.T) {
	message := telegramMessage{
		Caption: "🌱 Veja https://example.org e saiba mais",
		CaptionEntities: []telegramEntity{
			{Type: "url", Offset: 8, Length: 19},
			{Type: "text_link", URL: "https://hidden.example/path"},
		},
	}
	redacted, hasLink := message.spamInput(false)
	if !hasLink || strings.Contains(redacted, "example") || !strings.Contains(redacted, "e saiba mais") {
		t.Fatalf("legenda com links desativados: %q", redacted)
	}
	included, hasLink := message.spamInput(true)
	if !hasLink || !strings.Contains(included, "https://example.org") || !strings.Contains(included, "https://hidden.example/path") {
		t.Fatalf("legenda com links ativados: %q", included)
	}
}
