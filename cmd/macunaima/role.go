package main

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"time"
)

const noRole = "Não encontrei atrações confirmadas para hoje nem para os próximos dias."
const unavailableRole = "Não consegui consultar a agenda de hoje. Tente novamente mais tarde."

func (m moderator) roleCommand(ctx context.Context, msg *telegramMessage) {
	m.recordGroupAuthor(ctx, msg.Chat.ID, msg.ID, "Comando /role recebido", "Consulta da agenda regional.", m.auditAuthor(msg))
	select {
	case m.roles <- telegramMessage{ID: msg.ID, Chat: msg.Chat}:
		return
	default:
	}
	m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Falha ao enfileirar /role", "Fila de consultas cheia.")
	m.reply(ctx, msg, unavailableRole)
}

type roleResult struct {
	place     city
	day, text string
	expires   time.Time
	retryAt   time.Time
}

// Um único consumidor limita as consultas simultâneas sem bloquear a moderação.
func (m moderator) processRoles(ctx context.Context) {
	cache := map[int64]roleResult{}
	type waitingRole struct {
		msg telegramMessage
		at  time.Time
	}
	pending := map[int64]waitingRole{}
	for {
		var next waitingRole
		for _, job := range pending {
			if next.at.IsZero() || job.at.Before(next.at) {
				next = job
			}
		}
		var ready <-chan time.Time
		if !next.at.IsZero() {
			ready = time.After(time.Until(next.at))
		}
		var msg telegramMessage
		resumed := false
		select {
		case <-ctx.Done():
			for _, job := range pending {
				m.recordGroup(ctx, job.msg.Chat.ID, job.msg.ID, "Espera do /role interrompida", "Serviço encerrado antes da próxima tentativa.")
			}
			return
		case msg = <-m.roles:
			if job, waiting := pending[msg.Chat.ID]; waiting {
				m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Pedido /role agrupado", fmt.Sprintf("Aguardando a mesma consulta da mensagem %d.", job.msg.ID))
				continue
			}
		case <-ready:
			resumed = true
			msg = next.msg
			delete(pending, msg.Chat.ID)
			lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
			group, err := m.store.settings(lookup, msg.Chat.ID)
			cancel()
			if err != nil {
				m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Falha ao retomar /role", "Não foi possível carregar o grupo.")
				continue
			}
			m.record(ctx, group, msg.ID, "Consulta /role retomada", "Fim da espera. Verificando a disponibilidade da cota.")
		}
		now := time.Now()
		for id, r := range cache {
			if !now.Before(r.expires) {
				delete(cache, id)
			}
		}
		result := m.todayRole(ctx, msg, cache, now, resumed)
		if !result.retryAt.IsZero() {
			pending[msg.Chat.ID] = waitingRole{msg, result.retryAt}
			continue
		}
		if !result.expires.IsZero() {
			cache[msg.Chat.ID] = result
		}
		params := chatParams(msg.Chat.ID)
		params.Set("reply_parameters", fmt.Sprintf(`{"message_id":%d,"allow_sending_without_reply":true}`, msg.ID))
		params.Set("parse_mode", "HTML")
		params.Set("link_preview_options", `{"is_disabled":true}`)
		posted, err := m.postMessage(ctx, params, result.text)
		if err != nil {
			m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Falha ao responder /role", err.Error())
		} else {
			m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Resposta /role enviada", fmt.Sprintf("Mensagem %d.", posted))
		}
	}
}

func (m moderator) todayRole(ctx context.Context, msg telegramMessage, cache map[int64]roleResult, now time.Time, resumed bool) roleResult {
	chat := msg.Chat
	audit := func(kind, detail string) { m.recordGroup(ctx, chat.ID, msg.ID, kind, detail) }
	var info struct{ Title, Username, Description string }
	if err := m.telegram.get(ctx, m.client, m.token, "getChat", chatParams(chat.ID), &info); err != nil {
		audit("Falha ao consultar grupo para /role", "Usando os dados da mensagem.")
		info.Username = chat.Username
		info.Title = chat.Title
	}
	place, ok := groupCity(info.Username, info.Title, info.Description)
	if !ok {
		audit("Localização indefinida para /role", "Cidade e UF ausentes ou ambíguas.")
		return roleResult{text: noRole + " Não consegui identificar a cidade e o estado pelo nome ou pela descrição do grupo."}
	}
	day := place.date(now)
	location := place.name + "/" + place.uf + " · " + day
	if cached := cache[chat.ID]; cached.place == place && cached.day == day && now.Before(cached.expires) {
		audit("Agenda /role recuperada do cache", location)
		return cached
	}
	if m.ticketmasterKey != "" {
		return m.ticketmasterRole(ctx, msg, place, day, now)
	}
	today, _ := time.Parse(time.DateOnly, day)
	audit("Consulta /role iniciada", location+" e próximos dias.")
	portal, complete, retryAt := m.portalEvents(ctx, msg, place, today, resumed)
	if !retryAt.IsZero() {
		return roleResult{place: place, day: day, retryAt: retryAt}
	}
	search, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	sympla, err := m.symplaEvents(search, place, today)
	if err != nil {
		complete = false
		audit("Falha ao consultar a Sympla", err.Error())
	}
	// Os portais vêm antes porque trazem local e horário.
	events := selectRole(append(portal, sympla...), today)
	audit("Consulta /role concluída", fmt.Sprintf("%s · %d atrações com fonte.", location, len(events)))
	result := roleResult{place: place, day: day}
	if len(events) > 0 {
		result.text = formatRole(place, today, events)
	} else if complete {
		result = roleLinks(place, day, noRole)
	} else {
		result = roleLinks(place, day, "Não consegui consultar todas as fontes da agenda agora.")
	}
	// Falhas também ficam em cache para pedidos repetidos não insistirem nas fontes.
	result.expires = now.Add(10 * time.Minute)
	if complete {
		result.expires = now.Add(30 * time.Minute)
	}
	return result
}

func roleLinks(place city, day, reason string) roleResult {
	date, _ := time.Parse(time.DateOnly, day)
	location := place.name + "/" + place.uf
	text := fmt.Sprintf("🎭 <b>Rolê · %s</b>\n%s\n\nPesquisar eventos em %s:", html.EscapeString(location), reason, html.EscapeString(location))
	for i, label := range []string{"Hoje", "Amanhã"} {
		when := date.AddDate(0, 0, i).Format("02/01/2006")
		query := url.QueryEscape("eventos shows teatro cinema " + location + " " + when)
		text += fmt.Sprintf("\n• <a href=\"https://www.google.com/search?q=%s\">%s · %s</a>", query, label, when)
	}
	return roleResult{place: place, day: day, text: text}
}

func roleAgenda(place city, day, text string, now time.Time) roleResult {
	result := roleResult{place: place, day: day, text: text}
	if text == noRole {
		result = roleLinks(place, day, noRole)
	}
	result.expires = now.Add(30 * time.Minute)
	return result
}

func formatAgenda(out string, date time.Time, items map[string]string) string {
	for i, label := range []string{"Hoje", "Amanhã"} {
		d := date.AddDate(0, 0, i)
		out += "\n\n<b>" + label + " · " + d.Format("02/01/2006") + "</b>"
		section := items[d.Format(time.DateOnly)]
		if section == "" {
			section = "\nNão encontrei atrações confirmadas para este dia."
		}
		out += section
	}
	return out
}
