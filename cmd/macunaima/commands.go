package main

import (
	"context"
	"fmt"
	"html"
	"log"
	"strconv"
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
	case "/ban", "/captcha", "/del", "/apagar":
		return name, reason
	case "/report", "/reportar", "/ping", "/config":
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
	case "/config":
		if !admin {
			return false
		}
		m.configLink(ctx, message)
	case "/ping":
		if !admin {
			return false
		}
		m.reply(ctx, message, fmt.Sprintf("pong · %d ms", time.Since(started).Milliseconds()))
	case "/del", "/apagar":
		if !admin {
			return false
		}
		m.deleteCommand(ctx, group, message, command, reason)
	case "/captcha":
		if !admin {
			return false
		}
		m.captchaCommand(ctx, group, message, reason)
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
		reason = m.redactCredentials(reason)
		runes := []rune(reason)
		if len(runes) > 500 {
			reason = string(runes[:500]) + "…"
		}
		detail += " · motivo: " + reason
	}
	// A remoção independe da permissão de banir e pode falhar sem impedir a punição.
	if err := m.deleteTelegramMessage(ctx, group.ID, target.ID); err != nil {
		m.record(ctx, group, target.ID, "Falha ao apagar mensagem com /ban", err.Error())
	} else {
		m.recordEvent(ctx, group, target.ID, "Mensagem apagada por administrador", detail, m.removedContent(target))
	}
	if !m.punishMember(ctx, group, target, member, punishment{Action: banMemberPermanently}, detail) {
		m.reply(ctx, message, "Não consegui confirmar o banimento. Confira as permissões do bot e a auditoria do grupo.")
		return
	}

	params := chatParams(group.ID)
	if message.IsTopic && message.ThreadID > 0 {
		params.Set("message_thread_id", strconv.FormatInt(message.ThreadID, 10))
	}
	if err := m.deleteTelegramMessage(ctx, group.ID, message.ID); err != nil {
		m.record(ctx, group, message.ID, "Falha ao remover o comando /ban", err.Error())
		if err := m.sendMessage(ctx, params, "O banimento foi confirmado, mas não consegui apagar o comando /ban. Confira se o bot tem permissão para apagar mensagens."); err != nil {
			m.record(ctx, group, message.ID, "Falha ao avisar sobre o comando /ban", err.Error())
		}
	} else {
		m.recordEvent(ctx, group, message.ID, "Comando /ban removido", fmt.Sprintf("Mensagem original %d.", target.ID), m.removedContent(message))
	}
	if reason != "" {
		params.Set("parse_mode", "HTML")
		if err := m.sendMessage(ctx, params, banNotice(*target.From, reason)); err != nil {
			m.record(ctx, group, target.ID, "Falha ao enviar o aviso de banimento", err.Error())
		}
	}
}

func banNotice(user telegramUser, reason string) string {
	name := strings.TrimSpace(user.FirstName)
	if name == "" {
		name = fmt.Sprintf("Usuário %d", user.ID)
	}
	return fmt.Sprintf("<b>Banimento permanente</b>\nPessoa banida: <a href=\"tg://user?id=%d\">%s</a>\nMotivo: %s", user.ID, html.EscapeString(name), html.EscapeString(reason))
}

func (m moderator) deleteCommand(ctx context.Context, group dashboardGroup, message *telegramMessage, command, note string) {
	target := message.ReplyTo
	if target == nil || target.ID <= 0 || target.Chat.ID != group.ID {
		m.reply(ctx, message, fmt.Sprintf("Use %s [mensagem opcional] em resposta à mensagem que deseja apagar.", command))
		return
	}
	var author string
	switch {
	case target.SenderChat != nil:
		// Administradores anônimos publicam em nome do próprio grupo.
		if target.SenderChat.ID == group.ID {
			m.reply(ctx, message, "Administradores são isentos de moderação.")
			return
		}
		author = fmt.Sprintf("chat %d", target.SenderChat.ID)
	case target.From == nil || target.From.ID <= 0:
		m.reply(ctx, message, "Escolha uma mensagem publicada por um membro identificado do grupo.")
		return
	case target.From.ID == m.bot.ID:
		author = "o próprio bot"
	default:
		member, err := m.chatMember(ctx, group.ID, target.From.ID)
		if err != nil {
			m.reply(ctx, message, "Não consegui verificar a condição do autor no grupo.")
			return
		}
		if member.isAdmin() {
			m.reply(ctx, message, "Administradores são isentos de moderação.")
			return
		}
		author = fmt.Sprintf("usuário %d", target.From.ID)
	}

	if err := m.deleteTelegramMessage(ctx, group.ID, target.ID); err != nil {
		m.record(ctx, group, target.ID, "Falha ao apagar mensagem com "+command, err.Error())
		m.reply(ctx, message, "Não consegui apagar a mensagem. Confira se o bot tem permissão para apagar mensagens.")
		return
	}
	detail := fmt.Sprintf("%s · %s · comando %d", command, author, message.ID)
	if note != "" {
		note = m.redactCredentials(note)
		if runes := []rune(note); len(runes) > 1000 {
			note = string(runes[:1000]) + "…"
		}
		detail += " · aviso: " + note
	}
	m.recordEvent(ctx, group, target.ID, "Mensagem apagada por administrador", detail, m.removedContent(target))
	if err := m.deleteTelegramMessage(ctx, group.ID, message.ID); err != nil {
		m.record(ctx, group, message.ID, "Falha ao remover o comando "+command, err.Error())
	}
	if note == "" {
		return
	}

	params := chatParams(group.ID)
	params.Set("parse_mode", "HTML")
	if message.IsTopic && message.ThreadID > 0 {
		params.Set("message_thread_id", strconv.FormatInt(message.ThreadID, 10))
	}
	recipient := "Atenção"
	if target.SenderChat == nil && target.From.ID != m.bot.ID {
		name := target.From.FirstName
		if name == "" {
			name = "membro"
		}
		recipient = fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, target.From.ID, html.EscapeString(name))
	}
	body := fmt.Sprintf("%s, sua mensagem foi apagada por um administrador.\n\n%s", recipient, html.EscapeString(note))
	if err := m.sendMessage(ctx, params, body); err != nil {
		m.record(ctx, group, message.ID, "Falha ao enviar o aviso do comando "+command, err.Error())
	}
}

func (m moderator) captchaCommand(ctx context.Context, group dashboardGroup, message *telegramMessage, argument string) {
	if argument == "" {
		status := "desativado"
		if group.CaptchaEnabled {
			status = "ativado"
		}
		m.reply(ctx, message, fmt.Sprintf("Captcha %s. Prazo para responder: %s.\nUse /captcha <minutos> para alterar o prazo (1 a %d).",
			status, captchaMinutes(group.Captcha.TimeoutMinutes), maxCaptchaTimeoutMinutes))
		return
	}
	minutes, err := strconv.Atoi(argument)
	if err != nil || minutes < 1 || minutes > maxCaptchaTimeoutMinutes {
		m.reply(ctx, message, fmt.Sprintf("Informe um prazo de 1 a %d minutos. Exemplo: /captcha 10", maxCaptchaTimeoutMinutes))
		return
	}
	author := "administrador anônimo"
	if message.SenderChat == nil && message.From != nil {
		author = fmt.Sprintf("administrador %d", message.From.ID)
	}
	detail := fmt.Sprintf("Prazo do captcha: %s (/captcha, %s).", captchaMinutes(minutes), author)
	if err := m.store.setCaptchaTimeout(ctx, group.ID, minutes, detail); err != nil {
		log.Printf("grupo=%d falha ao alterar o prazo do captcha", group.ID)
		m.reply(ctx, message, "Não consegui salvar o novo prazo. Tente novamente.")
		return
	}
	reply := fmt.Sprintf("Prazo do captcha definido em %s. Vale para os próximos membros que entrarem.", captchaMinutes(minutes))
	if !group.CaptchaEnabled {
		reply += " O captcha está desativado; ative-o no painel."
	}
	m.reply(ctx, message, reply)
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
