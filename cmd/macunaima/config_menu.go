package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
)

type configButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}
type configKeyboard struct {
	Rows [][]configButton `json:"inline_keyboard"`
}

func (k configKeyboard) markup() string { b, _ := json.Marshal(k); return string(b) }

func (m moderator) configLink(ctx context.Context, msg *telegramMessage) {
	params := chatParams(msg.Chat.ID)
	if msg.IsTopic && msg.ThreadID > 0 {
		params.Set("message_thread_id", strconv.FormatInt(msg.ThreadID, 10))
	}
	link := fmt.Sprintf("https://t.me/%s?start=cfg_%d", m.bot.Username, msg.Chat.ID)
	params.Set("reply_markup", configKeyboard{[][]configButton{{{Text: "⚙️ Abrir configurações", URL: link}}}}.markup())
	if m.sendMessage(ctx, params, "🛡 Macunaíma · Somente administradores podem configurar este grupo. Toque abaixo e depois em Iniciar no privado.") != nil {
		m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Falha ao enviar link /config", "")
		m.reply(ctx, msg, "Não consegui abrir o menu. Tente /config novamente.")
	} else {
		m.recordGroup(ctx, msg.Chat.ID, msg.ID, "Link /config enviado", "Menu de administração no privado.")
	}
}

type configAction struct {
	page, prompt string
	apply        func(string) string
}
type configMenu struct {
	text     string
	keyboard configKeyboard
	actions  []configAction
}

// Reconstrua as ações a partir das preferências atuais. Um botão antigo nunca
// deve, por exemplo, apagar outra pergunta que passou a ocupar a mesma posição.
func configVersion(s groupSettings) string {
	data, _ := json.Marshal(s)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:8])
}

func buildConfigMenu(g *dashboardGroup, page string) configMenu {
	var menu configMenu
	prefix := fmt.Sprintf("cfg:%d:%s:%s:", g.ID, configVersion(g.groupSettings), page)
	button := func(label string, a configAction) configButton {
		data := prefix + strconv.Itoa(len(menu.actions))
		menu.actions = append(menu.actions, a)
		return configButton{Text: label, Data: data}
	}
	row := func(bs ...configButton) { menu.keyboard.Rows = append(menu.keyboard.Rows, bs) }
	nav := func(label, dest string) configButton { return button(label, configAction{page: dest}) }
	edit := func(label, prompt string, apply func(string) string) configButton {
		return button(label, configAction{page, prompt, apply})
	}
	set := func(label string, change func()) configButton {
		return edit(label, "", func(string) string { change(); return "" })
	}
	mark := func(on bool) string {
		if on {
			return "🟢 "
		}
		return "⚪ "
	}
	toggle := func(label string, v *bool) configButton { return set(mark(*v)+label, func() { *v = !*v }) }
	number := func(label, hint string, v *int) configButton {
		return edit(fmt.Sprintf("%s · %d", label, *v), hint, func(input string) string {
			n, err := strconv.Atoi(input)
			if err != nil {
				return "Envie um número inteiro."
			}
			*v = n
			return ""
		})
	}
	selected := func(ok bool, label string) string {
		if ok {
			return "✓ " + label
		}
		return label
	}
	c := &g.Captcha
	back := "home"
	title := "Preferências"
	detail := "Escolha uma seção. Cada alteração é salva na hora.\n🟢 Ativo    ⚪ Desativado"
	switch page {
	case "home":
		row(nav(mark(g.SpamEnabled)+"Anti-spam", "spam"), nav(mark(g.NudityEnabled)+"Nudez", "nudity"))
		row(nav(mark(g.CaptchaEnabled)+"Captcha de boas-vindas", "captcha"))
		row(nav("⚠️ Avisos e avatares", "limits"), nav("📋 Logs", "logs"))
		row(nav("📜 Regras do grupo", "rules"))
	case "rules":
		title = "📜 Regras do grupo"
		detail = "Ainda não há regras. Qualquer membro poderá consultá-las com /regras."
		if g.Rules != "" {
			preview := []rune(g.Rules)
			if len(preview) > 1500 {
				preview = append(preview[:1500], '…')
			}
			detail = html.EscapeString(string(preview))
		}
		row(edit("✏️ Editar regras", "Envie as regras em uma única mensagem com Markdown opcional, com até 4.096 caracteres. O texto substituirá as regras atuais.", func(s string) string {
			s = strings.TrimSpace(s)
			if s == "" {
				return "Envie um texto para as regras ou use o botão de remoção."
			}
			g.Rules = s
			return ""
		}))
		if g.Rules != "" {
			row(nav("🗑 Remover regras", "clearRules"))
		}
	case "clearRules":
		title = "Remover regras?"
		detail = "O grupo ficará sem regras cadastradas."
		back = "rules"
		row(button("Confirmar remoção", configAction{page: "rules", apply: func(string) string { g.Rules = ""; return "" }}))
	case "limits":
		title = "⚠️ Avisos e avatares"
		detail = "O limite de avisos é compartilhado pelos filtros. Use 0 para desligar a análise de avatares."
		row(number("Limite de avisos", "Envie um limite de 1 a 10 avisos.", &g.WarningLimit))
		row(number("Avatares por dia", "Envie um limite diário de 0 a 100.", &g.AvatarLimit))
	case "logs":
		title = "📋 Canal de logs"
		detail = fmt.Sprintf("Canal atual · <code>%d</code>", g.LogChannelID)
		if g.LogChannelID == defaultLogChannelID {
			detail += " (padrão)"
		}
		row(edit("✏️ Alterar canal", "Envie o ID negativo do canal em que o bot pode publicar.", func(s string) string {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil || id >= 0 {
				return "Informe um ID negativo."
			}
			g.LogChannelID = id
			return ""
		}))
		row(set("↺ Usar canal padrão", func() { g.LogChannelID = defaultLogChannelID }))
	case "spam", "nudity":
		p := &g.SpamPunishment
		if page == "spam" {
			title = "🛡 Anti-spam"
			row(toggle("Anti-spam", &g.SpamEnabled), toggle("Inspecionar links", &g.InspectLinks))
		} else {
			title = "🔞 Nudez"
			p = &g.NudityPunishment
			row(toggle("Nudez", &g.NudityEnabled), toggle("Depurar mídias", &g.MediaDebugEnabled))
		}
		detail = "Selecione a ação em caso de detecção."
		for i, label := range []string{"Publicar detecção", "Apagar mensagem", "Silenciar", "Banir temporariamente", "Banir permanentemente"} {
			action := punishmentAction(i)
			row(set(selected(p.Action == action, label), func() { p.Action = action }))
		}
		if p.timed() {
			row(edit("⏱ "+formatPunishmentDuration(*p), "Envie um número e a unidade (min, h, d ou mês). Exemplo: 2 h. Máximo de 365 dias.", func(s string) string {
				fields := strings.Fields(s)
				if len(fields) != 2 {
					return "Use o formato 2 h."
				}
				unit := map[string]string{"min": "minutes", "h": "hours", "d": "days", "mês": "months", "mes": "months"}[fields[1]]
				n, err := strconv.Atoi(fields[0])
				size := durationUnitMinutes(unit)
				if err != nil || unit == "" || n < 1 || n > maxPunishmentMinutes/size {
					return "Duração inválida. Use min, h, d ou mês, até 365 dias."
				}
				p.Minutes, p.Unit = n*size, unit
				return ""
			}))
		}
	case "captcha":
		title = "👋 Captcha de boas-vindas"
		detail = "Escolha o desafio e os prazos em minutos."
		row(toggle("Captcha", &g.CaptchaEnabled))
		for i, mode := range []string{captchaGrid, captchaFrequency, captchaMixed, captchaMath, captchaCode, captchaCustom} {
			label := []string{"Grade", "Frequência", "Misto", "Matemática", "Código", "Personalizado"}[i]
			b := set(selected(c.Mode == mode, label), func() { c.Mode = mode })
			if i%2 == 0 {
				row(b)
			} else {
				j := len(menu.keyboard.Rows) - 1
				menu.keyboard.Rows[j] = append(menu.keyboard.Rows[j], b)
			}
		}
		row(number("Prazo", "Envie o prazo em minutos (1 a 1440).", &c.TimeoutMinutes), number("Reentrada", "Envie a espera em minutos (1 a 1440).", &c.ReentryMinutes))
		row(number("Alternativas", "Envie a quantidade de alternativas (2 a 6).", &c.Choices))
		row(nav(fmt.Sprintf("📝 Perguntas · %d/10", len(c.Questions)), "questions"))
	case "questions":
		title = "📝 Perguntas personalizadas"
		detail = "Toque em uma pergunta para consultar ou editar."
		back = "captcha"
		for i, q := range c.Questions {
			row(nav(fmt.Sprintf("%d · %s", i+1, q.Prompt), "q"+strconv.Itoa(i)))
		}
		if len(c.Questions) < maxCaptchaQuestions {
			row(edit("＋ Nova pergunta", questionPrompt, func(s string) string {
				q, problem := parseConfigQuestion(s)
				if problem == "" {
					c.Questions = append(c.Questions, q)
				}
				return problem
			}))
		}
	default:
		i, err := strconv.Atoi(strings.TrimPrefix(page, "q"))
		if err != nil || page != "q"+strconv.Itoa(i) || i < 0 || i >= len(c.Questions) {
			return configMenu{}
		}
		back = "questions"
		q := c.Questions[i]
		title = fmt.Sprintf("Pergunta %d", i+1)
		detail = html.EscapeString(q.Prompt + "\n\n✅ " + strings.Join(q.Correct, "\n✅ ") + "\n❌ " + strings.Join(q.Wrong, "\n❌ "))
		row(edit("✏️ Editar", questionPrompt, func(s string) string {
			v, problem := parseConfigQuestion(s)
			if problem == "" {
				c.Questions[i] = v
			}
			return problem
		}))
		row(button("🗑 Excluir pergunta", configAction{page: back, apply: func(string) string { c.Questions = append(c.Questions[:i], c.Questions[i+1:]...); return "" }}))
	}
	if page != "home" {
		row(nav("‹ Voltar", back), nav("🏠 Início", "home"))
	}
	menu.text = fmt.Sprintf("<b>%s</b>\n%s · <code>%d</code>\n\n%s", title, html.EscapeString(g.Title), g.ID, detail)
	return menu
}

const questionPrompt = "Envie a pergunta na primeira linha e uma resposta por linha, com + para corretas e - para erradas. Exemplo:\nQuanto é 2 + 2?\n+4\n-3\n-5\n-6"

func parseConfigQuestion(input string) (captchaQuestion, string) {
	lines := strings.Split(input, "\n")
	q := captchaQuestion{Prompt: strings.TrimSpace(lines[0])}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		answer := strings.TrimSpace(line[1:])
		switch line[0] {
		case '+':
			q.Correct = append(q.Correct, answer)
		case '-':
			q.Wrong = append(q.Wrong, answer)
		default:
			return q, "Marque cada resposta com + ou -."
		}
	}
	return q, ""
}

// O polling processa as atualizações em série. Guarde apenas o último pedido
// por administrador, sem armazenar o conteúdo das respostas.
type configInput struct {
	data      string
	messageID int64
	expires   time.Time
}

func (m moderator) configMessage(ctx context.Context, msg *telegramMessage) {
	if msg.From == nil || msg.From.IsBot || msg.From.ID <= 0 || msg.From.ID != msg.Chat.ID || msg.ForwardOrigin != nil {
		return
	}
	user := msg.From.ID
	if id, ok := strings.CutPrefix(msg.Text, "/start cfg_"); ok {
		groupID, err := strconv.ParseInt(id, 10, 64)
		if err != nil || groupID >= 0 {
			return
		}
		delete(m.configInputs, user)
		m.runConfig(ctx, user, groupID, "", 0, "", false)
		return
	}
	pending, ok := m.configInputs[user]
	if !ok {
		return
	}
	origin := configOrigin(pending.data)
	if msg.Text == "/cancelar" {
		m.recordGroup(ctx, origin, 0, "Edição cancelada", "Comando /cancelar no privado.")
		delete(m.configInputs, user)
		m.replyForGroup(ctx, msg, origin, "/cancelar", "Edição cancelada.")
		return
	}
	if msg.ReplyTo == nil || msg.ReplyTo.ID != pending.messageID {
		return
	}
	if time.Now().After(pending.expires) {
		m.recordGroup(ctx, origin, 0, "Edição expirada", "Prazo de 10 minutos encerrado.")
		delete(m.configInputs, user)
		m.replyForGroup(ctx, msg, origin, "/config", "A edição expirou. Toque no botão novamente.")
		return
	}
	m.configAction(ctx, user, pending.data, 0, strings.TrimSpace(msg.Text), true)
}

func (m moderator) configCallback(ctx context.Context, q telegramCallback) {
	if q.Message == nil || q.Message.Chat.Type != "private" || q.Message.Chat.ID != q.From.ID || q.From.ID <= 0 || q.From.IsBot || q.Message.ID <= 0 {
		m.answerButton(ctx, q, "Abra /config no grupo.")
		return
	}
	m.answerButton(ctx, q, "")
	delete(m.configInputs, q.From.ID)
	m.configAction(ctx, q.From.ID, q.Data, q.Message.ID, "", false)
}

func configOrigin(data string) int64 {
	parts := strings.Split(data, ":")
	if len(parts) != 5 || parts[0] != "cfg" {
		return 0
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id >= 0 {
		return 0
	}
	return id
}

func (m moderator) configAction(ctx context.Context, user int64, data string, messageID int64, input string, reply bool) {
	id := configOrigin(data)
	if id == 0 {
		return
	}
	m.runConfig(ctx, user, id, data, messageID, input, reply)
}

func (m moderator) runConfig(ctx context.Context, user, id int64, data string, messageID int64, input string, reply bool) {
	notify := func(text string) {
		kind := "Aviso de configuração enviado no privado"
		if m.sendMessage(ctx, chatParams(user), text) != nil {
			kind = "Falha ao enviar aviso de configuração"
		}
		m.recordGroup(ctx, id, 0, kind, "Não foi possível concluir a operação solicitada.")
	}
	member, err := m.chatMember(ctx, id, user)
	if err != nil || !member.isAdmin() {
		notify("Não consegui confirmar que você administra este grupo.")
		return
	}
	group, err := m.store.settings(ctx, id)
	if err != nil {
		notify("Não consegui carregar o grupo. Confira o cadastro no painel.")
		return
	}
	page, notice := "home", ""
	if data != "" {
		parts := strings.Split(data, ":")
		menu := buildConfigMenu(&group, parts[3])
		index, err := strconv.Atoi(parts[4])
		if err != nil || index < 0 || index >= len(menu.actions) || parts[2] != configVersion(group.groupSettings) {
			notice = "♻️ Menu atualizado. Confira os valores e tente novamente."
		} else {
			action := menu.actions[index]
			page = action.page
			if action.prompt != "" && !reply {
				params := chatParams(user)
				params.Set("reply_markup", `{"force_reply":true,"input_field_placeholder":"Digite sua resposta…"}`)
				promptID, err := m.postMessage(ctx, params, group.Title+" · "+strconv.FormatInt(id, 10)+"\n"+action.prompt+"\n\nResponda em até 10 minutos ou use /cancelar.")
				if err != nil {
					notify("Não consegui iniciar a edição. Tente novamente.")
					return
				}
				m.record(ctx, group, 0, "Edição solicitada no privado", "Aguardando resposta por até 10 minutos.")
				m.configInputs[user] = configInput{data, promptID, time.Now().Add(10 * time.Minute)}
				return
			}
			if reply && action.prompt == "" {
				return
			}
			if action.apply != nil {
				previous := group
				if problem := action.apply(input); problem != "" {
					notify(problem)
					return
				}
				d := dashboard{bot: m.bot, client: m.client, token: m.token, telegram: m.telegram, spamReady: m.geminiKey != ""}
				if problem := d.validateGroupSettings(ctx, previous, &group.groupSettings, strconv.FormatInt(group.LogChannelID, 10)); problem != "" {
					notify(problem)
					return
				}
				if group.LogChannelID != previous.LogChannelID && group.LogChannelID != defaultLogChannelID {
					owner, err := m.chatMember(ctx, group.LogChannelID, user)
					if err != nil || !owner.isAdmin() {
						notify("Escolha um canal que você também administra.")
						return
					}
				}
				if err := m.store.save(ctx, id, group.groupSettings); err != nil {
					notify("Não consegui salvar as preferências. Tente novamente.")
					return
				}
				notice = "✅ Preferências salvas."
			}
		}
	}
	delete(m.configInputs, user)
	menu := buildConfigMenu(&group, page)
	params := chatParams(user)
	params.Set("parse_mode", "HTML")
	params.Set("reply_markup", menu.keyboard.markup())
	if notice != "" {
		menu.text += "\n\n" + notice
	}
	if messageID > 0 {
		params.Set("message_id", strconv.FormatInt(messageID, 10))
		params.Set("text", menu.text)
		var result json.RawMessage
		if m.telegram.post(ctx, m.client, m.token, "editMessageText", params, &result) == nil {
			m.record(ctx, group, 0, "Menu de configuração atualizado", "Conversa privada.")
			return
		}
		m.record(ctx, group, 0, "Falha ao atualizar menu", "Tentando enviar uma nova mensagem.")
		params.Del("message_id")
	}
	if m.sendMessage(ctx, params, menu.text) != nil {
		notify("Não consegui mostrar o menu. Reabra com /config no grupo.")
	} else {
		m.record(ctx, group, 0, "Menu de configuração enviado", "Conversa privada.")
	}
}
