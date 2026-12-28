package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestGroupRules(t *testing.T) {
	ctx := t.Context()
	store := dashboardStore{db: openDashboardTestDB(t)}
	for _, id := range []int64{-101, -202} {
		if err := store.register(ctx, dashboardGroup{ID: id, Title: "Grupo"}); err != nil {
			t.Fatal(err)
		}
	}
	panel := dashboard{store: store, csrf: "test"}
	handler := panel.handler("admin", "test")
	submit := func(text string, status int) string {
		form := url.Values{"csrf": {"test"}, "warning_limit": {"3"}, "rules": {text}}
		req := httptest.NewRequest("POST", "/groups/-101", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.SetBasicAuth("admin", "test")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("painel HTTP %d, esperado %d", res.Code, status)
		}
		return res.Body.String()
	}
	const original = "1. **Respeite** os demais. 👋\n2. Sem <anúncios> & spam."
	if page := submit(strings.ReplaceAll(original, "\n", "\r\n"), 200); !strings.Contains(page, "&lt;anúncios&gt; &amp; spam.") {
		t.Fatal("regras ausentes ou sem escape")
	}
	submit(strings.Repeat("a", 4097), 422)
	load := func(id int64) dashboardGroup {
		g, err := store.settings(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	var reply string
	var keyboard configKeyboard
	status := "member"
	m := moderator{store: store, bot: telegramBot{Username: "MacunaimaBot"}, configInputs: make(map[int64]configInput)}
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		result := "true"
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			result = `{"status":"` + status + `"}`
		case strings.HasSuffix(r.URL.Path, "/sendMessage"), strings.HasSuffix(r.URL.Path, "/editMessageText"):
			reply = r.FormValue("text")
			if markup := r.FormValue("reply_markup"); strings.Contains(markup, "inline_keyboard") {
				if err := json.Unmarshal([]byte(markup), &keyboard); err != nil {
					t.Fatal(err)
				}
			}
			result = `{"message_id":7}`
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	user := &telegramUser{ID: 42}
	ask := func(id int64) string {
		reply = ""
		msg := &telegramMessage{ID: 33, Chat: telegramChat{ID: id, Type: "group"}, From: user, Text: "/regras@macunaimabot"}
		if !m.handleCommand(ctx, load(id), msg, time.Now()) {
			t.Fatal("comando ignorado")
		}
		return reply
	}
	if ask(-101) != "1. <b>Respeite</b> os demais. 👋\n2. Sem &lt;anúncios&gt; &amp; spam." || !strings.Contains(ask(-202), "ainda não") {
		t.Fatal("regras incorretas ou compartilhadas")
	}
	private := &telegramMessage{ID: 7, Chat: telegramChat{ID: 42, Type: "private"}, From: user, Text: "/start cfg_-101"}
	m.configMessage(ctx, private)
	if len(keyboard.Rows) > 0 {
		t.Fatal("membro abriu configuração")
	}
	status = "administrator"
	m.configMessage(ctx, private)
	click := func(label string) {
		for _, row := range keyboard.Rows {
			for _, button := range row {
				if strings.Contains(button.Text, label) {
					m.configCallback(ctx, telegramCallback{ID: "button", Message: private, From: *user, Data: button.Data})
					return
				}
			}
		}
		t.Fatalf("botão ausente: %s", label)
	}
	click("Regras do grupo")
	if !strings.Contains(reply, "&lt;anúncios&gt;") {
		t.Fatal(reply)
	}
	click("Editar regras")
	private.ReplyTo = &telegramMessage{ID: 7}
	private.Text = "Sem publicidade."
	m.configMessage(ctx, private)
	if ask(-101) != private.Text || load(-202).Rules != "" {
		t.Fatal("edição privada incorreta")
	}
	click("Remover regras")
	if load(-101).Rules == "" {
		t.Fatal("remoção sem confirmação")
	}
	click("Confirmar remoção")
	if load(-101).Rules != "" {
		t.Fatal("regras não removidas")
	}
	events, err := store.events(ctx, -101, 0)
	if err != nil {
		t.Fatal(err)
	}
	var updated, removed, read bool
	for _, event := range events {
		if event.ChannelID != defaultLogChannelID || strings.Contains(event.Detail, private.Text) || strings.Contains(event.Detail, "anúncios") {
			t.Fatal(event)
		}
		updated = updated || event.Detail == "Regras do grupo atualizadas."
		removed = removed || event.Detail == "Regras do grupo removidas."
		read = read || event.Kind == "Resposta enviada /regras"
	}
	if !updated || !removed || !read {
		t.Fatal("auditoria incompleta")
	}
}

func TestRulesCommandSyntax(t *testing.T) {
	for _, text := range []string{"/regras substituir", "/regras@OutroBot"} {
		if cmd, _ := parseCommand(text, "MacunaimaBot"); cmd != "" {
			t.Fatal(text)
		}
	}
}
