package main

import (
	"html"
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
