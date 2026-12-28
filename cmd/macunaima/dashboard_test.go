package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openDashboardTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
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
	t.Cleanup(db.Close)
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("criar esquema de teste: %v", err)
	}
	t.Cleanup(func() { db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("configuração inválida do banco de teste")
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	testDB, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("falha ao abrir o banco de teste")
	}
	t.Cleanup(testDB.Close)
	if _, err := testDB.Exec(ctx, dashboardSchema); err != nil {
		t.Fatalf("preparar tabelas: %v", err)
	}
	return testDB
}

func TestDashboardGroupIsolation(t *testing.T) {
	ctx := t.Context()
	testDB := openDashboardTestDB(t)
	const basePath = "/macunaima"
	var auditAttempts atomic.Int32
	var canRestrict bool
	var removedMessage string
	var memberAction string
	var memberForm url.Values
	var warningText, warningKeyboardJSON, warningEdit, callbackAnswer string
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
				if err := r.ParseForm(); err != nil || r.PostForm.Get("chat_id") != "-101" {
					t.Fatalf("remoção inesperada: %v", r.Form)
				}
				removedMessage = r.PostForm.Get("message_id")
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/restrictChatMember"), strings.HasSuffix(r.URL.Path, "/banChatMember"):
				if err := r.ParseForm(); err != nil || r.PostForm.Get("chat_id") != "-101" || r.PostForm.Get("user_id") != "456" {
					t.Fatalf("punição inesperada: %v", r.Form)
				}
				memberAction = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
				memberForm = r.PostForm
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/sendMessage") && r.FormValue("chat_id") == "-101":
				warningText, warningKeyboardJSON = r.PostForm.Get("text"), r.PostForm.Get("reply_markup")
				result = `{"message_id":88}`
			case strings.HasSuffix(r.URL.Path, "/editMessageText"):
				if err := r.ParseForm(); err != nil || r.PostForm.Get("chat_id") != "-101" || r.PostForm.Get("message_id") != "88" ||
					r.PostForm.Has("reply_markup") {
					t.Errorf("edição de aviso inesperada: %v", r.PostForm)
				}
				warningEdit = r.PostForm.Get("text")
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
				if r.FormValue("message_id") != "88" || r.FormValue("reply_markup") != `{"inline_keyboard":[]}` {
					t.Errorf("remoção de botão inesperada: %v", r.PostForm)
				}
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
				callbackAnswer = r.FormValue("text")
				result = "true"
			case strings.HasSuffix(r.URL.Path, "/sendMessage"):
				if err := r.ParseForm(); err != nil || r.Form.Get("chat_id") != "-303" ||
					!strings.Contains(r.Form.Get("text"), "Mensagem removida") ||
					!strings.Contains(r.Form.Get("text"), "Ana Silva @ana_s") || !strings.Contains(r.Form.Get("text"), "Promoção &lt;b&gt;spam") ||
					strings.Contains(r.Form.Get("text"), "Promoção <b>spam</b>") {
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
				switch id {
				case "-101", "@gruporio":
					result = `{"id":-101,"title":"Grupo Rio","type":"supergroup"}`
				case "-202", "@meugrupo":
					result = `{"id":-202,"title":"Grupo Serra","username":"MeuGrupo","type":"supergroup"}`
				case "-303", "@meucanal":
					result = `{"id":-303,"type":"channel"}`
				case "@semadmin":
					result = `{"id":-404,"title":"Grupo sem administrador","type":"supergroup"}`
				default:
					t.Errorf("consulta inesperada a getChat: %q", id)
					return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
				}
			case strings.HasPrefix(id, "@"):
				t.Errorf("getChatMember deve receber o ID numérico, recebeu %q", id)
			case id == "-404" && r.URL.Query().Get("user_id") == "123":
				result = `{"status":"member"}`
			case id == "-303" && r.URL.Query().Get("user_id") == "123":
				result = `{"status":"administrator","can_post_messages":true}`
			case r.URL.Query().Get("user_id") == "456":
				result = `{"status":"member"}`
			case r.URL.Query().Get("user_id") == "1234":
				result = `{"status":"administrator"}`
			case r.URL.Query().Get("user_id") == "789":
				return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
			case id == "-101" && r.URL.Query().Get("user_id") == "123" && canRestrict:
				result = `{"status":"administrator","can_restrict_members":true}`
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

	for _, group := range []struct{ input, id string }{
		{"-101", "-101"}, {"@meugrupo", "meugrupo"}, {"@gruporio", "-101"},
	} {
		response := do("POST", "/groups", url.Values{"chat_id": {group.input}, "csrf": {panel.csrf}}, true)
		if response.Code != 200 || response.Header().Get("HX-Redirect") != basePath+"/groups/"+group.id {
			t.Fatalf("cadastro de %s: %d %s", group.input, response.Code, response.Body)
		}
	}
	if response := do("GET", "/groups/MeuGrupo", nil, false); response.Code != 200 || !strings.Contains(response.Body.String(), `action="/macunaima/groups/meugrupo"`) {
		t.Fatalf("preferências por nome: %d", response.Code)
	}
	if response := do("POST", "/groups/meugrupo", url.Values{"csrf": {panel.csrf}, "group_id": {"-101"}}, true); response.Code != http.StatusConflict {
		t.Fatalf("formulário de outro grupo: %d", response.Code)
	}
	page := do("GET", "/groups/-101", nil, false).Body.String()
	if !strings.Contains(page, `href="/macunaima/groups/-101/logs"`) || !strings.Contains(page, `action="/macunaima/groups/-101/messages"`) || do("GET", "/static/message.js", nil, false).Code != 200 {
		t.Fatal("links ou recursos ausentes no painel do grupo")
	}
	if strings.Count(page, `aria-label="Formatação Markdown"`) != 3 || strings.Count(page, `data-emoji`) < 5 || do("GET", "/static/emoji.js", nil, false).Code != http.StatusOK {
		t.Fatal("editores Markdown ou seletores de emoji ausentes")
	}
	preview := do("POST", "/groups/-101/preview", url.Values{"csrf": {panel.csrf}, "welcome_text": {"**Olá** 👋 <teste>"}}, false)
	if preview.Code != http.StatusOK || preview.Body.String() != "<b>Olá</b> 👋 &lt;teste&gt;" {
		t.Fatalf("prévia: %d %q", preview.Code, preview.Body.String())
	}
	outgoing := url.Values{"group_id": {"-101"}, "csrf": {panel.csrf}, "message": {"  "}}
	if response := do("POST", "/groups/-101/messages", outgoing, false); response.Code != 422 || warningText != "" {
		t.Fatal("mensagem vazia aceita")
	}
	outgoing.Set("message", "Olá!\r\n<teste> **texto**")
	if response := do("POST", "/groups/meugrupo/messages", outgoing, false); response.Code != 409 || warningText != "" {
		t.Fatal("destino divergente aceito")
	}
	if response := do("POST", "/groups/-101/messages", outgoing, false); response.Code != 303 || warningText != "Olá!\n&lt;teste&gt; <b>texto</b>" {
		t.Fatalf("envio: %d %q", response.Code, warningText)
	}
	warningText = ""
	nativeRegistration := do("POST", "/groups", url.Values{"chat_id": {"@meugrupo"}, "csrf": {panel.csrf}}, false)
	if nativeRegistration.Code != http.StatusSeeOther || nativeRegistration.Header().Get("Location") != basePath+"/groups/meugrupo" {
		t.Fatalf("cadastro sem HTMX: %d %s", nativeRegistration.Code, nativeRegistration.Body)
	}
	for _, group := range []struct{ input, errorText string }{
		{"@meucanal", "de um grupo ou supergrupo"},
		{"@semadmin", "Promova o bot a administrador"},
		{"@nome inválido", "no formato @meugrupo"},
	} {
		response := do("POST", "/groups", url.Values{"chat_id": {group.input}, "csrf": {panel.csrf}}, true)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), group.errorText) {
			t.Fatalf("cadastro inválido de %s: %d %s", group.input, response.Code, response.Body)
		}
	}
	update := url.Values{"spam": {"on"}, "warning_limit": {"5"}}
	if response := do("POST", "/groups/-101", update, true); response.Code != 403 {
		t.Fatalf("gravação sem CSRF: HTTP %d", response.Code)
	}
	update.Set("csrf", panel.csrf)
	update.Set("log_channel_id", "-303")
	update.Set("nudity", "on")
	update.Set("media_debug", "on")
	update.Set("captcha_timeout_minutes", "12")
	update.Set("captcha_choices", "6")
	update.Set("captcha_reentry_minutes", "90")
	for range 2 {
		response := do("POST", "/groups/-101", update, true)
		if body := response.Body.String(); response.Code != 200 ||
			!strings.Contains(body, "Preferências salvas.") ||
			!strings.Contains(body, `name="media_debug" checked`) ||
			!strings.Contains(body, `name="captcha_timeout_minutes" min="1" max="1440" value="12"`) ||
			!strings.Contains(body, `name="captcha_choices" min="2" max="6" value="6"`) ||
			!strings.Contains(body, `name="captcha_reentry_minutes" min="1" max="1440" value="90"`) ||
			strings.Contains(body, "Preferências atualizadas") {
			t.Fatalf("salvar preferências: %d %s", response.Code, body)
		}
	}
	logs := do("GET", "/groups/-101/logs", nil, false)
	if body := logs.Body.String(); logs.Code != 200 ||
		strings.Count(body, "Preferências atualizadas") != 1 || strings.Count(body, "Grupo cadastrado") != 1 {
		t.Fatalf("logs após salvar preferências: %d %s", logs.Code, body)
	}

	for _, suffix := range []string{"", "/logs?cursor=42"} {
		redirect := do("GET", "/groups/-202"+suffix, nil, false)
		if redirect.Code != http.StatusFound || redirect.Header().Get("Location") != basePath+"/groups/meugrupo"+suffix {
			t.Fatalf("redirecionamento por ID: %d %s", redirect.Code, redirect.Header().Get("Location"))
		}
	}
	other := do("GET", "/groups/meugrupo", nil, false)
	if body := other.Body.String(); other.Code != 200 ||
		!strings.Contains(body, `value="3"`) ||
		!strings.Contains(body, `name="captcha_timeout_minutes" min="1" max="1440" value="5"`) ||
		!strings.Contains(body, `name="captcha_choices" min="2" max="6" value="4"`) ||
		!strings.Contains(body, `name="captcha_reentry_minutes" min="1" max="1440" value="1"`) ||
		!strings.Contains(body, `value="" maxlength="20" pattern="-[0-9]+" placeholder="-1003828517680"`) ||
		strings.Contains(body, `name="media_debug" checked`) ||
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

	service := moderator{store: panel.store, bot: panel.bot, client: panel.client, geminiKey: "teste",
		geminiQuota: geminiQuota{requestsPerDay: 100}, bursts: make(map[burstKey]*spamBurst)}
	var message telegramMessage
	if err := json.Unmarshal([]byte(`{"message_id":42,"chat":{"id":-101,"type":"supergroup"},"from":{"id":456,"first_name":"Ana","last_name":"Silva","username":"ana_s"},"text":"Promoção <b>spam</b>\ncredencial teste"}`), &message); err != nil {
		t.Fatal(err)
	}
	service.moderate(ctx, &message)
	if removedMessage != "42" || memberAction != "" {
		t.Fatalf("a ação padrão deve somente apagar a mensagem: %s %s", removedMessage, memberAction)
	}
	message.ID, message.From.ID = 43, 1234
	service.moderate(ctx, &message)
	message.ID, message.From.ID = 44, 789
	service.moderate(ctx, &message)
	group, err := panel.store.settings(ctx, -101)
	if err != nil || !group.NudityEnabled || !group.MediaDebugEnabled || group.LogChannelID != -303 {
		t.Fatalf("configuração após a moderação: %+v %v", group, err)
	}
	events, err := panel.store.events(ctx, -101, 0)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[int64]string{88: "Mensagem enviada pelo painel", 42: "Mensagem removida", 43: "Mensagem isenta", 44: "Falha ao verificar o autor"}
	for _, event := range events {
		expectedChannel := int64(-303)
		if event.Kind == "registered" || event.Kind == "Mensagem enviada pelo painel" {
			expectedChannel = defaultLogChannelID
		}
		if event.ChannelID != expectedChannel || event.Delivered {
			t.Errorf("evento fora da fila do grupo: %+v", event)
		}
		if event.Kind == expected[event.MessageID] {
			delete(expected, event.MessageID)
		}
		if event.Kind == "Mensagem removida" || event.Kind == "Tentativa de remoção" {
			if event.AffectedAuthor != "Ana Silva @ana_s (ID 456)" || event.RemovedContent != "Promoção <b>spam</b>\ncredencial [credencial omitida]" {
				t.Errorf("conteúdo da mensagem removida: %q", event.RemovedContent)
			}
		} else if event.RemovedContent != "" {
			t.Errorf("conteúdo presente em evento sem remoção: %s", event.Kind)
		}
	}
	if len(expected) != 0 {
		t.Errorf("eventos de moderação ausentes: %v", expected)
	}
	groupLogs := do("GET", "/groups/-101/logs", nil, false)
	if body := groupLogs.Body.String(); groupLogs.Code != http.StatusOK ||
		!strings.Contains(body, "Promoção &lt;b&gt;spam&lt;/b&gt;\ncredencial [credencial omitida]") ||
		strings.Contains(body, "Promoção <b>spam</b>") {
		t.Fatalf("conteúdo removido nos logs do grupo: %d %s", groupLogs.Code, body)
	}
	otherLogs := do("GET", "/groups/meugrupo/logs", nil, false)
	if body := otherLogs.Body.String(); otherLogs.Code != http.StatusOK || strings.Contains(body, "Promoção") {
		t.Fatalf("conteúdo em logs de outro grupo: %d %s", otherLogs.Code, body)
	}

	t.Run("debug de mídia publicada por administrador", func(t *testing.T) {
		testAdminMediaDebug(t, service)
	})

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
	stop()
	<-done
	global := do("GET", "/logs", nil, false)
	if body := global.Body.String(); global.Code != 200 ||
		!strings.Contains(body, "Publicado após falha") || !strings.Contains(body, "Promoção &lt;b&gt;spam") || !strings.Contains(body, "Ana Silva @ana_s") ||
		!strings.Contains(body, `href="/macunaima/groups/-101/logs">Grupo Rio`) ||
		!strings.Contains(body, `href="/macunaima/groups/meugrupo/logs">Grupo Serra`) {
		t.Fatalf("logs globais após publicação: %d %s", global.Code, body)
	}

	update.Set("nudity_action", "0")
	update.Set("nudity_minutes", "120")
	update.Set("spam_action", "2")
	update.Set("spam_minutes", "0")
	if response := do("POST", "/groups/-101", update, true); response.Code != 422 || !strings.Contains(response.Body.String(), "Informe uma duração") {
		t.Fatalf("duração inválida: HTTP %d, %s", response.Code, response.Body)
	}
	update.Set("spam_minutes", "15")
	if response := do("POST", "/groups/-101", update, true); response.Code != 422 || !strings.Contains(response.Body.String(), "permissão de banir") {
		t.Fatalf("punição sem permissão de banir: HTTP %d, %s", response.Code, response.Body)
	}
	canRestrict = true
	update.Del("media_debug")
	update.Set("warning_limit", "1")
	for i, rule := range []struct {
		action punishmentAction
		method string
		timed  bool
		event  string
	}{
		{muteMember, "restrictChatMember", true, "Autor silenciado"},
		{banMember, "banChatMember", true, "Autor banido"},
		{banMemberPermanently, "banChatMember", false, "Autor banido"},
		{publishDetection, "", false, "Spam detectado"},
	} {
		update.Set("spam_action", strconv.Itoa(int(rule.action)))
		response := do("POST", "/groups/-101", update, true)
		if response.Code != 200 || !strings.Contains(response.Body.String(), "Preferências salvas.") {
			t.Fatalf("salvar punição %d: HTTP %d, %s", rule.action, response.Code, response.Body)
		}
		group, err := panel.store.settings(ctx, -101)
		if err != nil || group.MediaDebugEnabled || group.SpamPunishment != (punishment{Action: rule.action, Minutes: 15}) ||
			group.NudityPunishment != (punishment{Action: publishDetection, Minutes: 120}) {
			t.Fatalf("punições salvas: %+v, %v", group, err)
		}
		message.ID, message.From.ID = int64(50+i), 456
		removedMessage, memberAction, memberForm = "", "", nil
		now := time.Now()
		service.moderate(ctx, &message)
		if memberAction != rule.method || removedMessage != "" && rule.action == publishDetection ||
			rule.action != publishDetection && removedMessage != strconv.FormatInt(message.ID, 10) {
			t.Fatalf("punição %d: chamada para %q, mensagem removida %q", rule.action, memberAction, removedMessage)
		}
		if rule.timed {
			until, err := strconv.ParseInt(memberForm.Get("until_date"), 10, 64)
			if err != nil || until < now.Add(15*time.Minute).Unix() || until > time.Now().Add(15*time.Minute).Unix() {
				t.Fatalf("prazo da punição: %v", memberForm)
			}
		} else if memberForm.Has("until_date") {
			t.Fatalf("punição sem prazo incluiu até quando: %v", memberForm)
		}
		if rule.action == muteMember && (!strings.Contains(memberForm.Get("permissions"), `"can_send_messages":false`) ||
			memberForm.Get("use_independent_chat_permissions") != "true") {
			t.Fatalf("permissões de silêncio: %v", memberForm)
		}
		var audited bool
		err = testDB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM macunaima_group_events
			WHERE group_id = -101 AND message_id = $1 AND kind = $2 AND channel_id = -303)`, message.ID, rule.event).Scan(&audited)
		if err != nil || !audited {
			t.Fatalf("punição %d sem auditoria: %v", rule.action, err)
		}
	}
	update.Set("warning_limit", "2")
	update.Set("spam_action", strconv.Itoa(int(muteMember)))
	if response := do("POST", "/groups/-101", update, true); response.Code != 200 {
		t.Fatalf("salvar limite de avisos: HTTP %d, %s", response.Code, response.Body)
	}
	for i, step := range []struct {
		action, warning string
	}{
		{"", "Aviso 1 de 2"}, {"restrictChatMember", ""}, {"", "Aviso 1 de 2"},
	} {
		message.ID, message.From.ID, message.From.FirstName = int64(60+i), 456, "Ana <b>"
		removedMessage, memberAction, warningText = "", "", ""
		service.moderate(ctx, &message)
		if removedMessage != strconv.FormatInt(message.ID, 10) || memberAction != step.action ||
			!strings.Contains(warningText, step.warning) || step.warning == "" && warningText != "" {
			t.Fatalf("aviso %d: remoção %q, punição %q, aviso %q", i, removedMessage, memberAction, warningText)
		}
		if step.warning != "" && (!strings.Contains(warningText, `<a href="tg://user?id=456">Ana &lt;b&gt;</a>`) ||
			!strings.Contains(warningText, "silêncio por 15 minutos")) {
			t.Fatalf("texto do aviso: %q", warningText)
		}
	}
	activeWarning := func() (id int64, count int) {
		t.Helper()
		err := testDB.QueryRow(ctx, `SELECT COALESCE(max(id), 0), count(*) FROM macunaima_member_warnings
			WHERE group_id = -101 AND user_id = 456`).Scan(&id, &count)
		if err != nil {
			t.Fatal(err)
		}
		return id, count
	}
	warningID, count := activeWarning()
	if count != 1 || warningKeyboardJSON != fmt.Sprintf(`{"inline_keyboard":[[{"callback_data":"warn:%d","text":"Remover aviso"}]]}`, warningID) {
		t.Fatalf("contagem após a punição: %d, botão %s", count, warningKeyboardJSON)
	}
	press := func(userID int64) {
		t.Helper()
		callbackAnswer, warningEdit = "", ""
		service.handleUpdate(ctx, telegramUpdate{CallbackQuery: &telegramCallback{
			ID: "cb", From: telegramUser{ID: userID, FirstName: "Bia"}, Data: fmt.Sprintf("warn:%d", warningID),
			Message: &telegramMessage{ID: 88, Chat: telegramChat{ID: -101, Type: "supergroup"}},
		}})
	}
	press(456)
	if _, count := activeWarning(); count != 1 || !strings.Contains(callbackAnswer, "Somente administradores") {
		t.Fatalf("membro removeu aviso: %d, %q", count, callbackAnswer)
	}
	press(1234)
	if _, count := activeWarning(); count != 0 || callbackAnswer != "Aviso removido." ||
		!strings.Contains(warningEdit, "foi removido por") || !strings.Contains(warningEdit, "Avisos atuais: 0 de 2") {
		t.Fatalf("remoção pelo botão: %d, %q, %q", count, callbackAnswer, warningEdit)
	}
	press(1234)
	if !strings.Contains(callbackAnswer, "já foi removido") {
		t.Fatalf("segunda remoção: %q", callbackAnswer)
	}

	message.ID = 70
	service.moderate(ctx, &message)
	warningID, count = activeWarning()
	if body := do("GET", "/warnings", nil, false).Body.String(); count != 1 ||
		!strings.Contains(body, "Ana &lt;b&gt;") || !strings.Contains(body, "1 de 2 avisos") ||
		!strings.Contains(body, fmt.Sprintf(`/macunaima/warnings/%d/remove`, warningID)) {
		t.Fatalf("página de avisos: %d %s", count, body)
	}
	if response := do("POST", fmt.Sprintf("/warnings/%d/remove", warningID), url.Values{"csrf": {panel.csrf}}, false); response.Code != http.StatusSeeOther {
		t.Fatalf("remoção pelo painel: HTTP %d", response.Code)
	}
	if _, count := activeWarning(); count != 0 || !strings.Contains(warningEdit, "removido pelo painel") {
		t.Fatalf("remoção pelo painel: %d, %q", count, warningEdit)
	}
	if body := do("GET", "/warnings", nil, false).Body.String(); !strings.Contains(body, "Nenhum aviso ativo.") {
		t.Fatalf("página de avisos vazia: %s", body)
	}
	var audited int
	if err := testDB.QueryRow(ctx, `SELECT count(*) FROM macunaima_group_events
		WHERE group_id = -101 AND kind = 'Aviso removido'`).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("auditoria das remoções: %d, %v", audited, err)
	}

	update.Set("spam_action", strconv.Itoa(int(banMemberPermanently)))
	if response := do("POST", "/groups/-101", update, true); response.Code != 200 {
		t.Fatalf("salvar banimento permanente: HTTP %d, %s", response.Code, response.Body)
	}
	message.ID, memberAction, warningText = 71, "", ""
	service.moderate(ctx, &message)
	if _, count := activeWarning(); memberAction != "banChatMember" || warningText != "" || count != 0 {
		t.Fatalf("banimento permanente passou pelos avisos: %q, %q, %d", memberAction, warningText, count)
	}
	message.From.FirstName = ""
	otherGroup, err := panel.store.settings(ctx, -202)
	defaultPunishment := punishment{Action: deleteMessage, Minutes: 60}
	if err != nil || otherGroup.SpamPunishment != defaultPunishment || otherGroup.NudityPunishment != defaultPunishment {
		t.Fatalf("configuração de punições vazou para outro grupo: %+v, %v", otherGroup, err)
	}

	t.Run("comandos em grupo sem filtros", func(t *testing.T) {
		testGroupCommands(t, moderator{store: panel.store, bot: panel.bot})
	})
	t.Run("orçamento de requisições Gemini", func(t *testing.T) {
		testGeminiQuota(t, service)
	})

	update.Del("log_channel_id")
	response := do("POST", "/groups/-101", update, true)
	if response.Code != http.StatusOK {
		t.Fatalf("voltar ao canal padrão com spam ativo: HTTP %d, %s", response.Code, response.Body)
	}
	group, err = panel.store.settings(ctx, -101)
	if err != nil || !group.SpamEnabled || group.LogChannelID != defaultLogChannelID {
		t.Fatalf("preferências com o canal padrão: %+v, %v", group, err)
	}
	events, err = panel.store.events(ctx, -101, 0)
	if err != nil || len(events) == 0 || events[0].Kind != "settings" || events[0].ChannelID != defaultLogChannelID {
		t.Fatalf("alteração fora da fila do canal padrão: %v, %v", events, err)
	}

	for _, field := range []struct{ name, value, message string }{
		{"captcha_timeout_minutes", "0", "prazo de 1 a 1440 minutos"},
		{"captcha_choices", "inválido", "entre 2 e 6 alternativas"},
		{"captcha_reentry_minutes", "1441", "tempo de espera de 1 a 1440 minutos"},
	} {
		previous := update.Get(field.name)
		update.Set(field.name, field.value)
		response := do("POST", "/groups/-101", update, true)
		update.Set(field.name, previous)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), field.message) {
			t.Fatalf("preferência inválida %s: HTTP %d, %s", field.name, response.Code, response.Body)
		}
	}
	group, err = panel.store.settings(ctx, -101)
	if err != nil || group.Captcha.TimeoutMinutes != 12 || group.Captcha.Choices != 6 || group.Captcha.ReentryMinutes != 90 {
		t.Fatalf("preferências do captcha após edição inválida: %+v, %v", group.Captcha, err)
	}

	update.Set("captcha_choices", "3")
	update.Set("captcha_mode", "custom")
	update.Set("captcha_questions_present", "1")
	update["captcha_question"] = []string{"Qual é a capital do Brasil?", "Quanto é 1 & 1?"}
	update["captcha_correct"] = []string{" Brasília\r\nBrasília (DF)", "2"}
	update["captcha_wrong"] = []string{"Goiânia\nSão Paulo", "1\n3"}
	response = do("POST", "/groups/-101", update, true)
	if body := response.Body.String(); response.Code != http.StatusOK ||
		!strings.Contains(body, `value="custom" selected`) || !strings.Contains(body, "Brasília (DF)") ||
		!strings.Contains(body, "Quanto é 1 &amp; 1?") {
		t.Fatalf("salvar perguntas do captcha: HTTP %d, %s", response.Code, body)
	}

	before := do("GET", "/groups/-101", nil, false)
	if body := before.Body.String(); before.Code != http.StatusOK ||
		!strings.Contains(body, `src="/macunaima/static/captcha.js"`) || !strings.Contains(body, "Qual é a capital do Brasil?") {
		t.Fatalf("reabrir editor do captcha: HTTP %d, %s", before.Code, body)
	}
	if asset := do("GET", "/static/captcha.js", nil, false); asset.Code != http.StatusOK {
		t.Fatalf("JavaScript do editor sob o prefixo: HTTP %d", asset.Code)
	}
	otherGroup, err = panel.store.settings(ctx, -202)
	if err != nil || otherGroup.Captcha.Mode != captchaMath || len(otherGroup.Captcha.Questions) != 0 {
		t.Fatalf("perguntas do captcha vazaram para outro grupo: %+v, %v", otherGroup.Captcha, err)
	}

	update["captcha_wrong"][0] = "brasília\nSão Paulo"
	response = do("POST", "/groups/-101", update, true)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Use alternativas diferentes") {
		t.Fatalf("alternativa duplicada: HTTP %d, %s", response.Code, response.Body)
	}
	update["captcha_wrong"][0] = "Goiânia"
	response = do("POST", "/groups/-101", update, true)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "Informe de 2 a 12") {
		t.Fatalf("alternativas insuficientes: HTTP %d, %s", response.Code, response.Body)
	}
	group, err = panel.store.settings(ctx, -101)
	if err != nil || group.Captcha.Mode != captchaCustom || len(group.Captcha.Questions) != 2 ||
		len(group.Captcha.Questions[0].Correct) != 2 || group.Captcha.Questions[0].Correct[0] != "Brasília" ||
		len(group.Captcha.Questions[0].Wrong) != 2 {
		t.Fatalf("perguntas persistidas após edição inválida: %+v, %v", group.Captcha, err)
	}

	update.Set("captcha_mode", "code")
	update.Set("captcha_question", "Qual é o idioma do grupo?")
	update.Set("captcha_correct", "Português")
	update.Set("captcha_wrong", "Inglês\nFrancês")
	response = do("POST", "/groups/-101", update, false)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("editar e remover perguntas sem HTMX: HTTP %d, %s", response.Code, response.Body)
	}
	group, err = panel.store.settings(ctx, -101)
	if err != nil || group.Captcha.Mode != captchaCode || len(group.Captcha.Questions) != 1 ||
		group.Captcha.Questions[0].Prompt != "Qual é o idioma do grupo?" || group.Captcha.Questions[0].Correct[0] != "Português" {
		t.Fatalf("perguntas após edição e remoção: %+v, %v", group.Captcha, err)
	}
}

func TestDashboardDefaultLogChannelMigration(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `
		ALTER TABLE macunaima_groups ALTER COLUMN log_channel_id DROP NOT NULL;
		INSERT INTO macunaima_groups (id, title, log_channel_id)
		VALUES (-101, 'Grupo sem canal', NULL), (-202, 'Grupo com canal próprio', -303);
		INSERT INTO macunaima_group_events (group_id, kind) VALUES (-101, 'registered');`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, dashboardSchema); err != nil {
		t.Fatal(err)
	}
	store := dashboardStore{db: db}
	for id, want := range map[int64]int64{-101: defaultLogChannelID, -202: -303} {
		group, err := store.settings(ctx, id)
		if err != nil || group.LogChannelID != want {
			t.Fatalf("canal do grupo %d: %d, %v", id, group.LogChannelID, err)
		}
	}
	if events, err := store.events(ctx, -101, 0); err != nil || len(events) != 1 || events[0].ChannelID != 0 {
		t.Fatalf("destino do histórico anterior à migração: %v, %v", events, err)
	}
}

func TestDashboardPublicRoute(t *testing.T) {
	handler := (dashboard{basePath: "/macunaima"}).handler("admin", "senha-teste")
	for path, expected := range map[string]int{
		"/": http.StatusNotFound, "/macunaima": http.StatusPermanentRedirect, "/macunaima/": http.StatusUnauthorized,
		"/macunaima/logs": http.StatusUnauthorized, "/macunaima/groups/-101/logs": http.StatusUnauthorized,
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

func TestDashboardLogPagination(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `
		INSERT INTO macunaima_groups (id, title) VALUES (-101, 'Grupo Rio'), (-202, 'Grupo Serra'), (-303, 'Grupo Vazio');
		INSERT INTO macunaima_group_events (group_id, kind, detail)
		SELECT -101, 'Evento Rio', 'Rio ' || n FROM generate_series(1, 21) AS n ORDER BY n;
		INSERT INTO macunaima_group_events (group_id, kind, detail) VALUES (-202, 'Evento Serra', 'Serra 1');`); err != nil {
		t.Fatal(err)
	}
	handler := (dashboard{store: dashboardStore{db: db}}).handler("admin", "senha-teste")
	get := func(path string, status int) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.SetBasicAuth("admin", "senha-teste")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s: HTTP %d, esperado %d", path, response.Code, status)
		}
		return response.Body.String()
	}

	for _, tc := range []struct {
		path, other string
		cursor      int
	}{
		{"/groups/-101/logs", "Evento Serra", 1},
		{"/logs", "", 2},
	} {
		t.Run(tc.path, func(t *testing.T) {
			next := tc.path + "?cursor=" + strconv.Itoa(tc.cursor)
			first := get(tc.path, http.StatusOK)
			if !strings.Contains(first, `href="`+next+`"`) ||
				strings.Count(first, "<li>") != dashboardLogPageSize ||
				strings.Index(first, "<small>Rio 21</small>") < 0 ||
				strings.Index(first, "<small>Rio 21</small>") > strings.Index(first, "<small>Rio 20</small>") ||
				(tc.other != "" && strings.Contains(first, tc.other)) {
				t.Fatalf("primeira página: %s", first)
			}
			older := get(next, http.StatusOK)
			if strings.Count(older, "<li>") != tc.cursor ||
				!strings.Contains(older, "<small>Rio 1</small>") ||
				strings.Contains(older, "Eventos anteriores") ||
				!strings.Contains(older, "Mais recentes") {
				t.Fatalf("página de eventos anteriores: %s", older)
			}
		})
	}
	if body := get("/groups/-303/logs", http.StatusOK); !strings.Contains(body, "Nenhum evento registrado.") {
		t.Fatalf("grupo sem eventos: %s", body)
	}
	get("/groups/-404/logs", http.StatusNotFound)
	get("/groups/invalido/logs", http.StatusNotFound)
	get("/logs?cursor=-1", http.StatusBadRequest)
}

func TestPunishmentPriority(t *testing.T) {
	weakToStrong := []punishment{
		{Action: publishDetection, Minutes: 60},
		{Action: deleteMessage, Minutes: 60},
		{Action: muteMember, Minutes: 15},
		{Action: muteMember, Minutes: 60},
		{Action: banMember, Minutes: 15},
		{Action: banMember, Minutes: 60},
		{Action: banMemberPermanently, Minutes: 1},
	}
	for i := 1; i < len(weakToStrong); i++ {
		stronger, weaker := weakToStrong[i], weakToStrong[i-1]
		if !stronger.strongerThan(weaker) || weaker.strongerThan(stronger) {
			t.Errorf("prioridade incorreta entre %+v e %+v", stronger, weaker)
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
