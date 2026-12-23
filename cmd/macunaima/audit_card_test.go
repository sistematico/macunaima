package main

import (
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
