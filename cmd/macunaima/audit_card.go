package main

import (
	"fmt"
	"html"
	"strings"
)

func auditIcon(kind string) string {
	switch kind {
	case "registered":
		return "🟪 👥"
	case "settings":
		return "🟪 ⚙️"
	case "Spam detectado":
		return "🟧 📨"
	case "Nudez detectada":
		return "🟧 🔞"
	case "Análise de spam concluída", "Análise de nudez concluída":
		return "🟩 ✅"
	case "Mensagem isenta":
		return "🟦 🛡️"
	case "Mensagem removida", "Mensagem apagada por administrador", "Comando /ban removido":
		return "🟧 🗑️"
	case "Denúncia de membro":
		return "🟨 🚩"
	case "Aviso registrado", "Limite de avisos atingido":
		return "🟨 ⚠️"
	case "Aviso removido", "Banimento revogado no Telegram":
		return "🟩 🔓"
	case "Autor silenciado":
		return "🟧 🔇"
	case "Autor banido", "Término do banimento alterado":
		return "🟧 🚫"
	case "Punição não aplicada":
		return "🟥 ⚠️"
	case "Punição anterior preservada":
		return "🟦 🔒"
	case "Captcha iniciado":
		return "🟨 🧩"
	case captchaApproved:
		return "🟩 🧩"
	case captchaRejected:
		return "🟥 🧩"
	case captchaExpired:
		return "🟥 ⏰"
	case captchaCanceled, "Captcha encerrado sem alterar permissões":
		return "🟦 🧩"
	case "Revogação de banimento solicitada":
		return "🟨 🔓"
	}
	switch {
	case strings.HasPrefix(kind, "Falha "):
		return "🟥 ❌"
	case strings.HasPrefix(kind, "Tentativa "):
		return "🟨 ⏳"
	case strings.HasPrefix(kind, "Banimento "):
		return "🟧 🚫"
	default:
		return "🟦 ℹ️"
	}
}

func auditCard(id, groupID int64, event groupEvent) string {
	var body strings.Builder
	fmt.Fprintf(&body, "%s <b>%s</b>\n", auditIcon(event.Kind), html.EscapeString(auditTitle(event.Kind)))
	fmt.Fprintf(&body, "<blockquote>👥 Grupo: <code>%d</code>", groupID)
	if event.MessageID != 0 {
		fmt.Fprintf(&body, "\n💬 Mensagem: <code>%d</code>", event.MessageID)
	}
	if event.Detail != "" {
		fmt.Fprintf(&body, "\n📋 %s", html.EscapeString(event.Detail))
	}
	body.WriteString("</blockquote>")
	if event.DeliveryError != "" {
		fmt.Fprintf(&body, "\n🔄 <b>Publicação reenviada após falha:</b> %s", html.EscapeString(event.DeliveryError))
	}
	fmt.Fprintf(&body, "\n🕒 <i>%s</i>", event.CreatedAt.UTC().Format("02/01/2006 15:04:05 UTC"))
	if id != 0 {
		fmt.Fprintf(&body, " · Evento: <code>%d</code>", id)
	}
	return body.String()
}
