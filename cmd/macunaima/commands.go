package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"
)

func parseCommand(text, botName string) (command, reason string) {
	name := text
	if end := strings.IndexFunc(text, unicode.IsSpace); end >= 0 {
		name, reason = text[:end], strings.TrimSpace(text[end:])
	}
	name, mention, addressed := strings.Cut(name, "@")
	if addressed && !strings.EqualFold(mention, botName) {
		return "", ""
	}
	switch name {
	case "/ban":
		return name, reason
	case "/report", "/reportar", "/ping":
		if reason == "" {
			return name, ""
		}
	}
	return "", ""
}

func (m moderator) handleCommand(ctx context.Context, group dashboardGroup, message *telegramMessage, started time.Time) bool {
	command, reason := parseCommand(message.Text, m.bot.Username)
	if command == "" || message.ForwardOrigin != nil {
		return false
	}

	var admin bool
	switch {
	case message.SenderChat != nil:
		// Administradores anônimos publicam em nome do próprio grupo.
		if message.SenderChat.ID != group.ID {
			return false
		}
		admin = true
	case message.From == nil || message.From.ID <= 0 || message.From.IsBot:
		return false
	default:
		member, err := m.chatMember(ctx, group.ID, message.From.ID)
		if err != nil {
			return false
		}
		switch member.Status {
		case "creator", "administrator":
			admin = true
		case "member", "restricted":
		default:
			return false
		}
	}

	switch command {
	case "/ban":
		if !admin {
			return false
		}
		m.banCommand(ctx, group, message, reason)
	case "/report", "/reportar":
		if admin {
			return false
		}
		m.reportCommand(ctx, group, message)
	case "/ping":
		if !admin {
			return false
		}
		m.reply(ctx, message, fmt.Sprintf("pong · %d ms", time.Since(started).Milliseconds()))
	}
	return true
}

func (m moderator) banCommand(ctx context.Context, group dashboardGroup, message *telegramMessage, reason string) {
	if message.Chat.Type != "supergroup" {
		m.reply(ctx, message, "O banimento permanente exige um supergrupo.")
		return
	}
	target := message.ReplyTo
	if target == nil || target.ID <= 0 || target.Chat.ID != group.ID {
		m.reply(ctx, message, "Use /ban [motivo opcional] em resposta à mensagem que deseja moderar.")
		return
	}
	if target.SenderChat != nil || target.From == nil || target.From.ID <= 0 || target.From.ID == m.bot.ID {
		m.reply(ctx, message, "Escolha uma mensagem publicada por um membro identificado do grupo.")
		return
	}
	member, err := m.chatMember(ctx, group.ID, target.From.ID)
	if err != nil {
		m.reply(ctx, message, "Não consegui verificar a condição do autor no grupo.")
		return
	}
	if member.isAdmin() {
		m.reply(ctx, message, "Administradores são isentos de banimento.")
		return
	}

	detail := fmt.Sprintf("/ban · usuário %d · comando %d", target.From.ID, message.ID)
	if reason != "" {
		for _, secret := range []string{m.token, m.geminiKey} {
			if secret != "" {
				reason = strings.ReplaceAll(reason, secret, "[credencial omitida]")
			}
		}
		runes := []rune(reason)
		if len(runes) > 500 {
			reason = string(runes[:500]) + "…"
		}
		detail += " · motivo: " + reason
	}
	if !m.punishMember(ctx, group, target, member, punishment{Action: banMemberPermanently}, detail) {
		m.reply(ctx, message, "Não consegui confirmar o banimento. Confira as permissões do bot e a auditoria do grupo.")
		return
	}

	// O banimento pode já ter apagado a mensagem original. O Telegram ignora IDs ausentes.
	params := chatParams(group.ID)
	params.Set("message_ids", fmt.Sprintf("[%d,%d]", message.ID, target.ID))
	var deleted bool
	deleteErr := m.telegram.post(ctx, m.client, m.token, "deleteMessages", params, &deleted)
	detail = fmt.Sprintf("Comando %d e mensagem original %d.", message.ID, target.ID)
	if deleteErr != nil || !deleted {
		m.record(ctx, group, target.ID, "Falha ao remover mensagens do /ban", detail)
		m.reply(ctx, message, "O banimento foi confirmado, mas a remoção das mensagens falhou.")
		return
	}
	m.record(ctx, group, target.ID, "Mensagens do /ban removidas", detail)
}

func (m moderator) reportCommand(ctx context.Context, group dashboardGroup, message *telegramMessage) {
	target := message
	if reply := message.ReplyTo; reply != nil && reply.ID > 0 && reply.Chat.ID == group.ID {
		target = reply
	}
	body := fmt.Sprintf("Denúncia no grupo %s (%d)\nDenunciante: %d\nMensagem: %d", group.Title, group.ID, message.From.ID, target.ID)
	if target.From != nil && target != message {
		body += fmt.Sprintf("\nAutor da mensagem: %d", target.From.ID)
	}
	if message.Chat.Type == "supergroup" {
		groupLinkID := strings.TrimPrefix(fmt.Sprint(group.ID), "-100")
		body += fmt.Sprintf("\nhttps://t.me/c/%s/%d", groupLinkID, target.ID)
	}

	delivered, total, err := m.notifyAdmins(ctx, group.ID, body)
	if err != nil {
		m.record(ctx, group, message.ID, "Falha ao consultar administradores para a denúncia", err.Error())
		m.reply(ctx, message, "Não consegui consultar os administradores do grupo.")
		return
	}
	detail := fmt.Sprintf("Entregue a %d de %d administradores no privado.", delivered, total)
	m.record(ctx, group, target.ID, "Denúncia de membro", detail)
	if total == 0 {
		m.reply(ctx, message, "Nenhum administrador disponível para receber a denúncia.")
		return
	}
	m.reply(ctx, message, detail)
}

func (m moderator) reply(ctx context.Context, message *telegramMessage, text string) {
	params := chatParams(message.Chat.ID)
	params.Set("reply_parameters", fmt.Sprintf(`{"message_id":%d,"allow_sending_without_reply":true}`, message.ID))
	if err := m.sendMessage(ctx, params, text); err != nil && ctx.Err() == nil {
		log.Printf("grupo=%d mensagem=%d falha ao responder ao comando: %v", message.Chat.ID, message.ID, err)
	}
}
