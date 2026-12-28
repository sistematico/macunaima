package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	captchaJoinUpdateMaxAge = 5 * time.Minute

	captchaApproved = "Captcha aprovado"
	captchaRejected = "Captcha reprovado"
	captchaExpired  = "Captcha expirado"
	captchaCanceled = "Captcha cancelado"
)

type telegramMemberUpdate struct {
	Chat telegramChat   `json:"chat"`
	Date int64          `json:"date"`
	Old  telegramMember `json:"old_chat_member"`
	New  telegramMember `json:"new_chat_member"`
}

type telegramCallback struct {
	ID      string           `json:"id"`
	From    telegramUser     `json:"from"`
	Message *telegramMessage `json:"message"`
	Data    string           `json:"data"`
}

type welcomeCaptcha struct {
	GroupID, UserID, UpdateID, MessageID, RestrictedUntil int64
	Answer                                                int
	ReentryMinutes                                        int
	ExpiresAt                                             time.Time
	Outcome                                               string
	UserName                                              string
}

func (c welcomeCaptcha) auditUser() string {
	return "Usuário " + auditMember(c.UserName, c.UserID)
}

func (update telegramMemberUpdate) isNewMember(botID int64, now time.Time) bool {
	user := update.New.User
	wasAbsent := update.Old.Status == "left" || update.Old.Status == "kicked" ||
		update.Old.Status == "restricted" && !update.Old.IsMember
	return (update.Chat.Type == "supergroup" || update.Chat.Type == "group") && update.Chat.ID < 0 &&
		user.ID > 0 && user.ID != botID && !user.IsBot &&
		wasAbsent && update.New.Status == "member" &&
		time.Unix(update.Date, 0).After(now.Add(-captchaJoinUpdateMaxAge))
}

func captchaMinutes(minutes int) string {
	plural := func(n int, singular, plural string) string {
		if n == 1 {
			return "1 " + singular
		}
		return fmt.Sprintf("%d %s", n, plural)
	}
	hours, rest := minutes/60, minutes%60
	switch {
	case hours == 0:
		return plural(rest, "minuto", "minutos")
	case rest == 0:
		return plural(hours, "hora", "horas")
	}
	return plural(hours, "hora", "horas") + " e " + plural(rest, "minuto", "minutos")
}

func (m moderator) startCaptcha(ctx context.Context, updateID int64, update telegramMemberUpdate, group dashboardGroup) bool {
	user := update.New.User
	who := "Usuário " + m.auditUser(user)
	previous, err := m.store.captcha(ctx, group.ID, user.ID)
	if err == nil && previous.UpdateID == updateID {
		return true
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		m.recordGroup(ctx, group.ID, 0, "Falha ao consultar captcha", who)
		return false
	}
	member, err := m.chatMember(ctx, group.ID, user.ID)
	if err != nil {
		m.record(ctx, group, 0, "Falha ao iniciar captcha", fmt.Sprintf("%s: %s", who, err))
		return true
	}
	if member.Status != "member" {
		return true
	}

	now := time.Now()
	timeout := time.Duration(group.Captcha.TimeoutMinutes) * time.Minute
	question, answer, options := group.Captcha.challenge()
	if len(options) == 0 {
		m.record(ctx, group, 0, "Falha ao iniciar captcha", who+" · Confira as perguntas personalizadas no painel.")
		return true
	}
	challenge := welcomeCaptcha{
		GroupID: group.ID, UserID: user.ID, UserName: m.auditName(user), UpdateID: updateID,
		Answer: answer, ExpiresAt: now.Add(timeout), ReentryMinutes: group.Captcha.ReentryMinutes,
		// O prazo extra dá ao bot tempo para concluir o desafio. O Telegram libera a restrição ao fim dele.
		RestrictedUntil: now.Add(2 * timeout).Unix(),
	}
	if err := m.store.saveCaptcha(ctx, challenge); err != nil {
		m.recordGroup(ctx, group.ID, 0, "Falha ao gravar captcha", who)
		return false
	}
	m.deleteCaptchaPrompt(ctx, previous)

	messageID, err := m.publishCaptcha(ctx, challenge, user.FirstName, question, options, group.Captcha)
	if err != nil {
		m.record(ctx, group, 0, "Falha ao iniciar captcha", fmt.Sprintf("%s: %s", who, err))
		// O próximo ciclo libera a restrição se a publicação não for confirmada.
		return true
	}
	if err := m.store.setCaptchaMessage(ctx, challenge, messageID); err != nil {
		m.record(ctx, group, messageID, "Falha ao vincular mensagem ao captcha", who)
		challenge.MessageID = messageID
		m.deleteCaptchaPrompt(ctx, challenge)
		return true
	}
	m.record(ctx, group, messageID, "Captcha iniciado", fmt.Sprintf("%s · aguardando resposta por %s", who, timeout))
	return true
}

func (m moderator) publishCaptcha(ctx context.Context, challenge welcomeCaptcha, name, question string, options []captchaOption, settings captchaSettings) (int64, error) {
	if err := m.setCaptchaRestriction(ctx, challenge, true); err != nil {
		return 0, err
	}
	m.recordGroup(ctx, challenge.GroupID, 0, "Restrição do captcha aplicada", challenge.auditUser())
	type button struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	}
	var rows [][]button
	rowSize := len(options)
	switch settings.Mode {
	case captchaGrid, captchaFrequency, captchaMixed:
		rowSize = min(3, len(options))
	case captchaCustom:
		rowSize = 1
	}
	for i, option := range options {
		if i%rowSize == 0 {
			rows = append(rows, make([]button, 0, rowSize))
		}
		last := len(rows) - 1
		rows[last] = append(rows[last], button{option.Label, fmt.Sprintf("captcha:%d:%d", challenge.UserID, option.Value)})
	}
	keyboard, err := json.Marshal(struct {
		Rows [][]button `json:"inline_keyboard"`
	}{Rows: rows})
	if err != nil {
		return 0, err
	}
	params := chatParams(challenge.GroupID)
	params.Set("parse_mode", "HTML")
	params.Set("reply_markup", string(keyboard))
	body := fmt.Sprintf("Olá, <a href=\"tg://user?id=%d\">%s</a>! Resolva o captcha para participar.\n\n<b>%s</b>\n\nVocê tem %s para responder. Se errar ou deixar o prazo terminar, você será removido do grupo e poderá voltar após %s.",
		challenge.UserID, html.EscapeString(name), html.EscapeString(question), captchaMinutes(settings.TimeoutMinutes), captchaMinutes(challenge.ReentryMinutes))
	return m.postMessage(ctx, params, body)
}

func (m moderator) answerCaptcha(ctx context.Context, query telegramCallback) {
	data, ok := strings.CutPrefix(query.Data, "captcha:")
	if !ok {
		return
	}
	target, choice, ok := strings.Cut(data, ":")
	userID, userErr := strconv.ParseInt(target, 10, 64)
	answer, answerErr := strconv.Atoi(choice)
	switch {
	case !ok || userErr != nil || answerErr != nil || userID <= 0 ||
		query.Message == nil || query.Message.ID <= 0 || query.Message.Chat.Type != "supergroup":
		m.answerButton(ctx, query, "Captcha inválido.")
		return
	case userID != query.From.ID:
		m.answerButton(ctx, query, "Este captcha é de outro membro.")
		return
	}

	groupID := query.Message.Chat.ID
	challenge, err := m.store.captcha(ctx, groupID, userID)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || err == nil && (challenge.MessageID != query.Message.ID || challenge.Outcome != ""):
		m.answerButton(ctx, query, "Este captcha já foi encerrado.")
		return
	case err != nil:
		m.recordGroup(ctx, groupID, query.Message.ID, "Falha ao consultar resposta do captcha", "Usuário "+m.auditUser(query.From))
		m.answerButton(ctx, query, "Não foi possível conferir a resposta. Tente novamente.")
		return
	}
	group, err := m.store.settings(ctx, groupID)
	if err != nil {
		m.recordGroup(ctx, groupID, query.Message.ID, "Falha ao consultar preferências do captcha", challenge.auditUser())
		m.answerButton(ctx, query, "Não foi possível conferir a resposta. Tente novamente.")
		return
	}

	response := fmt.Sprintf("Resposta incorreta. Você poderá entrar novamente %s após a remoção.", captchaMinutes(challenge.ReentryMinutes))
	challenge.Outcome = captchaRejected
	switch {
	case !group.CaptchaEnabled || group.LogChannelID == 0:
		challenge.Outcome, response = captchaCanceled, "O captcha foi desativado neste grupo."
	case !time.Now().Before(challenge.ExpiresAt):
		challenge.Outcome, response = captchaExpired, "O prazo para responder terminou."
	case answer == challenge.Answer:
		challenge.Outcome, response = captchaApproved, "Resposta correta! Bem-vindo ao grupo."
	}
	if err := m.store.setCaptchaOutcome(ctx, challenge); err != nil {
		m.recordGroup(ctx, groupID, query.Message.ID, "Falha ao registrar resposta do captcha", challenge.auditUser())
		m.answerButton(ctx, query, "Não foi possível registrar a resposta. Tente novamente.")
		return
	}
	applied, finished := m.finishCaptcha(ctx, group, challenge)
	if !finished {
		response = "Sua resposta foi registrada. O bot vai tentar concluir a verificação novamente."
	} else if !applied && challenge.Outcome != captchaCanceled {
		response = "O captcha foi encerrado porque sua situação no grupo mudou."
	}
	m.answerButton(ctx, query, response)
}

func (m moderator) answerButton(ctx context.Context, query telegramCallback, text string) {
	params := url.Values{"callback_query_id": {query.ID}, "text": {text}}
	var answered bool
	err := m.telegram.post(ctx, m.client, m.token, "answerCallbackQuery", params, &answered)
	if query.Message == nil {
		return
	}
	kind := "Resposta a botão enviada"
	if err != nil || !answered {
		kind = "Falha ao responder a botão"
	}
	if query.Message.Chat.Type == "private" {
		m.recordGroup(ctx, configOrigin(query.Data), 0, kind, "Menu de configuração no privado.")
		return
	}
	m.recordGroup(ctx, query.Message.Chat.ID, query.Message.ID, kind, "Usuário "+m.auditUser(query.From)+" · "+text)
}

func (m moderator) sweepCaptchas(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	pending, err := m.store.dueCaptchas(ctx)
	if err != nil {
		if parent.Err() == nil {
			log.Print("Falha ao consultar captchas pendentes no PostgreSQL")
		}
		return
	}
	for _, challenge := range pending {
		if ctx.Err() != nil {
			return
		}
		group, err := m.store.settings(ctx, challenge.GroupID)
		if err != nil {
			m.recordGroup(ctx, challenge.GroupID, challenge.MessageID, "Falha ao consultar preferências do captcha", challenge.auditUser())
			continue
		}
		switch {
		case !group.CaptchaEnabled || group.LogChannelID == 0 || challenge.MessageID == 0:
			challenge.Outcome = captchaCanceled
		case challenge.Outcome == "":
			challenge.Outcome = captchaExpired
		}
		m.finishCaptcha(ctx, group, challenge)
	}
}

func (m moderator) finishCaptcha(ctx context.Context, group dashboardGroup, challenge welcomeCaptcha) (applied, finished bool) {
	user, applied, err := m.applyCaptchaOutcome(ctx, challenge)
	if err != nil {
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		retryErr := m.store.retryCaptcha(retryCtx, challenge)
		cancel()
		if retryErr != nil {
			m.recordGroup(ctx, group.ID, challenge.MessageID, "Falha ao reagendar resolução do captcha", challenge.auditUser())
		}
		m.record(ctx, group, challenge.MessageID, "Falha ao concluir captcha", fmt.Sprintf("%s: %s", challenge.auditUser(), err))
		return false, false
	}
	if err := m.store.deleteCaptcha(ctx, challenge); err != nil {
		m.recordGroup(ctx, group.ID, challenge.MessageID, "Falha ao encerrar captcha", challenge.auditUser())
		return applied, false
	}
	m.deleteCaptchaPrompt(ctx, challenge)
	if applied && challenge.Outcome == captchaApproved {
		user.ID = challenge.UserID
		m.sendWelcome(ctx, group, user, challenge.auditUser())
	}
	event := challenge.Outcome
	detail := challenge.auditUser()
	if !applied && event != captchaCanceled {
		event = "Captcha encerrado sem alterar permissões"
		detail += " · " + challenge.Outcome
	}
	m.record(ctx, group, challenge.MessageID, event, detail)
	return applied, true
}

func (m moderator) applyCaptchaOutcome(ctx context.Context, challenge welcomeCaptcha) (telegramUser, bool, error) {
	member, err := m.chatMember(ctx, challenge.GroupID, challenge.UserID)
	if err != nil {
		return member.User, false, err
	}
	// Só alteramos a restrição criada para este captcha.
	if member.Status != "restricted" || member.UntilDate != challenge.RestrictedUntil || !member.IsMember {
		return member.User, false, nil
	}
	if challenge.Outcome == captchaApproved || challenge.Outcome == captchaCanceled {
		err := m.setCaptchaRestriction(ctx, challenge, false)
		return member.User, err == nil, err
	}
	params := captchaMemberParams(challenge)
	reentryDelay := time.Duration(challenge.ReentryMinutes) * time.Minute
	params.Set("until_date", strconv.FormatInt(time.Now().Add(reentryDelay).Unix(), 10))
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, "banChatMember", params, &applied); err != nil {
		return member.User, false, err
	}
	if !applied {
		return member.User, false, errors.New("o Telegram não confirmou a remoção do membro")
	}
	return member.User, true, nil
}

func (m moderator) setCaptchaRestriction(ctx context.Context, challenge welcomeCaptcha, restrict bool) error {
	params := captchaMemberParams(challenge)
	params.Set("use_independent_chat_permissions", "true")
	if restrict {
		params.Set("until_date", strconv.FormatInt(challenge.RestrictedUntil, 10))
		params.Set("permissions", `{"can_send_messages":false}`)
	} else {
		params.Set("permissions", `{"can_send_messages":true,"can_send_audios":true,"can_send_documents":true,"can_send_photos":true,"can_send_videos":true,"can_send_video_notes":true,"can_send_voice_notes":true,"can_send_polls":true,"can_send_other_messages":true,"can_add_web_page_previews":true,"can_react_to_messages":true,"can_edit_tag":true,"can_change_info":true,"can_invite_users":true,"can_pin_messages":true,"can_manage_topics":true}`)
	}
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, "restrictChatMember", params, &applied); err != nil {
		return err
	}
	if !applied {
		return errors.New("o Telegram não confirmou as permissões do membro")
	}
	return nil
}

func captchaMemberParams(challenge welcomeCaptcha) url.Values {
	params := chatParams(challenge.GroupID)
	params.Set("user_id", strconv.FormatInt(challenge.UserID, 10))
	return params
}

func (m moderator) deleteCaptchaPrompt(ctx context.Context, challenge welcomeCaptcha) {
	if challenge.MessageID == 0 {
		return
	}
	params := chatParams(challenge.GroupID)
	params.Set("message_id", strconv.FormatInt(challenge.MessageID, 10))
	var deleted bool
	if err := m.telegram.post(ctx, m.client, m.token, "deleteMessage", params, &deleted); err != nil || !deleted {
		m.recordGroup(ctx, challenge.GroupID, challenge.MessageID, "Falha ao apagar mensagem do captcha", challenge.auditUser())
	} else {
		m.recordGroup(ctx, challenge.GroupID, challenge.MessageID, "Mensagem do captcha apagada", challenge.auditUser())
	}
}
