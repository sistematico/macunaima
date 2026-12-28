package main

import (
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"
)

func TestWelcomeMarkdown(t *testing.T) {
	text := "**Olá** @campo_grande_ms _pessoal_ ~~oi~~ `<script>` [Regras](https://example.org/?a=1&b=2) [x](javascript:alert) <i>"
	want := `<b>Olá</b> @campo_grande_ms <i>pessoal</i> <s>oi</s> <code>&lt;script&gt;</code> <a href="https://example.org/?a=1&amp;b=2">Regras</a> [x](javascript:alert) &lt;i&gt;`
	if got := markdownHTML(text); got != want {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		unit, n string
		ok      bool
	}{{"", "", true}, {"minutes", "2879", true}, {"hours", "47", true}, {"days", "1", true}, {"days", "2", false}, {"hours", "48", false}, {"minutes", "0", false}, {"months", "1", false}} {
		_, err := readWelcome(url.Values{"welcome_enabled": {"on"}, "welcome_text": {text}, "welcome_unit": {tc.unit}, "welcome_amount": {tc.n}}, welcomeSettings{})
		if (err == "") != tc.ok {
			t.Errorf("%+v: %s", tc, err)
		}
	}
}

func TestWelcomeDelivery(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	store := dashboardStore{db: db}
	if _, err := db.Exec(ctx, "INSERT INTO macunaima_groups(id,title) VALUES (-1,'A'),(-2,'B')"); err != nil {
		t.Fatal(err)
	}
	g, err := store.settings(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	g.Welcome = welcomeSettings{Enabled: true, Text: "**Olá**", Amount: 1, Unit: "hours"}
	if err := store.save(ctx, -1, g.groupSettings); err != nil {
		t.Fatal(err)
	}
	sent, deleted := 0, 0
	m := moderator{store: store, client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.FormValue("chat_id") != "-1" {
			t.Fatal("grupo incorreto")
		}
		result := "true"
		switch path.Base(r.URL.Path) {
		case "sendMessage":
			if r.FormValue("text") != "<b>Olá</b>" || r.FormValue("parse_mode") != "HTML" {
				t.Fatal("texto inesperado")
			}
			sent++
			result = `{"message_id":76}`
		case "deleteMessage":
			if r.FormValue("message_id") != "76" {
				t.Fatal("id incorreto")
			}
			deleted++
		default:
			t.Fatal("operação inesperada")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}}
	for _, id := range []int64{-1, -2} {
		join := telegramMemberUpdate{Chat: telegramChat{ID: id, Type: "supergroup"}, Date: time.Now().Unix(), Old: telegramMember{Status: "left"}, New: telegramMember{Status: "member", User: telegramUser{ID: 7}}}
		if !m.handleUpdate(ctx, telegramUpdate{ID: 42, ChatMember: &join}) {
			t.Fatal("entrada")
		}
	}
	m.deleteDueWelcomes(ctx)
	if sent != 1 || deleted != 0 {
		t.Fatal(sent, deleted)
	}
	tag, err := db.Exec(ctx, "UPDATE macunaima_welcome_deletions SET delete_at=now() WHERE delete_at BETWEEN now()+interval '59 minutes' AND now()+interval '61 minutes'")
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal(tag, err)
	}
	m.deleteDueWelcomes(ctx)
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM macunaima_welcome_deletions").Scan(&count); err != nil || count != 0 || deleted != 1 {
		t.Fatal(count, deleted, err)
	}
}
