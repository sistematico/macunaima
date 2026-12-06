package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	captchaTimeout = 5 * time.Minute
	// A restrição termina no Telegram mesmo se o bot ficar indisponível.
	captchaRestriction  = 2 * captchaTimeout
	captchaReentryDelay = time.Minute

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
	ExpiresAt                                             time.Time
	Outcome                                               string
}

func (update telegramMemberUpdate) isNewMember(botID int64, now time.Time) bool {
	user := update.New.User
	wasAbsent := update.Old.Status == "left" || update.Old.Status == "kicked" ||
		update.Old.Status == "restricted" && !update.Old.IsMember
	return update.Chat.Type == "supergroup" && update.Chat.ID < 0 &&
		user.ID > 0 && user.ID != botID && !user.IsBot &&
		wasAbsent && update.New.Status == "member" &&
		time.Unix(update.Date, 0).After(now.Add(-captchaTimeout))
}

func captchaChallenge() (question string, answer int, choices []int) {
	a, b := rand.IntN(9)+1, rand.IntN(9)+1
	answer = a + b
	var wrong []int
	for candidate := max(1, answer-6); candidate <= answer+6; candidate++ {
		if candidate != answer {
			wrong = append(wrong, candidate)
		}
	}
	rand.Shuffle(len(wrong), func(i, j int) { wrong[i], wrong[j] = wrong[j], wrong[i] })
	choices = []int{answer, wrong[0], wrong[1], wrong[2]}
	rand.Shuffle(len(choices), func(i, j int) { choices[i], choices[j] = choices[j], choices[i] })
	return fmt.Sprintf("Quanto é %d + %d?", a, b), answer, choices
}

func (m moderator) startCaptcha(ctx context.Context, updateID int64, update telegramMemberUpdate) bool {
	if !update.isNewMember(m.bot.ID, time.Now()) {
		return true
	}
	group, err := m.store.settings(ctx, update.Chat.ID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!group.CaptchaEnabled || group.LogChannelID == 0) {
		return true
	}
	if err != nil {
		log.Printf("grupo=%d falha ao consultar preferências do captcha", update.Chat.ID)
		return false
	}

	user := update.New.User
	previous, err := m.store.captcha(ctx, group.ID, user.ID)
	if err == nil && previous.UpdateID == updateID {
		return true
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("grupo=%d falha ao consultar captcha", group.ID)
		return false
	}
	member, err := m.chatMember(ctx, group.ID, user.ID)
	if err != nil {
		m.record(ctx, group, 0, "Falha ao iniciar captcha", fmt.Sprintf("Usuário %d: %s", user.ID, err))
		return true
	}
	if member.Status != "member" {
		return true
	}

	now := time.Now()
	question, answer, choices := captchaChallenge()
	challenge := welcomeCaptcha{
		GroupID: group.ID, UserID: user.ID, UpdateID: updateID,
		Answer: answer, ExpiresAt: now.Add(captchaTimeout), RestrictedUntil: now.Add(captchaRestriction).Unix(),
	}
	if err := m.store.saveCaptcha(ctx, challenge); err != nil {
		log.Printf("grupo=%d falha ao gravar captcha", group.ID)
		return false
	}
	m.deleteCaptchaPrompt(ctx, previous)

	messageID, err := m.publishCaptcha(ctx, challenge, user.FirstName, question, choices)
	if err != nil {
		m.record(ctx, group, 0, "Falha ao iniciar captcha", fmt.Sprintf("Usuário %d: %s", user.ID, err))
		// O próximo ciclo libera a restrição se a publicação não for confirmada.
		return true
	}
	if err := m.store.setCaptchaMessage(ctx, challenge, messageID); err != nil {
		log.Printf("grupo=%d mensagem=%d falha ao vincular a mensagem ao captcha", group.ID, messageID)
		challenge.MessageID = messageID
		m.deleteCaptchaPrompt(ctx, challenge)
		return true
	}
	m.record(ctx, group, messageID, "Captcha iniciado", fmt.Sprintf("Usuário %d", user.ID))
	return true
}

func (m moderator) publishCaptcha(ctx context.Context, challenge welcomeCaptcha, name, question string, choices []int) (int64, error) {
	if err := m.setCaptchaRestriction(ctx, challenge, true); err != nil {
		return 0, err
	}
	type button struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	}
	buttons := make([]button, 0, len(choices))
	for _, choice := range choices {
		buttons = append(buttons, button{strconv.Itoa(choice), fmt.Sprintf("captcha:%d:%d", challenge.UserID, choice)})
	}
	keyboard, err := json.Marshal(struct {
		Rows [][]button `json:"inline_keyboard"`
	}{Rows: [][]button{buttons}})
	if err != nil {
		return 0, err
	}
	params := chatParams(challenge.GroupID)
	params.Set("parse_mode", "HTML")
	params.Set("reply_markup", string(keyboard))
	body := fmt.Sprintf("Olá, <a href=\"tg://user?id=%d\">%s</a>! Resolva o captcha para participar.\n\n<b>%s</b>\n\nVocê tem %d minutos para responder. Uma resposta errada ou fora do prazo resulta na remoção do grupo.",
		challenge.UserID, html.EscapeString(name), question, int(captchaTimeout/time.Minute))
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
		m.replyCaptcha(ctx, query.ID, "Captcha inválido.")
		return
	case userID != query.From.ID:
		m.replyCaptcha(ctx, query.ID, "Este captcha é de outro membro.")
		return
	}

	groupID := query.Message.Chat.ID
	challenge, err := m.store.captcha(ctx, groupID, userID)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || err == nil && (challenge.MessageID != query.Message.ID || challenge.Outcome != ""):
		m.replyCaptcha(ctx, query.ID, "Este captcha já foi encerrado.")
		return
	case err != nil:
		log.Printf("grupo=%d falha ao consultar resposta do captcha", groupID)
		m.replyCaptcha(ctx, query.ID, "Não foi possível conferir a resposta. Tente novamente.")
		return
	}
	group, err := m.store.settings(ctx, groupID)
	if err != nil {
		log.Printf("grupo=%d falha ao consultar preferências do captcha", groupID)
		m.replyCaptcha(ctx, query.ID, "Não foi possível conferir a resposta. Tente novamente.")
		return
	}

	response := "Resposta incorreta. Você poderá entrar novamente em um minuto após a remoção."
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
		log.Printf("grupo=%d falha ao registrar resposta do captcha", groupID)
		m.replyCaptcha(ctx, query.ID, "Não foi possível registrar a resposta. Tente novamente.")
		return
	}
	applied, finished := m.finishCaptcha(ctx, group, challenge)
	if !finished {
		response = "Sua resposta foi registrada. O bot vai tentar concluir a verificação novamente."
	} else if !applied && challenge.Outcome != captchaCanceled {
		response = "O captcha foi encerrado porque sua situação no grupo mudou."
	}
	m.replyCaptcha(ctx, query.ID, response)
}

func (m moderator) replyCaptcha(ctx context.Context, queryID, text string) {
	params := url.Values{"callback_query_id": {queryID}, "text": {text}}
	var answered bool
	_ = m.telegram.post(ctx, m.client, m.token, "answerCallbackQuery", params, &answered)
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
			log.Printf("grupo=%d falha ao consultar preferências do captcha", challenge.GroupID)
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
	applied, err := m.applyCaptchaOutcome(ctx, challenge)
	if err != nil {
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		retryErr := m.store.retryCaptcha(retryCtx, challenge)
		cancel()
		if retryErr != nil {
			log.Printf("grupo=%d falha ao reagendar resolução do captcha", group.ID)
		}
		m.record(ctx, group, challenge.MessageID, "Falha ao concluir captcha", fmt.Sprintf("Usuário %d: %s", challenge.UserID, err))
		return false, false
	}
	if err := m.store.deleteCaptcha(ctx, challenge); err != nil {
		log.Printf("grupo=%d falha ao encerrar captcha", group.ID)
		return applied, false
	}
	m.deleteCaptchaPrompt(ctx, challenge)
	event := challenge.Outcome
	detail := fmt.Sprintf("Usuário %d", challenge.UserID)
	if !applied && event != captchaCanceled {
		event = "Captcha encerrado sem alterar permissões"
		detail += " · " + challenge.Outcome
	}
	m.record(ctx, group, challenge.MessageID, event, detail)
	return applied, true
}

func (m moderator) applyCaptchaOutcome(ctx context.Context, challenge welcomeCaptcha) (bool, error) {
	member, err := m.chatMember(ctx, challenge.GroupID, challenge.UserID)
	if err != nil {
		return false, err
	}
	// Só alteramos a restrição criada para este captcha.
	if member.Status != "restricted" || member.UntilDate != challenge.RestrictedUntil || !member.IsMember {
		return false, nil
	}
	if challenge.Outcome == captchaApproved || challenge.Outcome == captchaCanceled {
		err := m.setCaptchaRestriction(ctx, challenge, false)
		return err == nil, err
	}
	params := captchaMemberParams(challenge)
	params.Set("until_date", strconv.FormatInt(time.Now().Add(captchaReentryDelay).Unix(), 10))
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, "banChatMember", params, &applied); err != nil {
		return false, err
	}
	if !applied {
		return false, errors.New("o Telegram não confirmou a remoção do membro")
	}
	return true, nil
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
		log.Printf("grupo=%d mensagem=%d falha ao apagar mensagem do captcha", challenge.GroupID, challenge.MessageID)
	}
}
