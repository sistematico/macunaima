package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	burstWindow      = 2 * time.Minute
	burstDelay       = 8 * time.Second
	burstRetry       = 3 * time.Second
	burstMaxMessages = 50
	fragmentRunes    = 30
	spamInputRunes   = 6000
)

type burstKey struct{ groupID, userID int64 }

type burstMessage struct {
	message telegramMessage
	input   string
	hasLink bool
	at      time.Time
}

// spamBurst reúne as mensagens recentes de um autor em um grupo, para que um anúncio
// dividido em várias mensagens seja avaliado por inteiro. Só o polling acessa as sequências.
type spamBurst struct {
	waitingQuota bool
	messages     []burstMessage
	dueAt        time.Time // Zero quando não há análise pendente.
}

func (m moderator) addToBurst(message *telegramMessage, input string, hasLink bool, now time.Time) *spamBurst {
	key := burstKey{message.Chat.ID, message.From.ID}
	burst := m.bursts[key]
	if burst == nil {
		burst = &spamBurst{}
		m.bursts[key] = burst
	}
	burst.prune(now)
	entry := burstMessage{*message, input, hasLink, now}
	// Uma edição substitui o texto anterior sem mudar a ordem de leitura.
	if i := slices.IndexFunc(burst.messages, func(item burstMessage) bool { return item.message.ID == message.ID }); i >= 0 {
		burst.messages[i] = entry
	} else {
		burst.messages = append(burst.messages, entry)
	}
	if extra := len(burst.messages) - burstMaxMessages; extra > 0 {
		burst.messages = slices.Delete(burst.messages, 0, extra)
	}
	return burst
}

func (b *spamBurst) prune(now time.Time) {
	b.messages = slices.DeleteFunc(b.messages, func(item burstMessage) bool { return now.Sub(item.at) > burstWindow })
}

func (b *spamBurst) input() (string, bool) {
	var lines []string
	hasLink := false
	for _, item := range b.messages {
		lines = append(lines, item.input)
		hasLink = hasLink || item.hasLink
	}
	runes := []rune(strings.Join(lines, "\n"))
	// As mensagens mais novas têm prioridade.
	return string(runes[max(0, len(runes)-spamInputRunes):]), hasLink
}

func isFragment(input string, hasLink bool) bool {
	return !hasLink && utf8.RuneCountInString(input) <= fragmentRunes
}

// analyzeBurst avalia a sequência inteira. Sem orçamento, a análise continua pendente.
func (m moderator) analyzeBurst(ctx context.Context, group dashboardGroup, burst *spamBurst) bool {
	input, hasLink := burst.input()
	last := burst.messages[len(burst.messages)-1].message
	m.auditGeminiRetry = func(err error, delay time.Duration) {
		m.recordMessage(ctx, group, &last, "Nova tentativa de análise de spam", fmt.Sprintf("%s · espera de %s.", err, delay))
	}
	spam, err := m.detectSpam(ctx, group.ID, input, group.InspectLinks, hasLink)
	if errors.Is(err, errGeminiBudgetExhausted) {
		if !burst.waitingQuota {
			m.recordMessage(ctx, group, &last, "Análise de spam aguardando cota", "Nova tentativa em "+burstRetry.String()+".")
			burst.waitingQuota = true
		}
		burst.dueAt = time.Now().Add(burstRetry)
		return false
	}
	burst.waitingQuota = false
	burst.dueAt = time.Time{}
	detail := ""
	if count := len(burst.messages); count > 1 {
		detail = fmt.Sprintf("Sequência de %d mensagens do mesmo autor.", count)
	}
	switch {
	case errors.Is(err, errGeminiDisabled):
		m.recordMessage(ctx, group, &last, "Análise de spam cancelada", "Configuração do grupo alterada.")
	case err != nil:
		m.recordMessage(ctx, group, &last, "Falha na análise de spam", err.Error())
	case spam:
		m.recordMessage(ctx, group, &last, "Spam detectado", detail)
	default:
		m.recordMessage(ctx, group, &last, "Análise de spam concluída", strings.TrimSpace("Nenhum spam detectado. "+detail))
	}
	return err == nil && spam
}

// removeBurst esquece a sequência e apaga suas mensagens, exceto a que será tratada por enforce.
func (m moderator) removeBurst(ctx context.Context, group dashboardGroup, burst *spamBurst, key burstKey, except int64) {
	delete(m.bursts, key)
	if group.SpamPunishment.Action < deleteMessage {
		return
	}
	for i := range burst.messages {
		if message := &burst.messages[i].message; message.ID != except && ctx.Err() == nil {
			m.removeMessage(ctx, group, message, "spam")
		}
	}
}

func (m moderator) forgetBurstMessage(message *telegramMessage) {
	key := burstKey{message.Chat.ID, message.From.ID}
	if burst := m.bursts[key]; burst != nil {
		burst.messages = slices.DeleteFunc(burst.messages, func(item burstMessage) bool { return item.message.ID == message.ID })
	}
}

// flushBursts analisa as sequências pendentes e informa se ainda resta alguma.
func (m moderator) flushBursts(ctx context.Context, now time.Time) bool {
	pending := false
	for key, burst := range m.bursts {
		if ctx.Err() != nil {
			return pending
		}
		var last telegramMessage
		if len(burst.messages) > 0 {
			last = burst.messages[len(burst.messages)-1].message
		}
		burst.prune(now)
		if len(burst.messages) == 0 {
			if !burst.dueAt.IsZero() && last.ID != 0 {
				m.recordGroupAuthor(ctx, key.groupID, last.ID, "Análise de spam expirada", "Fim da janela de dois minutos.", m.auditAuthor(&last))
			}
			delete(m.bursts, key)
			continue
		}
		if !burst.dueAt.IsZero() && !now.Before(burst.dueAt) {
			m.flushBurst(ctx, key, burst)
		}
		pending = pending || m.bursts[key] != nil && !burst.dueAt.IsZero()
	}
	return pending
}

func (m moderator) flushBurst(ctx context.Context, key burstKey, burst *spamBurst) {
	lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
	group, err := m.store.settings(lookup, key.groupID)
	cancel()
	if err != nil {
		burst.dueAt = time.Now().Add(burstRetry)
		return
	}
	// As preferências podem ter mudado durante a espera.
	if !group.SpamEnabled || group.LogChannelID == 0 {
		m.recordMessage(ctx, group, &burst.messages[len(burst.messages)-1].message, "Análise de spam cancelada", "Configuração do grupo alterada.")
		delete(m.bursts, key)
		return
	}
	if !m.analyzeBurst(ctx, group, burst) {
		return
	}
	message := &burst.messages[len(burst.messages)-1].message
	// O autor pode ter sido promovido ou banido durante a espera.
	member, canPunish := m.moderationAuthor(ctx, group, message)
	if !canPunish || member.Status == "kicked" {
		delete(m.bursts, key)
		return
	}
	m.removeBurst(ctx, group, burst, key, message.ID)
	if group.SpamPunishment.Action >= deleteMessage {
		m.enforce(ctx, group, message, member, []string{"spam"}, group.SpamPunishment, "spam")
	}
}
