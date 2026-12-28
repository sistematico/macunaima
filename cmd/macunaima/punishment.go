package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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
	Unit    string
}

func durationUnitMinutes(unit string) int {
	switch unit {
	case "", "minutes":
		return 1
	case "hours":
		return 60
	case "days":
		return 24 * 60
	case "months":
		return 30 * 24 * 60
	default:
		return 0
	}
}

func (p punishment) strongerThan(other punishment) bool {
	return p.Action > other.Action || (p.Action == other.Action && p.Minutes > other.Minutes)
}

func (p punishment) timed() bool {
	return p.Action == muteMember || p.Action == banMember
}

func (m moderator) punishMember(ctx context.Context, group dashboardGroup, message *telegramMessage, member telegramMember, p punishment, violation string) bool {
	if member.isAdmin() {
		return false
	}
	if message.Chat.Type != "supergroup" {
		m.recordAction(ctx, group, message, "Punição não aplicada", "Silenciar ou banir exige um supergrupo do Telegram.")
		return false
	}
	if member.Status == "kicked" && (member.UntilDate == 0 || p.Action != banMemberPermanently) {
		m.recordAction(ctx, group, message, "Punição anterior preservada", violation)
		return p.Action == banMemberPermanently
	}
	action := "Banir"
	if p.Action == muteMember {
		action = "Silenciar"
	}
	detail := violation + " · banimento permanente"
	var until int64
	if p.timed() {
		until = time.Now().Add(time.Duration(p.Minutes) * time.Minute).Unix()
		if p.Action == muteMember && member.Status == "restricted" && (member.UntilDate == 0 || member.UntilDate >= until) {
			m.recordAction(ctx, group, message, "Punição anterior preservada", violation)
			return false
		}
		detail = fmt.Sprintf("%s · %d min · até %s", violation, p.Minutes, time.Unix(until, 0).UTC().Format(time.RFC3339))
	}
	if !m.recordAction(ctx, group, message, "Tentativa de aplicar punição", action+" · "+detail) || ctx.Err() != nil {
		return false
	}
	if p.Action != muteMember {
		userID := message.From.ID
		err := m.withBanUser(ctx, userID, func(conn *pgxpool.Conn) error {
			if err := saveLocalBan(ctx, conn, group.ID, userID, until, violation, m.auditName(*message.From)); err != nil {
				return err
			}
			return m.syncBan(ctx, conn, group.ID, userID, &member)
		})
		if err != nil {
			m.recordAction(ctx, group, message, "Falha ao aplicar punição", "Banimento não confirmado. Consulte os banimentos no painel.")
			return false
		}
		m.recordAction(ctx, group, message, "Autor banido", detail)
		return true
	}
	params := chatParams(group.ID)
	params.Set("user_id", strconv.FormatInt(message.From.ID, 10))
	params.Set("until_date", strconv.FormatInt(until, 10))
	params.Set("permissions", `{"can_send_messages":false,"can_send_audios":false,"can_send_documents":false,"can_send_photos":false,"can_send_videos":false,"can_send_video_notes":false,"can_send_voice_notes":false,"can_send_polls":false,"can_send_other_messages":false,"can_add_web_page_previews":false}`)
	params.Set("use_independent_chat_permissions", "true")
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, "restrictChatMember", params, &applied); err != nil {
		m.recordAction(ctx, group, message, "Falha ao aplicar punição", err.Error())
	} else if !applied {
		m.recordAction(ctx, group, message, "Falha ao aplicar punição", "O Telegram não confirmou a punição.")
	} else {
		m.recordAction(ctx, group, message, "Autor silenciado", detail)
		return true
	}
	return false
}
