package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestConfigMenus(t *testing.T) {
	g := dashboardGroup{ID: -1001234567890, Title: "<grupo>"}
	g.SpamPunishment.Action = muteMember
	g.Captcha.Questions = []captchaQuestion{{Prompt: "<teste>"}}
	for _, page := range []string{"home", "rules", "clearRules", "spam", "nudity", "limits", "captcha", "logs", "questions", "q0"} {
		menu := buildConfigMenu(&g, page)
		if strings.Contains(menu.text, "<grupo>") || strings.Contains(menu.text, "<teste>") || len(menu.actions) == 0 {
			t.Fatal(page, menu.text)
		}
		for _, row := range menu.keyboard.Rows {
			for _, b := range row {
				if len(b.Data) > 64 || !strings.HasPrefix(b.Data, "cfg:-1001234567890:") {
					t.Fatal(b)
				}
			}
		}
	}
	menu := buildConfigMenu(&g, "spam")
	duration := menu.actions[len(menu.actions)-3]
	if duration.apply("13 mês") == "" || duration.apply("2 h") != "" || g.SpamPunishment.Minutes != 120 || g.SpamPunishment.Unit != "hours" {
		t.Fatal(g.SpamPunishment)
	}
	q, problem := parseConfigQuestion("Quanto?\n+4\n+quatro\n-3\n-5")
	if problem != "" || len(q.Correct) != 2 || len(q.Wrong) != 2 || q.validate(captchaSettings{Choices: 3, Mode: captchaCustom}) != "" {
		t.Fatal(q, problem)
	}
}

func TestPrivateConfig(t *testing.T) {
	ctx := t.Context()
	m := moderator{store: dashboardStore{db: openDashboardTestDB(t)}, configInputs: make(map[int64]configInput)}
	for _, id := range []int64{-101, -202} {
		if err := m.store.register(ctx, dashboardGroup{ID: id, Title: "Teste"}); err != nil {
			t.Fatal(err)
		}
	}
	var keyboard configKeyboard
	status := "administrator"
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		result := "true"
		switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
		case "getChatMember":
			if r.Form.Get("chat_id") != "-101" || r.Form.Get("user_id") != "42" {
				t.Fatal(r.Form)
			}
			result = `{"status":"` + status + `"}`
		case "sendMessage", "editMessageText":
			if r.Form.Get("chat_id") != "42" {
				t.Fatal(r.Form)
			}
			if markup := r.Form.Get("reply_markup"); strings.Contains(markup, "inline_keyboard") {
				if err := json.Unmarshal([]byte(markup), &keyboard); err != nil {
					t.Fatal(err)
				}
			}
			result = `{"message_id":7}`
		case "answerCallbackQuery":
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	user := telegramUser{ID: 42}
	msg := &telegramMessage{ID: 7, From: &user, Chat: telegramChat{ID: 42, Type: "private"}, Text: "/start cfg_-101"}
	m.handleUpdate(ctx, telegramUpdate{Message: msg})
	click := func(data string) {
		m.handleUpdate(ctx, telegramUpdate{CallbackQuery: &telegramCallback{ID: "a", Message: msg, From: user, Data: data}})
	}
	click(keyboard.Rows[2][0].Data)
	old := keyboard.Rows[0][0].Data
	click(old)
	msg.ReplyTo = &telegramMessage{ID: 7}
	msg.Text = "6"
	check := func(id int64, want int) {
		g, err := m.store.settings(ctx, id)
		if err != nil || g.WarningLimit != want {
			t.Fatal(g, err)
		}
	}
	status = "member"
	m.handleUpdate(ctx, telegramUpdate{Message: msg})
	check(-101, 3)
	status = "creator"
	click(old)
	m.handleUpdate(ctx, telegramUpdate{Message: msg})
	check(-101, 6)
	check(-202, 3)
	click(old)
	if len(m.configInputs) != 0 {
		t.Fatal("menu antigo aceito")
	}
}
