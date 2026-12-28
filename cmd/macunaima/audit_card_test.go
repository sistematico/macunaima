package main

import (
	"cmp"
	"context"
	"html"
	"io"
	"net/http"
	"path"
	"strings"
	"testing"
	"time"
)

func TestAuditCard(t *testing.T) {
	event := groupEvent{Kind: "Falha <teste>", Detail: "A & B </blockquote>", DeliveryError: "<erro>", MessageID: 42, CreatedAt: time.Unix(0, 0)}
	card := auditCard(9, -101, event)
	for _, part := range []string{"🟥 ❌ <b>Falha &lt;teste&gt;</b>", "<blockquote>👥 Grupo: <code>-101</code>", "Mensagem: <code>42</code>", "A &amp; B &lt;/blockquote&gt;</blockquote>", "Publicação reenviada após falha:</b> &lt;erro&gt;", "01/01/1970 00:00:00 UTC", "Evento: <code>9</code>"} {
		if !strings.Contains(card, part) {
			t.Errorf("faltou %q em %s", part, card)
		}
	}
	for kind, prefix := range map[string]string{"settings": "🟪 ⚙️ <b>Preferências atualizadas", "Autor banido": "🟧 🚫", "Denúncia de membro": "🟨 🚩", captchaApproved: "🟩 🧩", captchaRejected: "🟥 🧩", "Novo evento": "🟦 ℹ️"} {
		card := auditCard(0, -202, groupEvent{Kind: kind})
		if !strings.HasPrefix(card, prefix) || strings.Contains(card, "Evento:") || strings.Contains(card, "Mensagem:") || strings.Contains(card, "🔄") {
			t.Error(card)
		}
	}
}

func TestActionAuditCards(t *testing.T) {
	m := moderator{token: "segredo", geminiKey: "chave"}
	msg := &telegramMessage{From: &telegramUser{ID: 42, FirstName: "Ana <&>", LastName: "segredo", Username: "ana"}, Caption: strings.Repeat("Olá&", 1024) + "chave"}
	event := groupEvent{AffectedAuthor: m.auditAuthor(msg), RemovedContent: m.removedContent(msg)}
	for _, kind := range []string{"Mensagem removida", "Aviso registrado", "Autor banido", "Autor silenciado"} {
		event.Kind = kind
		cards := auditCards(1, -101, event)
		var content strings.Builder
		for _, card := range cards {
			if len([]rune(html.UnescapeString(card))) > 4096 || !strings.Contains(card, "Ana &lt;&amp;&gt; [credencial omitida] @ana (ID 42)") {
				t.Fatalf("cartão inválido para %s", kind)
			}
			_, part, ok := strings.Cut(card, "<b>Mensagem original</b>\n<blockquote>")
			if !ok {
				t.Fatal("faltou mensagem original")
			}
			content.WriteString(html.UnescapeString(strings.TrimSuffix(part, "</blockquote>")))
		}
		if content.String() != strings.Repeat("Olá&", 1024)+"[credencial omitida]" {
			t.Fatalf("mensagem incorreta para %s", kind)
		}
	}
}

func TestCaptchaAuditNames(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := dashboardStore{db: db}
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups (id, title, captcha_enabled, log_channel_id)
		VALUES (-101, 'Grupo <Rio>', true, -303)`); err != nil {
		t.Fatal(err)
	}
	status := "member"
	var until, card string
	m := moderator{store: store, bot: telegramBot{ID: 123}}
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		result := "true"
		switch path.Base(r.URL.Path) {
		case "getChatMember":
			result = `{"status":"` + status + `","is_member":true,"until_date":` + cmp.Or(until, "0") + `}`
		case "restrictChatMember":
			status, until = "restricted", r.Form.Get("until_date")
		case "sendMessage":
			result = `{"message_id":77}`
			if r.Form.Get("chat_id") == "-303" {
				card = r.Form.Get("text")
				cancel()
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}

	user := telegramUser{ID: 456, FirstName: "Ana", LastName: "Silva", Username: "ana_s"}
	join := telegramMemberUpdate{Chat: telegramChat{ID: -101, Type: "supergroup"}, Date: time.Now().Unix(),
		Old: telegramMember{Status: "left"}, New: telegramMember{Status: "member", User: user}}
	if !m.handleUpdate(ctx, telegramUpdate{ID: 1, ChatMember: &join}) {
		t.Fatal("entrada não tratada")
	}
	// A expiração usa apenas o nome salvo com o desafio.
	if _, err := db.Exec(ctx, `UPDATE macunaima_welcome_captchas SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	m.sweepCaptchas(ctx)

	events, err := store.events(ctx, -101, 0)
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{"Entrada de membro": true, "Captcha iniciado": true, captchaExpired: true}
	for _, event := range events {
		if event.GroupTitle != "Grupo <Rio>" || !strings.HasPrefix(event.Detail, "Usuário Ana Silva @ana_s (ID 456)") {
			t.Errorf("evento sem identificação: %+v", event)
		}
		delete(missing, event.Kind)
	}
	if len(missing) > 0 {
		t.Fatalf("eventos ausentes: %v", missing)
	}

	m.deliverAudit(ctx)
	if !strings.Contains(card, "Grupo: Grupo &lt;Rio&gt; <code>-101</code>") || !strings.Contains(card, "Usuário Ana Silva @ana_s (ID 456)") {
		t.Fatalf("cartão sem nomes: %s", card)
	}
}
