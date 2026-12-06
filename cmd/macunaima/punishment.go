package main

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

type punishmentAction int

// A ordem também é usada para escolher a punição quando os dois filtros detectam a mensagem.
const (
	publishDetection punishmentAction = iota
	deleteMessage
	muteMember
	banMember
	banMemberPermanently
	maxPunishmentMinutes = 365 * 24 * 60
)

type punishment struct {
	Action  punishmentAction
	Minutes int
}

func (p punishment) strongerThan(other punishment) bool {
	return p.Action > other.Action || (p.Action == other.Action && p.Minutes > other.Minutes)
}

func (p punishment) timed() bool {
	return p.Action == muteMember || p.Action == banMember
}

func (m moderator) punishMember(ctx context.Context, group dashboardGroup, message *telegramMessage, member telegramMember, p punishment, violation string) bool {
	if message.Chat.Type != "supergroup" {
		m.record(ctx, group, message.ID, "Punição não aplicada", "Silenciar ou banir exige um supergrupo do Telegram.")
		return false
	}
	if member.Status == "kicked" && (member.UntilDate == 0 || p.Action != banMemberPermanently) {
		m.record(ctx, group, message.ID, "Punição anterior preservada", violation)
		return p.Action == banMemberPermanently
	}
	params := chatParams(group.ID)
	params.Set("user_id", strconv.FormatInt(message.From.ID, 10))
	method, action, success := "banChatMember", "Banir", "Autor banido"
	if p.Action == muteMember {
		method, action, success = "restrictChatMember", "Silenciar", "Autor silenciado"
		params.Set("permissions", `{"can_send_messages":false,"can_send_audios":false,"can_send_documents":false,"can_send_photos":false,"can_send_videos":false,"can_send_video_notes":false,"can_send_voice_notes":false,"can_send_polls":false,"can_send_other_messages":false,"can_add_web_page_previews":false}`)
		params.Set("use_independent_chat_permissions", "true")
	}
	detail := violation + " · banimento permanente"
	if p.timed() {
		until := time.Now().Add(time.Duration(p.Minutes) * time.Minute).Unix()
		if p.Action == muteMember && member.Status == "restricted" && (member.UntilDate == 0 || member.UntilDate >= until) {
			m.record(ctx, group, message.ID, "Punição anterior preservada", violation)
			return false
		}
		params.Set("until_date", strconv.FormatInt(until, 10))
		detail = fmt.Sprintf("%s · %d min · até %s", violation, p.Minutes, time.Unix(until, 0).UTC().Format(time.RFC3339))
	}
	if !m.record(ctx, group, message.ID, "Tentativa de aplicar punição", action+" · "+detail) || ctx.Err() != nil {
		return false
	}
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, method, params, &applied); err != nil {
		m.record(ctx, group, message.ID, "Falha ao aplicar punição", err.Error())
	} else if !applied {
		m.record(ctx, group, message.ID, "Falha ao aplicar punição", "O Telegram não confirmou a punição.")
	} else {
		m.record(ctx, group, message.ID, success, detail)
		return true
	}
	return false
}
