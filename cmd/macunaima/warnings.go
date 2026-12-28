package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const warningCallbackPrefix = "warn:"

type removedWarning struct {
	GroupID, UserID, NoticeID int64
	UserName, Reason          string
	Remaining                 int
}

// warnMember registra um aviso para o autor e devolve o ID do aviso e se o limite do grupo foi atingido.
// Uma falha ao gravar o aviso preserva o membro sem punição, já que a mensagem foi removida.
func (m moderator) warnMember(ctx context.Context, group dashboardGroup, message *telegramMessage, p punishment, reason string) (int64, bool) {
	limit := max(1, group.WarningLimit)
	name := message.From.FirstName
	if name == "" {
		name = "membro"
	}
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	var id int64
	var warnings int
	err := m.store.db.QueryRow(dbCtx, `
		WITH added AS (
			INSERT INTO macunaima_member_warnings (group_id, user_id, user_name, reason, message_id)
			VALUES ($1, $2, $3, $4, $5) RETURNING id
		)
		SELECT id, (SELECT count(*) FROM macunaima_member_warnings WHERE group_id = $1 AND user_id = $2) + 1
		FROM added`, group.ID, message.From.ID, name, reason, message.ID).Scan(&id, &warnings)
	cancel()
	if err != nil {
		m.recordAction(ctx, group, message, "Falha ao registrar aviso", "Punição não aplicada.")
		return 0, false
	}
	detail := fmt.Sprintf("Usuário %s · %s · aviso %d de %d", m.auditUser(*message.From), reason, warnings, limit)
	if warnings >= limit {
		if limit > 1 {
			m.recordAction(ctx, group, message, "Limite de avisos atingido", detail)
		}
		return id, true
	}
	m.recordAction(ctx, group, message, "Aviso registrado", detail)

	params := chatParams(group.ID)
	params.Set("parse_mode", "HTML")
	if message.IsTopic && message.ThreadID > 0 {
		params.Set("message_thread_id", strconv.FormatInt(message.ThreadID, 10))
	}
	params.Set("reply_markup", warningKeyboard(id))
	body := fmt.Sprintf(`%s, sua mensagem foi removida por %s. Aviso %d de %d: no %dº aviso, a punição será %s.`,
		warningMention(message.From.ID, name), html.EscapeString(reason), warnings, limit, limit, p.describe())
	notice, err := m.postMessage(ctx, params, body)
	if err != nil {
		m.recordAction(ctx, group, message, "Falha ao enviar aviso", err.Error())
		return id, false
	}
	m.record(ctx, group, notice, "Aviso enviado", detail)
	dbCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := m.store.db.Exec(dbCtx, `UPDATE macunaima_member_warnings SET notice_message_id = $2 WHERE id = $1`, id, notice); err != nil {
		m.record(ctx, group, notice, "Falha ao vincular mensagem ao aviso", detail)
	}
	return id, false
}

// clearWarnings zera os avisos que levaram à punição, preservando avisos posteriores.
func (m moderator) clearWarnings(ctx context.Context, group dashboardGroup, message *telegramMessage, lastID int64) {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := m.store.db.Exec(dbCtx, `DELETE FROM macunaima_member_warnings WHERE group_id = $1 AND user_id = $2 AND id <= $3`,
		group.ID, message.From.ID, lastID); err != nil {
		m.recordAction(ctx, group, message, "Falha ao zerar avisos", "Os avisos do autor continuam registrados.")
	} else {
		m.record(ctx, group, message.ID, "Avisos zerados", "Usuário "+m.auditUser(*message.From))
	}
}

func warningKeyboard(id int64) string {
	keyboard, _ := json.Marshal(map[string][][]map[string]string{
		"inline_keyboard": {{{"text": "Remover aviso", "callback_data": warningCallbackPrefix + strconv.FormatInt(id, 10)}}},
	})
	return string(keyboard)
}

func warningMention(userID int64, name string) string {
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, html.EscapeString(name))
}

// removeWarning apaga um aviso do grupo e informa quantos avisos o membro ainda tem.
func (s dashboardStore) removeWarning(ctx context.Context, groupID, id int64) (removedWarning, error) {
	var removed removedWarning
	err := s.db.QueryRow(ctx, `
		WITH removed AS (
			DELETE FROM macunaima_member_warnings WHERE id = $1 AND ($2::bigint = 0 OR group_id = $2)
			RETURNING group_id, user_id, user_name, reason, notice_message_id
		)
		SELECT r.group_id, r.user_id, r.user_name, r.reason, r.notice_message_id,
		       (SELECT count(*) FROM macunaima_member_warnings w WHERE w.group_id = r.group_id AND w.user_id = r.user_id) - 1
		FROM removed r`, id, groupID).Scan(&removed.GroupID, &removed.UserID, &removed.UserName, &removed.Reason,
		&removed.NoticeID, &removed.Remaining)
	return removed, err
}

// finishWarningNotice troca o texto do aviso no grupo e retira o botão de remoção.
func (m moderator) finishWarningNotice(ctx context.Context, group dashboardGroup, removed removedWarning, by string) {
	if removed.NoticeID == 0 {
		return
	}
	params := chatParams(group.ID)
	params.Set("message_id", strconv.FormatInt(removed.NoticeID, 10))
	params.Set("parse_mode", "HTML")
	params.Set("text", fmt.Sprintf("%s, o aviso por %s foi removido %s. Avisos atuais: %d de %d.",
		warningMention(removed.UserID, removed.UserName), html.EscapeString(removed.Reason), by,
		removed.Remaining, max(1, group.WarningLimit)))
	var edited json.RawMessage
	if err := m.telegram.post(ctx, m.client, m.token, "editMessageText", params, &edited); err != nil {
		m.record(ctx, group, removed.NoticeID, "Falha ao atualizar aviso", err.Error())
	} else {
		m.record(ctx, group, removed.NoticeID, "Mensagem de aviso atualizada", "")
	}
}

func (m moderator) answerWarning(ctx context.Context, query telegramCallback) {
	id, err := strconv.ParseInt(strings.TrimPrefix(query.Data, warningCallbackPrefix), 10, 64)
	if err != nil || id <= 0 || query.Message == nil ||
		query.Message.Chat.Type != "group" && query.Message.Chat.Type != "supergroup" {
		m.answerButton(ctx, query, "Aviso inválido.")
		return
	}
	groupID := query.Message.Chat.ID
	admin, err := m.chatMember(ctx, groupID, query.From.ID)
	switch {
	case err != nil:
		m.answerButton(ctx, query, "Não foi possível verificar suas permissões. Tente novamente.")
		return
	case !admin.isAdmin():
		m.answerButton(ctx, query, "Somente administradores podem remover avisos.")
		return
	}
	group, err := m.store.settings(ctx, groupID)
	if err != nil {
		m.answerButton(ctx, query, "Não foi possível remover o aviso. Tente novamente.")
		return
	}
	removed, err := m.store.removeWarning(ctx, groupID, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		m.answerButton(ctx, query, "Este aviso já foi removido ou levou a uma punição.")
		var edited json.RawMessage
		params := chatParams(groupID)
		params.Set("message_id", strconv.FormatInt(query.Message.ID, 10))
		params.Set("reply_markup", `{"inline_keyboard":[]}`)
		if err := m.telegram.post(ctx, m.client, m.token, "editMessageReplyMarkup", params, &edited); err != nil {
			m.record(ctx, group, query.Message.ID, "Falha ao remover botão de aviso", err.Error())
		} else {
			m.record(ctx, group, query.Message.ID, "Botão de aviso removido", "")
		}
		return
	case err != nil:
		m.record(ctx, group, query.Message.ID, "Falha ao remover aviso", fmt.Sprintf("Aviso %d", id))
		m.answerButton(ctx, query, "Não foi possível remover o aviso. Tente novamente.")
		return
	}
	adminName := query.From.FirstName
	if adminName == "" {
		adminName = "administrador"
	}
	m.record(ctx, group, removed.NoticeID, "Aviso removido", fmt.Sprintf("Usuário %s · %s · por %s · restam %d de %d",
		auditMember(removed.UserName, removed.UserID), removed.Reason, m.auditUser(query.From), removed.Remaining, max(1, group.WarningLimit)))
	if removed.NoticeID == 0 {
		removed.NoticeID = query.Message.ID
	}
	m.finishWarningNotice(ctx, group, removed, "por "+warningMention(query.From.ID, adminName))
	m.answerButton(ctx, query, "Aviso removido.")
}

func (p punishment) describe() string {
	switch p.Action {
	case muteMember:
		return "silêncio por " + formatPunishmentDuration(p)
	case banMember:
		return "banimento por " + formatPunishmentDuration(p)
	case banMemberPermanently:
		return "banimento permanente"
	default:
		return "remoção da mensagem"
	}
}

func formatPunishmentDuration(p punishment) string {
	unit := p.Unit
	size := durationUnitMinutes(unit)
	if size == 0 || p.Minutes%size != 0 {
		unit, size = "minutes", 1
	}
	quantity := p.Minutes / size
	names := map[string][2]string{
		"minutes": {"minuto", "minutos"},
		"hours":   {"hora", "horas"},
		"days":    {"dia", "dias"},
		"months":  {"mês", "meses"},
	}[unit]
	if names[0] == "" {
		names = [2]string{"minuto", "minutos"}
	}
	if quantity == 1 {
		return "1 " + names[0]
	}
	return strconv.Itoa(quantity) + " " + names[1]
}
