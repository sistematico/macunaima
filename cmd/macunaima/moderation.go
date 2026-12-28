package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type moderator struct {
	configInputs     map[int64]configInput
	avatars          chan avatarJob
	roles            chan telegramMessage
	bursts           map[burstKey]*spamBurst
	store            dashboardStore
	bot              telegramBot
	client           *http.Client
	token            string
	telegram         telegramEndpoint
	geminiKey        string
	ticketmasterKey  string
	geminiQuota      geminiQuota
	roleSources      map[string][]string
	auditGeminiRetry func(error, time.Duration)
	python           string
}

type telegramMember struct {
	User               telegramUser `json:"user"`
	Status             string       `json:"status"`
	CanPostMessages    bool         `json:"can_post_messages"`
	CanRestrictMembers bool         `json:"can_restrict_members"`
	UntilDate          int64        `json:"until_date"`
	IsMember           bool         `json:"is_member"`
}

func (member telegramMember) isAdmin() bool {
	return member.Status == "administrator" || member.Status == "creator"
}

func (member telegramMember) canBan() bool {
	return member.Status == "creator" || member.Status == "administrator" && member.CanRestrictMembers
}

type telegramUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type telegramChat struct {
	Title    string `json:"title"`
	Username string `json:"username"`
	ID       int64  `json:"id"`
	Type     string `json:"type"`
}

type telegramFile struct {
	ID     string `json:"file_id"`
	Size   int64  `json:"file_size"`
	MIME   string `json:"mime_type"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type telegramUpdate struct {
	ID            int64                 `json:"update_id"`
	Message       *telegramMessage      `json:"message"`
	EditedMessage *telegramMessage      `json:"edited_message"`
	ChatMember    *telegramMemberUpdate `json:"chat_member"`
	MyChatMember  *telegramMemberUpdate `json:"my_chat_member"`
	CallbackQuery *telegramCallback     `json:"callback_query"`
}

type telegramMessage struct {
	ID              int64            `json:"message_id"`
	Chat            telegramChat     `json:"chat"`
	From            *telegramUser    `json:"from"`
	ReplyTo         *telegramMessage `json:"reply_to_message"`
	EditDate        int64            `json:"edit_date"`
	ForwardOrigin   json.RawMessage  `json:"forward_origin"`
	SenderChat      *telegramChat    `json:"sender_chat"`
	ThreadID        int64            `json:"message_thread_id"`
	IsTopic         bool             `json:"is_topic_message"`
	Text            string           `json:"text"`
	Caption         string           `json:"caption"`
	Entities        []telegramEntity `json:"entities"`
	CaptionEntities []telegramEntity `json:"caption_entities"`
	Photos          []telegramFile   `json:"photo"`
	Video           *telegramFile    `json:"video"`
	VideoNote       *telegramFile    `json:"video_note"`
	Animation       *telegramFile    `json:"animation"`
	Document        *telegramFile    `json:"document"`
	ExternalReply   json.RawMessage  `json:"external_reply"`
	Quote           struct {
		Text string `json:"text"`
	} `json:"quote"`
	Poll *struct {
		Question string `json:"question"`
		Options  []struct {
			Text string `json:"text"`
		} `json:"options"`
	} `json:"poll"`
	ReplyMarkup struct {
		InlineKeyboard [][]struct {
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

func chatParams(id int64) url.Values {
	return url.Values{"chat_id": {strconv.FormatInt(id, 10)}}
}

func (m moderator) run(ctx context.Context) {
	discoveryDone := make(chan struct{})
	go func() { defer close(discoveryDone); m.refreshDiscoveries(ctx) }()
	defer func() { <-discoveryDone }()
	m.configInputs = make(map[int64]configInput)
	m.avatars = make(chan avatarJob, 32)
	m.roles = make(chan telegramMessage, 4)
	rolesDone := make(chan struct{})
	go func() { defer close(rolesDone); m.processRoles(ctx) }()
	defer func() { <-rolesDone }()
	m.bursts = make(map[burstKey]*spamBurst)
	finished := make(chan struct{})
	go func() { defer close(finished); m.processAvatars(ctx) }()
	defer func() { <-finished }()
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		m.deliverAudit(ctx)
	}()
	defer func() { <-delivered }()
	bansSynced := make(chan struct{})
	go func() {
		defer close(bansSynced)
		m.syncBans(ctx)
	}()
	defer func() { <-bansSynced }()

	welcomesDone := make(chan struct{})
	go func() {
		defer close(welcomesDone)
		for ctx.Err() == nil {
			m.deleteDueWelcomes(ctx)
			pause(ctx, 10*time.Second)
		}
	}()
	defer func() { <-welcomesDone }()
	poller := *m.client
	poller.Timeout = 35 * time.Second
	params := url.Values{"timeout": {"10"}, "limit": {"10"}, "allowed_updates": {`["message","edited_message","chat_member","my_chat_member","callback_query"]`}}
	var nextCaptchaSweep time.Time
	sweepIfDue := func() {
		if time.Now().After(nextCaptchaSweep) && ctx.Err() == nil {
			m.sweepCaptchas(ctx)
			nextCaptchaSweep = time.Now().Add(10 * time.Second)
		}
	}
	for ctx.Err() == nil {
		sweepIfDue()
		// Com análises pendentes, um polling mais curto evita que o spam fique visível por muito tempo.
		if m.flushBursts(ctx, time.Now()) {
			params.Set("timeout", "2")
		} else {
			params.Set("timeout", "10")
		}
		var updates []telegramUpdate
		if err := m.telegram.get(ctx, &poller, m.token, "getUpdates", params, &updates); err != nil {
			if ctx.Err() == nil {
				log.Printf("Falha ao receber atualizações: %v", err)
				pause(ctx, 5*time.Second)
			}
			continue
		}
		for _, update := range updates {
			if ctx.Err() != nil {
				return
			}
			if !m.handleUpdate(ctx, update) {
				pause(ctx, 5*time.Second)
				break
			}
			params.Set("offset", strconv.FormatInt(update.ID+1, 10))
			sweepIfDue()
		}
	}
}

func (m moderator) handleUpdate(ctx context.Context, update telegramUpdate) bool {
	switch {
	case update.MyChatMember != nil:
		change := update.MyChatMember
		if change.Chat.Type == "group" || change.Chat.Type == "supergroup" {
			eligible := change.Chat.Type == "supergroup" && change.New.canBan()
			dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			err := m.store.trackBanGroup(dbCtx, change.Chat.ID, eligible)
			if err == nil {
				err = m.store.observeGroup(dbCtx, change.Chat, change.New.discoveryStatus())
			}
			if err != nil {
				m.recordGroup(ctx, change.Chat.ID, 0, "Falha ao atualizar permissões do bot", "")
			} else {
				m.recordGroup(ctx, change.Chat.ID, 0, "Permissões do bot atualizadas", "Estado no Telegram: "+change.New.Status)
			}
			return err == nil
		}
	case update.ChatMember != nil:
		change := update.ChatMember
		if (change.Old.isAdmin() || change.Old.Status == "kicked") && !change.New.isAdmin() &&
			change.New.Status != "kicked" && change.New.User.ID > 0 {
			dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := m.store.db.Exec(dbCtx, `
				UPDATE macunaima_ban_sync SET desired_until = -2, retry_at = '-infinity'
				WHERE group_id = $1 AND user_id = $2`, change.Chat.ID, change.New.User.ID)
			cancel()
			if err != nil {
				return false
			}
		}
		if !change.isNewMember(m.bot.ID, time.Now()) {
			return true
		}
		group, err := m.store.settings(ctx, change.Chat.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return true
		}
		if err != nil {
			return false
		}
		who := "Usuário " + m.auditUser(change.New.User)
		m.record(ctx, group, 0, "Entrada de membro", who)
		if change.Chat.Type == "supergroup" && group.CaptchaEnabled && group.LogChannelID != 0 {
			if !m.startCaptcha(ctx, update.ID, *change, group) {
				return false
			}
		} else {
			m.sendWelcome(ctx, group, change.New.User, who)
		}
		if group.canAnalyzeAvatar() && m.geminiKey != "" {
			select {
			case m.avatars <- avatarJob{group.ID, change.New.User.ID, m.auditName(change.New.User)}:
				m.record(ctx, group, 0, "Análise de avatar enfileirada", who)
			default:
				m.record(ctx, group, 0, "Análise de avatar ignorada", who+" · Fila cheia.")
			}
		}
		return true
	case update.CallbackQuery != nil && strings.HasPrefix(update.CallbackQuery.Data, "cfg:"):
		m.configCallback(ctx, *update.CallbackQuery)
	case update.CallbackQuery != nil && strings.HasPrefix(update.CallbackQuery.Data, warningCallbackPrefix):
		m.answerWarning(ctx, *update.CallbackQuery)
	case update.CallbackQuery != nil:
		m.answerCaptcha(ctx, *update.CallbackQuery)
	case update.Message != nil && update.Message.Chat.Type == "private":
		m.configMessage(ctx, update.Message)
	case update.Message != nil:
		return m.moderate(ctx, update.Message)
	case update.EditedMessage != nil:
		return m.moderate(ctx, update.EditedMessage)
	}
	return true
}

func pause(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (m moderator) moderate(ctx context.Context, message *telegramMessage) bool {
	started := time.Now()
	if message.Chat.Type != "group" && message.Chat.Type != "supergroup" {
		return true
	}
	if message.SenderChat == nil && message.From != nil && message.From.ID == m.bot.ID {
		return true
	}
	lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
	group, err := m.store.settings(lookup, message.Chat.ID)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		if err := m.store.observeGroup(ctx, message.Chat, ""); err != nil {
			return false
		}
		if message.Chat.Type == "supergroup" {
			m.discoverBanGroup(ctx, message.Chat.ID)
		}
		return true
	}
	if err != nil {
		if ctx.Err() == nil {
			m.recordGroup(ctx, message.Chat.ID, message.ID, "Falha ao consultar preferências", "Atualização pendente.")
		}
		return false
	}
	if username := groupUsername(message.Chat.Username); username != group.Username {
		if _, err := m.store.db.Exec(ctx, "UPDATE macunaima_groups SET username = $1 WHERE id = $2 AND username = $3", username, group.ID, group.Username); err != nil {
			m.recordMessage(ctx, group, message, "Falha ao atualizar nome público", "")
		} else {
			m.recordMessage(ctx, group, message, "Nome público do grupo atualizado", "Cadastro sincronizado com o Telegram.")
		}
	}
	if message.EditDate == 0 && m.handleCommand(ctx, group, message, started) {
		return true
	}
	if group.LogChannelID == 0 {
		return true
	}

	input, hasLink := message.spamInput(group.InspectLinks)
	checkSpam := group.SpamEnabled && input != ""
	file, mediaType := message.media()
	checkMedia := group.NudityEnabled && file != nil
	if !checkSpam && !checkMedia {
		return true
	}
	member, canPunish := m.moderationAuthor(ctx, group, message)
	if !canPunish && !(checkMedia && group.MediaDebugEnabled) {
		return true
	}

	var removals []string
	var strongest punishment
	var punishmentReason string
	if checkSpam && canPunish {
		now := time.Now()
		burst := m.addToBurst(message, input, hasLink, now)
		if isFragment(input, hasLink) {
			// Textos curtos esperam a continuação, para gastar uma só requisição com a sequência.
			if burst.dueAt.IsZero() {
				burst.dueAt = now.Add(burstDelay)
				m.recordMessage(ctx, group, message, "Aguardando continuação da mensagem", "Análise de spam em "+burstDelay.String()+".")
			}
		} else if m.analyzeBurst(ctx, group, burst) {
			m.removeBurst(ctx, group, burst, burstKey{message.Chat.ID, message.From.ID}, message.ID)
			if group.SpamPunishment.Action >= deleteMessage {
				removals = append(removals, "spam")
				strongest, punishmentReason = group.SpamPunishment, "spam"
			}
		}
	}
	if checkMedia {
		started := time.Now()
		nude, err := m.detectNudity(ctx, *file, mediaType)
		if group.MediaDebugEnabled {
			elapsed := time.Since(started)
			defer m.sendMediaDebug(ctx, group.ID, message.ID, mediaType, elapsed, nude, err)
		}
		if canPunish {
			switch {
			case err != nil:
				m.recordMessage(ctx, group, message, "Falha na análise de nudez", err.Error())
			case nude:
				if group.NudityPunishment.Action >= deleteMessage {
					removals = append(removals, "nudez")
					if group.NudityPunishment.strongerThan(strongest) {
						strongest, punishmentReason = group.NudityPunishment, "nudez"
					}
				}
				m.recordMessage(ctx, group, message, "Nudez detectada", mediaType)
			default:
				m.recordMessage(ctx, group, message, "Análise de nudez concluída", "Nenhuma nudez detectada em "+mediaType+".")
			}
		}
	}
	if len(removals) > 0 && ctx.Err() == nil {
		m.forgetBurstMessage(message)
		m.enforce(ctx, group, message, member, removals, strongest, punishmentReason)
	}
	return true
}

// enforce apaga a mensagem e aplica o aviso ou a punição mais forte entre os filtros.
func (m moderator) enforce(ctx context.Context, group dashboardGroup, message *telegramMessage, member telegramMember, removals []string, p punishment, violation string) {
	reason := strings.Join(removals, " e ")
	m.removeMessage(ctx, group, message, reason)
	if p.Action <= deleteMessage || ctx.Err() != nil {
		return
	}
	// Banimento permanente pune de imediato; silêncio e banimento temporário passam pelos avisos.
	warningID, reached := int64(0), true
	if p.Action != banMemberPermanently {
		warningID, reached = m.warnMember(ctx, group, message, p, reason)
	}
	if reached && ctx.Err() == nil && m.punishMember(ctx, group, message, member, p, violation) && warningID != 0 {
		m.clearWarnings(ctx, group, message, warningID)
	}
}

func (m moderator) moderationAuthor(ctx context.Context, group dashboardGroup, message *telegramMessage) (telegramMember, bool) {
	// O Telegram pode ocultar a identidade de administradores que publicam como um chat.
	if message.SenderChat != nil || message.From == nil || message.From.ID <= 0 {
		m.recordMessage(ctx, group, message, "Mensagem isenta", "O Telegram não informou a identidade do autor.")
		return telegramMember{}, false
	}
	member, err := m.chatMember(ctx, group.ID, message.From.ID)
	if err != nil {
		m.recordMessage(ctx, group, message, "Falha ao verificar o autor", "Mensagem preservada.")
		return telegramMember{}, false
	}
	if member.isAdmin() {
		m.recordMessage(ctx, group, message, "Mensagem isenta", "Autor é administrador do grupo.")
		return member, false
	}
	return member, true
}

func (m moderator) chatMember(ctx context.Context, groupID, userID int64) (telegramMember, error) {
	params := chatParams(groupID)
	params.Set("user_id", strconv.FormatInt(userID, 10))
	var member telegramMember
	err := m.telegram.get(ctx, m.client, m.token, "getChatMember", params, &member)
	if err == nil && member.Status == "" {
		err = errors.New("o Telegram não confirmou a condição do membro")
	}
	return member, err
}

func (m moderator) removeMessage(ctx context.Context, group dashboardGroup, message *telegramMessage, detail string) {
	messageID := message.ID
	if !m.recordAction(ctx, group, message, "Tentativa de remoção", detail) {
		return
	}
	if err := m.deleteTelegramMessage(ctx, group.ID, messageID); err != nil {
		m.recordAction(ctx, group, message, "Falha ao remover mensagem", err.Error())
		return
	}
	m.recordAction(ctx, group, message, "Mensagem removida", detail)
}

func (m moderator) removedContent(message *telegramMessage) string {
	content := message.Text
	if content == "" {
		content = message.Caption
	}
	if content == "" && message.Poll != nil {
		content = message.Poll.Question
	}
	if content == "" {
		if _, mediaType := message.media(); mediaType != "" {
			return "[" + mediaType + " sem legenda]"
		}
		return "[mensagem sem texto ou legenda]"
	}
	// O PostgreSQL não aceita caracteres NUL em colunas de texto.
	return strings.ReplaceAll(m.redactCredentials(content), "\x00", "�")
}

func (m moderator) redactCredentials(text string) string {
	for _, secret := range []string{m.token, m.geminiKey, m.ticketmasterKey} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[credencial omitida]")
		}
	}
	return text
}

func (m moderator) deleteTelegramMessage(ctx context.Context, groupID, messageID int64) error {
	params := chatParams(groupID)
	params.Set("message_id", strconv.FormatInt(messageID, 10))
	var deleted bool
	if err := m.telegram.post(ctx, m.client, m.token, "deleteMessage", params, &deleted); err != nil {
		return err
	}
	if !deleted {
		return errors.New("O Telegram não confirmou a remoção.")
	}
	return nil
}

// Tarefas assíncronas e respostas privadas usam o canal atual do grupo de origem.
// A própria entrega de auditoria não gera um novo evento.
func (m moderator) recordGroup(parent context.Context, groupID, messageID int64, kind, detail string) {
	m.recordGroupAuthor(parent, groupID, messageID, kind, detail, "")
}

func (m moderator) recordGroupAuthor(parent context.Context, groupID, messageID int64, kind, detail, author string) {
	if groupID >= 0 || m.store.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 4*time.Second)
	defer cancel()
	group := dashboardGroup{ID: groupID}
	err := m.store.db.QueryRow(ctx, "SELECT title, log_channel_id FROM macunaima_groups WHERE id=$1", groupID).Scan(&group.Title, &group.LogChannelID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("grupo=%d falha ao consultar canal de auditoria para %s", groupID, kind)
		}
		return
	}
	m.recordEvent(parent, group, messageID, kind, detail, author, "")
}

func (m moderator) record(parent context.Context, group dashboardGroup, messageID int64, kind, detail string) bool {
	return m.recordEvent(parent, group, messageID, kind, detail, "", "")
}

// recordMessage identifica o autor sem copiar o conteúdo da mensagem para a auditoria.
func (m moderator) recordMessage(parent context.Context, group dashboardGroup, message *telegramMessage, kind, detail string) bool {
	return m.recordEvent(parent, group, message.ID, kind, detail, m.auditAuthor(message), "")
}

func (m moderator) auditAuthor(message *telegramMessage) string {
	user := message.From
	if chat := message.SenderChat; chat != nil {
		user = &telegramUser{ID: chat.ID, FirstName: chat.Title, Username: chat.Username}
	}
	if user == nil {
		return "Desconhecido"
	}
	return strings.TrimSpace(m.auditName(*user) + " (ID " + strconv.FormatInt(user.ID, 10) + ")")
}

// auditName devolve nome e @usuário, ou vazio se o Telegram não os informou.
func (m moderator) auditName(user telegramUser) string {
	name := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if user.Username != "" {
		name += " @" + user.Username
	}
	return strings.ReplaceAll(m.redactCredentials(strings.TrimSpace(name)), "\x00", "�")
}

func (m moderator) auditUser(user telegramUser) string {
	return auditMember(m.auditName(user), user.ID)
}

func auditMember(name string, id int64) string {
	if name == "" {
		return strconv.FormatInt(id, 10)
	}
	return name + " (ID " + strconv.FormatInt(id, 10) + ")"
}

func (m moderator) recordAction(ctx context.Context, group dashboardGroup, message *telegramMessage, kind, detail string) bool {
	return m.recordEvent(ctx, group, message.ID, kind, detail, m.auditAuthor(message), m.removedContent(message))
}

func (m moderator) recordEvent(parent context.Context, group dashboardGroup, messageID int64, kind, detail, author, removedContent string) bool {
	detail = strings.ReplaceAll(m.redactCredentials(detail), "\x00", "�")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 4*time.Second)
	defer cancel()
	_, err := m.store.db.Exec(ctx, `
		INSERT INTO macunaima_group_events (group_id, kind, detail, message_id, channel_id, affected_author, removed_content)
		VALUES ($1, $2, $3, NULLIF($4::bigint, 0), NULLIF($5::bigint, 0), $6, $7)`,
		group.ID, kind, detail, messageID, group.LogChannelID, author, removedContent)
	if err == nil {
		return true
	}
	log.Printf("grupo=%d mensagem=%d %s (%s) — falha ao gravar a auditoria no PostgreSQL", group.ID, messageID, kind, detail)
	if group.LogChannelID == 0 {
		return false
	}
	fallback, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer stop()
	event := groupEvent{GroupTitle: group.Title, AffectedAuthor: author, RemovedContent: removedContent, Kind: kind, Detail: detail, MessageID: messageID, ChannelID: group.LogChannelID, CreatedAt: time.Now()}
	if err := m.sendAudit(fallback, 0, group.ID, event); err != nil {
		log.Printf("grupo=%d mensagem=%d falha ao publicar a auditoria: %v", group.ID, messageID, err)
		return false
	}
	return true
}

func (m moderator) deliverAudit(ctx context.Context) {
	for ctx.Err() == nil {
		var event groupEvent
		var id, groupID int64
		query, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := m.store.db.QueryRow(query, `
			SELECT e.id, e.group_id, g.title, e.channel_id, COALESCE(e.message_id, 0), e.kind, e.detail, e.created_at,
			       e.delivery_error, e.affected_author, e.removed_content
			FROM macunaima_group_events e JOIN macunaima_groups g ON g.id = e.group_id
			WHERE e.channel_id IS NOT NULL AND e.delivered_at IS NULL AND e.next_attempt_at <= now()
			ORDER BY e.next_attempt_at, e.id LIMIT 1`).Scan(&id, &groupID, &event.GroupTitle, &event.ChannelID,
			&event.MessageID, &event.Kind, &event.Detail, &event.CreatedAt, &event.DeliveryError, &event.AffectedAuthor, &event.RemovedContent)
		cancel()
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				log.Print("Falha ao consultar a fila de auditoria no PostgreSQL")
			}
			pause(ctx, 2*time.Second)
			continue
		}
		err = m.sendAudit(ctx, id, groupID, event)
		if ctx.Err() != nil {
			return
		}
		dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err != nil {
			log.Printf("auditoria=%d grupo=%d falha ao publicar no canal: %v", id, groupID, err)
			_, err = m.store.db.Exec(dbCtx, `
				UPDATE macunaima_group_events
				SET delivery_error = $2, next_attempt_at = now() + interval '1 minute'
				WHERE id = $1`, id, err.Error())
		} else {
			_, err = m.store.db.Exec(dbCtx, `
				UPDATE macunaima_group_events SET delivered_at = now()
				WHERE id = $1`, id)
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("auditoria=%d falha ao gravar o estado de entrega no PostgreSQL", id)
			pause(ctx, 5*time.Second)
		}
		// Limita o ritmo de publicações ao recomendado pelo Telegram para um único chat.
		pause(ctx, time.Second)
	}
}

func (m moderator) sendAudit(ctx context.Context, id, groupID int64, event groupEvent) error {
	params := chatParams(event.ChannelID)
	params.Set("parse_mode", "HTML")
	params.Set("link_preview_options", `{"is_disabled":true}`)
	for _, card := range auditCards(id, groupID, event) {
		if err := m.sendMessage(ctx, params, card); err != nil {
			return err
		}
	}
	return nil
}

func (m moderator) sendMessage(ctx context.Context, params url.Values, body string) error {
	_, err := m.postMessage(ctx, params, body)
	return err
}

func (m moderator) postMessage(ctx context.Context, params url.Values, body string) (int64, error) {
	params.Set("text", body)
	var posted struct {
		ID int64 `json:"message_id"`
	}
	if err := m.telegram.post(ctx, m.client, m.token, "sendMessage", params, &posted); err != nil {
		return 0, err
	}
	if posted.ID == 0 {
		return 0, errors.New("o Telegram não confirmou a publicação")
	}
	return posted.ID, nil
}

func (m moderator) notifyAdmins(ctx context.Context, groupID int64, body string) (delivered, total int, err error) {
	var admins []telegramMember
	if err := m.telegram.get(ctx, m.client, m.token, "getChatAdministrators", chatParams(groupID), &admins); err != nil {
		return 0, 0, err
	}
	for _, admin := range admins {
		if !admin.isAdmin() || admin.User.ID <= 0 || admin.User.IsBot || admin.User.ID == m.bot.ID {
			continue
		}
		total++
		if ctx.Err() == nil && m.sendMessage(ctx, chatParams(admin.User.ID), body) == nil {
			delivered++
		}
	}
	return delivered, total, nil
}

func auditTitle(kind string) string {
	switch kind {
	case "registered":
		return "Grupo cadastrado"
	case "settings":
		return "Preferências atualizadas"
	default:
		return kind
	}
}
